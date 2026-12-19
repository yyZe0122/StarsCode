package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/idna"
)

// RemoteConfig dials one remote MCP server (Streamable HTTP and/or legacy SSE).
type RemoteConfig struct {
	Name                  string
	URL                   string
	Headers               map[string]string
	InitializationTimeout time.Duration
	// Mode: "http" (streamable only), "sse" (legacy only), "remote"/"" (auto).
	Mode string
}

var errStreamableUnsupported = errors.New("streamable unsupported")

// The configured URL alone authorizes the origin. Redirects and SSE events
// may change the path but cannot add or replace credentials.
type remoteOrigin struct {
	scheme, host string
	port         uint16
	user         *url.Userinfo
}

func validQueryEscapes(raw string) bool {
	isHex := func(b byte) bool {
		return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] != '%' {
			continue
		}
		if i+2 >= len(raw) || !isHex(raw[i+1]) || !isHex(raw[i+2]) {
			return false
		}
		i += 2
	}
	return true
}

func originFor(u *url.URL) (remoteOrigin, error) {
	if !validQueryEscapes(u.RawQuery) {
		return remoteOrigin{}, errors.New("invalid mcp URL query escape")
	}
	o := remoteOrigin{scheme: strings.ToLower(u.Scheme), host: u.Hostname(), user: u.User}
	switch o.scheme {
	case "http":
		o.port = 80
	case "https":
		o.port = 443
	default:
		return remoteOrigin{}, errors.New("mcp URL must use HTTP or HTTPS")
	}
	if o.host == "" || u.Opaque != "" || strings.HasSuffix(u.Host, ":") {
		return remoteOrigin{}, errors.New("invalid mcp URL authority")
	}
	if strings.Contains(o.host, ":") || strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(o.host)
		if err != nil || !addr.Is6() || !strings.HasPrefix(u.Host, "[") {
			return remoteOrigin{}, errors.New("invalid mcp IPv6 address")
		}
		o.host = addr.String()
	} else {
		// Match net/http's IDNA lookup before folding ASCII case. Unicode
		// lowercasing alone can equate names that dial different hosts.
		if strings.ContainsFunc(o.host, func(r rune) bool { return r > 127 }) {
			host, err := idna.Lookup.ToASCII(o.host)
			if err != nil || host == "" {
				return remoteOrigin{}, errors.New("invalid mcp URL hostname")
			}
			o.host = host
		}
		o.host = strings.ToLower(o.host)
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return remoteOrigin{}, errors.New("invalid mcp URL port")
		}
		o.port = uint16(n)
	}
	return o, nil
}

func (o remoteOrigin) check(u *url.URL) error {
	next, err := originFor(u)
	if err != nil {
		return err
	}
	if next.scheme != o.scheme || next.host != o.host || next.port != o.port {
		return errors.New("mcp URL outside configured origin")
	}
	if next.user != nil && (o.user == nil || *next.user != *o.user) {
		return errors.New("mcp URL introduces user information")
	}
	return nil
}

func (o remoteOrigin) checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 10 {
		return errors.New("too many redirects")
	}
	return o.check(req.URL)
}

// RemoteClient is one connected remote MCP server.
type RemoteClient struct {
	name      string
	transport string // "http" or "sse"
	baseURL   string // streamable endpoint or legacy message POST base
	headers   map[string]string
	http      *http.Client
	mu        sync.Mutex
	nextID    atomic.Int64
	closing   closeState
	sessionID atomic.Pointer[string]

	// legacy SSE
	legacy     bool
	messageURL string
	sseCancel  context.CancelFunc
	sseDone    chan struct{}
	sseErr     error // published before sseDone closes
	pending    map[int64]chan rpcMessage
	pendingMu  sync.Mutex
}

// Dial connects to a remote MCP server and completes initialize + initialized.
func Dial(ctx context.Context, config RemoteConfig) (*RemoteClient, error) {
	name := strings.TrimSpace(config.Name)
	if name == "" {
		return nil, errors.New("mcp server name is required")
	}
	rawURL := strings.TrimSpace(config.URL)
	if rawURL == "" {
		return nil, errors.New("mcp url is required")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, errors.New("invalid mcp url")
	}
	origin, err := originFor(parsed)
	if err != nil {
		return nil, err
	}
	mode := strings.ToLower(strings.TrimSpace(config.Mode))
	if mode == "" {
		mode = "remote"
	}
	headers := make(map[string]string, len(config.Headers))
	for k, v := range config.Headers {
		headers[k] = v
	}
	client := &http.Client{CheckRedirect: origin.checkRedirect}
	initCtx, cancel := initializationContext(ctx, config.InitializationTimeout)
	defer cancel()

	switch mode {
	case "http", "remote":
		rc, err := dialStreamable(initCtx, name, rawURL, headers, client)
		if mode == "http" || !errors.Is(err, errStreamableUnsupported) {
			return rc, err
		}
	case "sse":
	default:
		return nil, fmt.Errorf("unsupported remote mode %q", mode)
	}
	return dialLegacySSE(ctx, initCtx, name, rawURL, headers, client, origin)
}

func dialStreamable(ctx context.Context, name, endpoint string, headers map[string]string, httpClient *http.Client) (*RemoteClient, error) {
	rc := &RemoteClient{
		name: name, transport: "http", baseURL: endpoint, headers: headers, http: httpClient,
	}
	if err := rc.initializeStreamable(ctx); err != nil {
		_ = rc.CloseContext(context.WithoutCancel(ctx))
		return nil, err
	}
	return rc, nil
}

func dialLegacySSE(ctx, initCtx context.Context, name, sseURL string, headers map[string]string, httpClient *http.Client, origin remoteOrigin) (*RemoteClient, error) {
	rc := &RemoteClient{
		name: name, transport: "sse", baseURL: sseURL, headers: headers, http: httpClient,
		legacy: true, pending: make(map[int64]chan rpcMessage),
	}
	// The GET stays open after initialization. Only bind it to the startup
	// deadline until the endpoint and the handshake are both complete.
	streamCtx, cancel := context.WithCancel(ctx)
	rc.sseCancel = cancel
	stop := context.AfterFunc(initCtx, cancel)
	err := rc.startLegacySSE(streamCtx, origin)
	if err == nil {
		err = rc.initializeLegacy(initCtx)
	}
	stop()
	if err != nil || initCtx.Err() != nil {
		_ = rc.CloseContext(context.WithoutCancel(ctx))
		return nil, errors.Join(initCtx.Err(), err)
	}
	return rc, nil
}

// ensure Session interface
var _ Session = (*RemoteClient)(nil)
var _ Session = (*Client)(nil)

// Close ends the remote session.
func (c *RemoteClient) Close() error {
	return c.CloseContext(context.Background())
}

// CloseContext ends the remote session within the caller's budget.
func (c *RemoteClient) CloseContext(ctx context.Context) error {
	return c.closing.run(ctx, c.name, c.closeRemote)
}

func (c *RemoteClient) closeRemote(ctx context.Context) error {
	if c.legacy {
		if c.sseCancel != nil {
			c.sseCancel()
		}
		if c.sseDone != nil {
			select {
			case <-c.sseDone:
			case <-ctx.Done():
			}
		}
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
		return context.Cause(ctx)
	}
	// Streamable: optional DELETE session
	if sid := c.sessionID.Load(); sid != nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL, nil)
		if err == nil {
			c.applyHeaders(req)
			req.Header.Set("Mcp-Session-Id", *sid)
			resp, err := c.http.Do(req)
			if err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	return context.Cause(ctx)
}

// ListTools calls tools/list.
func (c *RemoteClient) ListTools(ctx context.Context) ([]ToolDesc, error) {
	var result struct {
		Tools []struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			InputSchema json.RawMessage `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := c.call(ctx, "tools/list", map[string]any{}, &result); err != nil {
		return nil, err
	}
	return parseToolList(result), nil
}

// CallTool invokes tools/call.
func (c *RemoteClient) CallTool(ctx context.Context, name string, arguments json.RawMessage) (json.RawMessage, error) {
	return callTool(ctx, c.call, name, arguments)
}

func (c *RemoteClient) initializeStreamable(ctx context.Context) error {
	if err := c.callStreamable(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "starscode", "version": "0"},
	}, nil); err != nil {
		return err
	}
	return c.notifyStreamable(ctx, "notifications/initialized", map[string]any{})
}

func (c *RemoteClient) initializeLegacy(ctx context.Context) error {
	if err := c.callLegacy(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "starscode", "version": "0"},
	}, nil); err != nil {
		return err
	}
	return c.notifyLegacy(ctx, "notifications/initialized", map[string]any{})
}

func (c *RemoteClient) call(ctx context.Context, method string, params any, result any) error {
	if c.legacy {
		return c.callLegacy(ctx, method, params, result)
	}
	return c.callStreamable(ctx, method, params, result)
}

func (c *RemoteClient) applyHeaders(req *http.Request) {
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
}

// An actual JSON-RPC error takes precedence over an HTTP fallback signal.
func unsupportedInitialize(resp *http.Response, reason string) error {
	body, err := readRPCBody(resp.Body)
	if err != nil {
		return fmt.Errorf("mcp initialize: %s: %w", reason, err)
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		if msg, ok := extractSSEJSONRPCError(body); ok {
			return fmt.Errorf("mcp initialize: %s: %.512s", reason, msg["error"])
		}
	} else if msg, err := decodeRPCMessage(body); err == nil && msg["error"] != nil && (msg["id"] != nil || msg["jsonrpc"] != nil) {
		return fmt.Errorf("mcp initialize: %s: %.512s", reason, msg["error"])
	}
	return fmt.Errorf("%w: %s: %.512s", errStreamableUnsupported, reason, bytes.TrimSpace(body))
}

func extractSSEJSONRPCError(body []byte) (rpcMessage, bool) {
	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 0, 64*1024), maxRPCMessageBytes+1)
	var dataLines []string
	flush := func() (rpcMessage, bool) {
		if len(dataLines) == 0 {
			return nil, false
		}
		data := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = nil
		if data == "" {
			return nil, false
		}
		msg, err := decodeRPCMessage([]byte(data))
		if err != nil {
			return nil, false
		}
		if msg["error"] != nil && (msg["id"] != nil || msg["jsonrpc"] != nil) {
			return msg, true
		}
		return nil, false
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if msg, ok := flush(); ok {
				return msg, true
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	return flush()
}

func (c *RemoteClient) callStreamable(ctx context.Context, method string, params any, result any) error {
	if c.closing.started.Load() {
		return errors.New("mcp client closed")
	}
	id := c.nextID.Add(1)
	reqBody := map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": params,
	}
	body, err := marshalRPCMessage(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid := c.sessionID.Load(); sid != nil {
		req.Header.Set("Mcp-Session-Id", *sid)
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("mcp %s %s: %w", c.name, method, err)
	}
	defer resp.Body.Close()

	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.sessionID.Store(&sid)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if method == "initialize" {
			switch resp.StatusCode {
			case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnsupportedMediaType:
				return unsupportedInitialize(resp, fmt.Sprintf("status %d", resp.StatusCode))
			}
		}
		snippet, err := io.ReadAll(io.LimitReader(resp.Body, 512))
		if err != nil {
			return fmt.Errorf("mcp %s %s: status %d: %w", c.name, method, resp.StatusCode, err)
		}
		return fmt.Errorf("mcp %s %s: status %d: %s", c.name, method, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	switch {
	case strings.Contains(ct, "text/event-stream"):
		msg, err := readSSEJSONRPCResponse(resp.Body, id)
		if err != nil {
			return fmt.Errorf("mcp %s %s: %w", c.name, method, err)
		}
		return decodeRPCResult(c.name, method, msg, result)
	case strings.Contains(ct, "application/json") || ct == "" || strings.Contains(ct, "json"):
		raw, err := readRPCBody(resp.Body)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return fmt.Errorf("mcp %s %s: empty response", c.name, method)
		}
		msg, err := decodeRPCMessage(raw)
		if err != nil {
			return fmt.Errorf("mcp %s %s: decode: %w", c.name, method, err)
		}
		if got, ok := msg.id(); !ok || got != id {
			return fmt.Errorf("mcp %s %s: response ID does not match request %d", c.name, method, id)
		}
		return decodeRPCResult(c.name, method, msg, result)
	default:
		if method == "initialize" {
			return unsupportedInitialize(resp, fmt.Sprintf("content-type %q", ct))
		}
		return fmt.Errorf("mcp %s %s: unexpected content-type %q", c.name, method, ct)
	}
}

func (c *RemoteClient) notifyStreamable(ctx context.Context, method string, params any) error {
	if c.closing.started.Load() {
		return errors.New("mcp client closed")
	}
	reqBody := map[string]any{
		"jsonrpc": "2.0", "method": method, "params": params,
	}
	body, err := marshalRPCMessage(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid := c.sessionID.Load(); sid != nil {
		req.Header.Set("Mcp-Session-Id", *sid)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 202 Accepted or 2xx with empty body is fine.
	if resp.StatusCode == http.StatusAccepted || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return fmt.Errorf("mcp %s %s: status %d: %s", c.name, method, resp.StatusCode, strings.TrimSpace(string(snippet)))
}

// readSSEJSONRPCResponse reads an SSE stream until a JSON-RPC response with matching id.
func readSSEJSONRPCResponse(r io.Reader, wantID int64) (rpcMessage, error) {
	sc := bufio.NewScanner(r)
	// Allow large tool results.
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 4<<20)
	var dataLines []string
	dataBytes := 0
	flush := func() (rpcMessage, bool, error) {
		dataBytes = 0
		if len(dataLines) == 0 {
			return nil, false, nil
		}
		data := strings.Join(dataLines, "\n")
		dataLines = nil
		data = strings.TrimSpace(data)
		if data == "" {
			return nil, false, nil
		}
		msg, err := decodeRPCMessage([]byte(data))
		if err != nil {
			return nil, false, nil // ignore non-JSON events
		}
		if id, ok := msg.id(); !ok || id != wantID {
			return nil, false, nil
		}
		return msg, true, nil
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if msg, ok, err := flush(); err != nil {
				return nil, err
			} else if ok {
				return msg, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataBytes += len(line) + 1
			if dataBytes > maxRPCMessageBytes {
				return nil, errors.New("mcp SSE event exceeds 8 MiB")
			}
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			continue
		}
		// Ignore event:/id:/retry:
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if msg, ok, err := flush(); err != nil {
		return nil, err
	} else if ok {
		return msg, nil
	}
	return nil, errors.New("sse stream ended without response")
}

// --- legacy HTTP+SSE (2024-11-05) ---

func (c *RemoteClient) startLegacySSE(ctx context.Context, origin remoteOrigin) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL, nil)
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("mcp %s sse connect: %w", c.name, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		_ = resp.Body.Close()
		return fmt.Errorf("mcp %s sse connect: status %d: %s", c.name, resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	// Single reader: wait for endpoint, then dispatch JSON-RPC responses.
	endpointCh := make(chan string, 1)
	c.sseDone = make(chan struct{})
	go c.legacySSELoop(ctx, resp, origin, endpointCh)

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.sseDone:
		return fmt.Errorf("mcp %s sse ended: %w", c.name, c.sseErr)
	case c.messageURL = <-endpointCh:
	}
	return nil
}

func (o remoteOrigin) resolveMessageURL(base *url.URL, endpoint string) (string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" || strings.ContainsAny(endpoint, " \t\r\n\\") {
		return "", errors.New("invalid mcp SSE endpoint")
	}
	ref, err := url.Parse(endpoint)
	if err != nil || strings.HasPrefix(endpoint, "//") && ref.Host == "" {
		return "", errors.New("invalid mcp SSE endpoint")
	}
	target := base.ResolveReference(ref)
	if err := o.check(target); err != nil {
		return "", err
	}
	return target.String(), nil
}

func (c *RemoteClient) legacySSELoop(ctx context.Context, resp *http.Response, origin remoteOrigin, endpointCh chan<- string) {
	body := resp.Body
	var readErr error = io.EOF
	defer func() {
		c.sseErr = readErr
		close(c.sseDone)
	}()
	defer body.Close()
	stop := context.AfterFunc(ctx, func() { _ = body.Close() })
	defer stop()
	sc := bufio.NewScanner(body)
	buf := make([]byte, 0, 64*1024)
	sc.Buffer(buf, 4<<20)
	var eventType string
	var dataLines []string
	dataBytes := 0
	endpointSent := false
	flush := func() error {
		data := strings.TrimSpace(strings.Join(dataLines, "\n"))
		et := eventType
		eventType = ""
		dataLines = nil
		dataBytes = 0
		if et == "endpoint" || !endpointSent && (strings.HasPrefix(data, "/") || strings.HasPrefix(data, "http")) {
			// Resolve relative paths against the final SSE URL, but always
			// authorize against the original configuration. Publish only once.
			target, err := origin.resolveMessageURL(resp.Request.URL, data)
			if err != nil {
				return err
			}
			if !endpointSent {
				endpointSent = true
				endpointCh <- target
			}
			return nil
		}
		if data == "" {
			return nil
		}
		msg, err := decodeRPCMessage([]byte(data))
		if err != nil {
			return nil
		}
		id, ok := msg.id()
		if !ok {
			return nil
		}
		c.pendingMu.Lock()
		if ch, ok := c.pending[id]; ok {
			select {
			case ch <- msg:
			default:
			}
		}
		c.pendingMu.Unlock()
		return nil
	}
	for {
		if ctx.Err() != nil {
			readErr = ctx.Err()
			return
		}
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				readErr = err
			}
			return
		}
		line := sc.Text()
		if line == "" {
			if err := flush(); err != nil {
				readErr = err
				return
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataBytes += len(line) + 1
			if dataBytes > maxRPCMessageBytes {
				readErr = errors.New("mcp SSE event exceeds 8 MiB")
				return
			}
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
}

func (c *RemoteClient) callLegacy(ctx context.Context, method string, params any, result any) error {
	if c.closing.started.Load() {
		return errors.New("mcp client closed")
	}
	if c.messageURL == "" {
		return errors.New("mcp sse: message endpoint not ready")
	}
	select {
	case <-c.sseDone:
		return fmt.Errorf("mcp %s sse ended: %w", c.name, c.sseErr)
	default:
	}
	id := c.nextID.Add(1)
	reqBody := map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": params,
	}
	body, err := marshalRPCMessage(reqBody)
	if err != nil {
		return err
	}

	respCh := make(chan rpcMessage, 1)
	c.pendingMu.Lock()
	c.pending[id] = respCh
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
	}()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.messageURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")

	// Serialize POSTs; responses arrive on SSE.
	c.mu.Lock()
	resp, err := c.http.Do(req)
	if err != nil {
		c.mu.Unlock()
		return fmt.Errorf("mcp %s %s: %w", c.name, method, err)
	}
	// Some servers return JSON on POST; others return 202 and reply on SSE.
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	status := resp.StatusCode
	raw, readErr := readRPCBody(resp.Body)
	_ = resp.Body.Close()
	c.mu.Unlock()
	if readErr != nil {
		return fmt.Errorf("mcp %s %s: %w", c.name, method, readErr)
	}

	if status < 200 || status >= 300 {
		return fmt.Errorf("mcp %s %s: status %d: %s", c.name, method, status, strings.TrimSpace(string(raw)))
	}

	if strings.Contains(ct, "application/json") && len(bytes.TrimSpace(raw)) > 0 {
		msg, err := decodeRPCMessage(raw)
		if err != nil {
			return fmt.Errorf("mcp %s %s: decode: %w", c.name, method, err)
		}
		if _, hasID := msg["id"]; hasID {
			if got, ok := msg.id(); !ok || got != id {
				return fmt.Errorf("mcp %s %s: response ID does not match request %d", c.name, method, id)
			}
			return decodeRPCResult(c.name, method, msg, result)
		}
	}

	var msg rpcMessage
	select {
	case <-ctx.Done():
		return ctx.Err()
	case msg = <-respCh:
	case <-c.sseDone:
		// The reader may have queued the matching response immediately before EOF.
		select {
		case msg = <-respCh:
		default:
			return fmt.Errorf("mcp %s sse ended: %w", c.name, c.sseErr)
		}
	}
	if msg == nil {
		return errors.New("mcp sse: connection closed")
	}
	return decodeRPCResult(c.name, method, msg, result)
}

func (c *RemoteClient) notifyLegacy(ctx context.Context, method string, params any) error {
	if c.messageURL == "" {
		return errors.New("mcp sse: message endpoint not ready")
	}
	reqBody := map[string]any{
		"jsonrpc": "2.0", "method": method, "params": params,
	}
	body, err := marshalRPCMessage(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.messageURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	c.applyHeaders(req)
	req.Header.Set("Content-Type", "application/json")
	c.mu.Lock()
	defer c.mu.Unlock()
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusAccepted || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
	return fmt.Errorf("mcp %s %s: status %d: %s", c.name, method, resp.StatusCode, strings.TrimSpace(string(snippet)))
}
