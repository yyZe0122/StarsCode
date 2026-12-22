package localipc

//go:generate go run ../../cmd/ipcgen

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/session"
)

const (
	frameTimeout       = 5 * time.Second
	maxControlReplies  = 32
	maxHandoffPreviews = 2
)

var errSlowClient = errors.New("localipc: connection send queue is full")

// ErrDesktopUpdateExitIfIdle reports the final frame, never permission to
// close Core. The host must independently verify the peer and idle state.
var ErrDesktopUpdateExitIfIdle = errors.New("localipc: desktop update exit if idle")

func (h HelloAck) Supports(group string) bool {
	return h.Major == ProtocolMajor && h.Minor == ProtocolMinor && slices.Contains(h.Capabilities, group)
}

func (h HelloAck) Allows(method string) bool {
	spec, ok := Methods[method]
	if !ok || h.Major != ProtocolMajor || h.Minor != ProtocolMinor || !validMode(h.Mode) ||
		!spec.Ephemeral && h.Mode != ModePersistent {
		return false
	}
	if len(spec.SubscriptionMethods) != 0 {
		// The connection owner checks the specific subscription before cancelling.
		return slices.ContainsFunc(spec.SubscriptionMethods, h.Allows)
	}
	// Required fields gate the whole method before its arguments are decoded.
	if method == ListWorkflowSessions && !allowsField(h.Capabilities, method, "view") ||
		method == TurnUsage && !allowsField(h.Capabilities, method, "tree_id") {
		return false
	}
	return slices.Contains(h.Capabilities, spec.Group) || spec.Connection == "either"
}

// Permission to use a field never grants access to the enclosing method.
func allowsField(caps []string, method, field string) bool {
	return slices.Contains(caps, Methods[method].Conditions[field])
}

func validMode(mode Mode) bool { return mode == ModePersistent || mode == ModeEphemeral }

func validGroups(caps []string) bool {
	for _, group := range caps {
		if !slices.Contains(Groups(), group) {
			return false
		}
	}
	return true
}

func decodeHello(o object) (Frame, error) {
	var h Hello
	if err := o.decode(map[string]any{
		"major": &h.Major, "minor": &h.Minor, "capabilities": &h.Capabilities,
	}, nil); err != nil {
		return nil, err
	}
	if err := normalizeWireCapabilities(h.Capabilities); err != nil {
		return nil, err
	}
	return h, nil
}

func decodeHelloAck(o object) (Frame, error) {
	var h HelloAck
	if err := o.decode(map[string]any{
		"major": &h.Major, "minor": &h.Minor, "capabilities": &h.Capabilities, "instance_id": &h.InstanceID, "mode": &h.Mode,
	}, nil); err != nil {
		return nil, err
	}
	if !validMode(h.Mode) || !validGroups(h.Capabilities) {
		return nil, errors.New("localipc: invalid mode or group")
	}
	if err := checkInstanceID(h.InstanceID); err != nil {
		return nil, err
	}
	if err := normalizeWireCapabilities(h.Capabilities); err != nil {
		return nil, err
	}
	return h, nil
}

func validateCapabilities(names []string) error {
	for _, name := range names {
		if len(name) > 64 || !tokenPattern.MatchString(name) {
			return errors.New("localipc: invalid capability")
		}
	}
	return nil
}

func sortedCapabilities(names []string) []string {
	list := append([]string{}, names...)
	slices.Sort(list)
	return slices.Compact(list)
}

func normalizeWireCapabilities(names []string) error {
	if err := validateCapabilities(names); err != nil {
		return err
	}
	slices.Sort(names)
	for i := 1; i < len(names); i++ {
		if names[i-1] == names[i] {
			return errors.New("localipc: duplicate capability")
		}
	}
	return nil
}

func checkInstanceID(id string) error {
	if !hexIDPattern.MatchString(id) {
		return errors.New("localipc: invalid instance_id")
	}
	return nil
}

func intersectCapabilities(sorted, offered []string) []string {
	offers := make(map[string]struct{}, len(offered))
	for _, name := range offered {
		offers[name] = struct{}{}
	}
	common := []string{}
	for _, name := range sorted {
		if _, ok := offers[name]; ok {
			common = append(common, name)
		}
	}
	return common
}

// Server owns one Core instance's write receipts and committed tree views.
// Serve can be called concurrently with other connections, Seed and Publish.
type Server struct {
	db           *session.SQLiteStore
	mode         Mode
	instanceID   string
	capabilities []string
	host         Host
	rules        turnRulesHost
	interactions interactionHost
	handoffs     handoffHost
	latestRoot   latestRootHost
	listRoots    listRootsHost
	rootHistory  rootHistoryHost
	taskHistory  taskHistoryHost
	index        workspaceIndexHost
	catalog      configCatalogHost
	manage       configManageHost
	probe        providerProbeHost
	discover     providerModelsDiscoverHost
	preset       presetModelsDiscoverHost
	refresh      modelMetadataRefreshHost
	checkCLI     officialCLICheckHost
	cliManage    officialManagementHost
	checkSetup   officialSetupCheckHost
	cliModels    officialModelsDiscoverHost
	acpInspector acpInspectHost
	logs         logsHost
	now          func() time.Time

	writeMu sync.Mutex
	writes  map[string]*receipt
	trees   sync.Map // tree ID -> *tree
	pinTree func(context.Context, string, func() bool) func()
}

// Each advertised group must have a complete implementation before any
// connection can dispatch a request to it.
type CoreHost interface {
	Host
	turnRulesHost
	interactionHost
	handoffHost
	latestRootHost
	rootViewHost
	listRootsHost
	sharedContextHost
	steeringHost
	rootHistoryHost
	rootTurnsHost
	taskHistoryHost
	workspaceIndexHost
	checkpointHost
	rootWorktreeHost
	taskCancelHost
	sessionManageHost
	sessionArchiveHost
	sessionPinHost
	sessionResolveHost
}
type ProfilesHost interface {
	configCatalogHost
	configManageHost
	modelRulesHost
	modelUsageHost
	turnUsageHost
	profileUsageHost
	profilesReadHost
	profilesManageHost
	profileUseHost
}
type MediaHost interface {
	mediaHost
	mediaVideoHost
	mediaReadHost
	mediaExportHost
}
type WorkflowsHost interface {
	workflowsReadHost
	workflowsManageHost
	workflowsUseHost
	workflowsRunHost
	workflowsViewHost
	workflowsControlHost
	workflowRunsHost
	checkpointHost
}
type InspectionHost interface {
	workspaceDiffHost
	workspaceGitSummaryHost
	mcpProbeHost
	providerProbeHost
	providerModelsDiscoverHost
	presetModelsDiscoverHost
	modelMetadataRefreshHost
	officialCLICheckHost
	officialManagementHost
	officialQuotaHost
	officialSetupCheckHost
	officialModelsDiscoverHost
	acpInspectHost
}

func NewServer(instanceID string, mode Mode, capabilities []string, host Host, db *session.SQLiteStore) (*Server, error) {
	if err := checkInstanceID(instanceID); err != nil {
		return nil, err
	}
	if host == nil || db == nil || !validMode(mode) || !validGroups(capabilities) {
		return nil, errors.New("localipc: invalid host, mode or group")
	}
	capabilities = sortedCapabilities(capabilities)
	core, _ := host.(CoreHost)
	profiles, _ := host.(ProfilesHost)
	media, _ := host.(MediaHost)
	workflows, _ := host.(WorkflowsHost)
	inspection, _ := host.(InspectionHost)
	logs, _ := host.(logsHost)
	for group, impl := range map[string]any{GroupCore: core, GroupProfiles: profiles, GroupMedia: media, GroupWorkflows: workflows, GroupInspection: inspection, GroupDiagnostics: logs} {
		if slices.Contains(capabilities, group) && impl == nil {
			return nil, errors.New("localipc: incomplete host for " + group)
		}
	}
	return &Server{
		db: db, mode: mode, instanceID: instanceID, capabilities: capabilities, host: host, rules: core, interactions: core,
		handoffs: core, latestRoot: core, listRoots: core, rootHistory: core, now: time.Now,
		catalog: profiles, manage: profiles, probe: inspection, discover: inspection, preset: inspection, refresh: inspection, checkCLI: inspection,
		cliManage: inspection, checkSetup: inspection, cliModels: inspection, acpInspector: inspection, logs: logs, index: core, taskHistory: core, writes: make(map[string]*receipt),
	}, nil
}

type frameConn struct {
	net.Conn
	now                       func() time.Time
	logs                      logsMode
	readPayload, writePayload int
}

func (c frameConn) readHandshake(deadline time.Time) (Frame, error) {
	if err := c.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
		return nil, err
	}
	return readBodyLimit(c.Conn, header, MaxPayloadBytes, decodeFrame)
}

func (c frameConn) readReady(decode func([]byte) (Frame, error)) (Frame, error) {
	if err := c.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(c.Conn, header[:1]); err != nil {
		return nil, err
	}
	if err := c.SetReadDeadline(c.now().Add(frameTimeout)); err != nil {
		return nil, partialFrameError(err)
	}
	if _, err := io.ReadFull(c.Conn, header[1:]); err != nil {
		return nil, partialFrameError(err)
	}
	return readBodyLimit(c.Conn, header, max(c.readPayload, MaxPayloadBytes), func(body []byte) (Frame, error) {
		if c.logs == logsDedicated && len(body)+frameHeaderSize > LogsFrameBytes {
			return nil, ErrFrameSize
		}
		return decode(body)
	})
}

func (c frameConn) write(raw []byte, handshakeDeadline time.Time) error {
	if err := c.prepareWrite(raw, handshakeDeadline); err != nil {
		return err
	}
	return writeBytes(c.Conn, raw)
}

func (c frameConn) prepareWrite(raw []byte, handshakeDeadline time.Time) error {
	if len(raw) > c.frameLimit(c.writePayload) {
		return ErrFrameSize
	}
	deadline := c.now().Add(frameTimeout)
	if !handshakeDeadline.IsZero() && handshakeDeadline.Before(deadline) {
		deadline = handshakeDeadline
	}
	return c.SetWriteDeadline(deadline)
}

// Serve takes ownership of conn. The first frame must be hello. Ready begins
// after the complete hello_ack has been written and ends when conn is closed.
func (s *Server) Serve(conn net.Conn) error {
	return s.serve(conn, false)
}

// ServeLogs takes ownership of conn and accepts only a dedicated logs handshake.
func (s *Server) ServeLogs(conn net.Conn) error {
	return s.serve(conn, true)
}

func (s *Server) serve(conn net.Conn, logsOnly bool) error {
	wire := frameConn{Conn: conn, now: s.now}
	ack, err := s.handshake(wire, logsOnly)
	if err != nil {
		_ = conn.Close()
		return err
	}
	wire.logs = ack.logsMode()
	if ack.Supports(GroupCore) {
		wire.readPayload, wire.writePayload = MaxHandoffStartPayloadBytes, MaxHandoffPreviewPayloadBytes
	} else if ack.Supports(GroupWorkflows) {
		wire.readPayload = MaxTurnPayloadBytes
	}
	c := &serverConn{
		server: s, wire: wire, ack: ack, capabilities: ack.Capabilities,
		profileCandidates: ack.Supports(GroupProfiles), videoInput: ack.Supports(GroupMedia),
		imageChunked: ack.Supports(GroupMedia), mediaOutput: ack.Supports(GroupMedia), allowRecall: ack.Supports(GroupCore),
		previewBusy:   make(chan struct{}, maxControlReplies),
		subscriptions: make(map[string]*rootStream), requests: make(map[string]localReceipt),
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	return c.serveReady()
}

func (s *Server) handshake(wire frameConn, logsOnly bool) (HelloAck, error) {
	deadline := wire.now().Add(frameTimeout)
	frame, err := wire.readHandshake(deadline)
	if err != nil {
		return HelloAck{}, err
	}
	hello, ok := frame.(Hello)
	switch {
	case !ok:
		return HelloAck{}, failHandshake(wire, deadline, Error{Code: "protocol_error"})
	case hello.Major != ProtocolMajor || hello.Minor != ProtocolMinor:
		major := uint32(ProtocolMajor)
		return HelloAck{}, failHandshake(wire, deadline, Error{Code: "version_mismatch", SupportedMajor: &major})
	default:
		ack := HelloAck{
			Major: ProtocolMajor, Minor: ProtocolMinor, Mode: s.mode,
			Capabilities: intersectCapabilities(s.capabilities, hello.Capabilities),
			InstanceID:   s.instanceID,
		}
		if !validGroups(hello.Capabilities) || slices.Contains(hello.Capabilities, GroupDiagnostics) && len(hello.Capabilities) != 1 {
			return HelloAck{}, failHandshake(wire, deadline, Error{Code: CodeProtocolError})
		}
		if logsOnly && ack.logsMode() != logsDedicated {
			return HelloAck{}, failHandshake(wire, deadline, Error{Code: "protocol_error"})
		}
		return ack, wire.write(fixedFrame(ack), deadline)
	}
}

func failHandshake(wire frameConn, deadline time.Time, problem Error) error {
	if err := wire.write(fixedFrame(problem), deadline); err != nil {
		return err
	}
	return problem
}

type localReceipt struct {
	signature requestSignature
	reply     []byte
	tree      *tree // original successful subscribe, including after unsubscribe
	workflow  *receipt
	cancel    context.CancelFunc
}

type outbound struct {
	reply       []byte
	preview     bool
	previewBusy bool
	logControl  *Request
	tree        *tree
	id          string
	stream      *rootStream // at most one ready marker per physical subscription
	count       int
	streamEnd   bool
	sent        chan bool // False if deletion replaced the workflow frame.
	removedCode string
	head        int64
	terminal    bool
}

type serverConn struct {
	ack               HelloAck
	server            *Server
	wire              frameConn
	capabilities      []string
	videoInput        bool
	imageChunked      bool
	mediaOutput       bool
	allowRecall       bool
	continuity        bool // Reader-owned. Async handlers capture the grant at dispatch.
	toolCalls         bool
	profileCandidates bool

	// The reader owns subscription receipts, except on dedicated logs connections.
	// Physical root streams, including queued and unconfirmed data, use mu.
	subscriptions map[string]*rootStream
	requests      map[string]localReceipt
	logStream     *logsStream

	// The outbox lock never covers a socket operation. Closing done lets the
	// transport closer interrupt a blocked writer or reader independently.
	mu              sync.Mutex
	queue           []outbound
	controls        int
	previews        int
	previewBusy     chan struct{}
	workflowReaders int
	wake            chan struct{}
	done            chan struct{}
	rejecting       bool
	endErr          error // set before done closes
}

func (c *serverConn) serveReady() error {
	ctx, cancel := context.WithCancel(context.Background())
	transportClosed := make(chan struct{})
	go func() {
		<-c.done
		cancel()
		_ = c.wire.Close()
		close(transportClosed)
	}()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.writeLoop()
	}()
	decode := decodeServerFrame
	if c.wire.logs == logsDedicated {
		decode = decodeLogsServerFrame
	}
	for {
		frame, err := c.wire.readReady(decode)
		if err != nil {
			c.stop(err)
			break
		}
		if ack, ok := frame.(SubscribeApplied); ok && c.ack.Supports(GroupCore) && c.wire.logs != logsDedicated {
			c.applySubscription(ack)
			continue
		}
		if exit, ok := frame.(DesktopUpdateExitIfIdle); ok {
			if c.ack.Mode == ModePersistent && c.wire.logs != logsDedicated && c.ack.Supports(GroupCore) && exit.InstanceID == c.ack.InstanceID {
				c.stop(ErrDesktopUpdateExitIfIdle)
			} else {
				c.stop(Error{Code: CodeProtocolError})
			}
			break
		}
		req, ok := frame.(Request)
		if !ok {
			c.reject()
			break
		}
		select {
		case <-c.done:
		default:
			if err := c.dispatch(ctx, req); err == nil {
				continue
			}
			c.reject()
		}
		break
	}
	<-transportClosed
	<-writerDone
	for id, receipt := range c.requests {
		if receipt.tree != nil {
			c.unsubscribe(id)
		}
	}
	return c.endErr
}

func (c *serverConn) dispatch(ctx context.Context, req Request) error {
	if req.Method == TurnRules && slices.Contains(c.capabilities, GroupCore) {
		params, err := decodeTurnRulesParams(req.Params.(object))
		if err != nil {
			return err
		}
		req.Params = params
	}
	if req.InstanceID != c.server.instanceID {
		c.reply(errorReply(req.RequestID, "instance_changed"))
		return nil
	}
	ack := c.ack
	turn, gatedStart := req.Params.(gatedTurnFields)
	if !ack.Allows(req.Method) || hasAttachments(turn.fields) && !allowsField(c.capabilities, req.Method, "attachments") ||
		turn.fields["profile_ref"] != nil && !allowsField(c.capabilities, req.Method, "profile_ref") {
		c.reply(errorReply(req.RequestID, CodeUnsupportedCommand))
		return nil
	}
	if logsMethod(req.Method) {
		return c.dispatchLogs(ctx, req)
	}
	if workflowViewMethod(req.Method) {
		return c.dispatchWorkflowView(ctx, req)
	}
	if req.Method == ProfilePreflight {
		p, err := decodeProfilePreflightParams(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		p.NoProfileCandidates = !c.profileCandidates
		p.NoAntigravity = c.server.mode == ModeEphemeral
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := c.server.host.(profileUseHost).ProfilePreflight(ctx, p)
			if err == nil && (v.Ref != p.Ref || !p.IncludeBudget && v.Budget != nil) {
				return nil, CommandError("invalid_result")
			}
			return v, profileUseError(err)
		})
		return nil
	}
	if gatedStart {
		if turn.err != nil {
			return turn.err
		}
		params, err := decodeStartTurn(turn.fields, turn.payloadBytes)
		if err != nil {
			return err
		}
		req.Params = params
	}
	if mediaMethod(req.Method) {
		if req.Params == ErrFrameSize {
			return ErrFrameSize
		}
		params, err := decodeMediaParams(req.Method, req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		if chunkedUpload(req.Method) && !params.(interface{ mediaReply() mediaReply }).mediaReply().uploadAllowed(c.imageChunked, c.videoInput) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		switch p := params.(type) {
		case MediaReadParams:
			p.VideoInput = c.videoInput
			c.readTreeReply(ctx, req.RequestID, p.TreeID, "media_not_found", func(ctx context.Context) (any, error) {
				v, err := c.server.host.(mediaReadHost).MediaRead(ctx, p)
				if err == nil && !p.VideoInput && videoMIME(v.MIME) {
					return nil, CommandError("unsupported_command")
				}
				return p.mediaReply().checked(v, err)
			})
			return nil
		case MediaStatParams:
			p.VideoInput = c.videoInput
			c.readCommand(req.RequestID, func() (any, error) {
				v, err := c.server.host.(mediaHost).MediaStat(ctx, p)
				if err == nil && !p.VideoInput && videoMIME(v.MIME) {
					return nil, CommandError("unsupported_command")
				}
				return p.mediaReply().checked(v, err)
			})
			return nil
		}
		req.Params = params
	}
	if profileMethod(req.Method) {
		if req.Method == ProfileSave && !c.profileCandidates && hasProfileCandidateField(req.Params.(json.RawMessage)) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		params, err := decodeProfileParams(req.Method, req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		if Methods[req.Method].Access == "read" {
			c.readCommand(req.RequestID, func() (any, error) {
				return readProfile(ctx, c.server.host.(profilesReadHost), req.RequestID, params, c.profileCandidates, c.profileCandidates)
			})
			return nil
		}
		if p, ok := params.(ProfileSaveParams); ok {
			p.NoProfileCandidates = !c.profileCandidates
			params = p
		}
		req.Params = params
	}
	if workflowMethod(req.Method) {
		params, err := decodeWorkflowParams(req.Method, req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		if p, ok := params.(WorkflowPreflightParams); ok {
			p.NoProfileCandidates = !c.profileCandidates
			params = p
		}
		if Methods[req.Method].Access == "read" {
			c.readCommand(req.RequestID, func() (any, error) {
				return readWorkflow(ctx, c.server.host, req.RequestID, params)
			})
			return nil
		}
		req.Params = params
	}
	if checkpointMethod(req.Method) {
		return c.dispatchCheckpoint(ctx, req)
	}
	if rootWorktreeMethod(req.Method) {
		return c.dispatchRootWorktree(ctx, req)
	}
	if workspaceIndexMethod(req.Method) {
		return c.dispatchWorkspaceIndex(ctx, req)
	}
	if executionIndexMethod(req.Method) {
		return c.dispatchExecutionIndex(ctx, req)
	}
	if workspaceGitMethod(req.Method) {
		return c.dispatchWorkspaceGit(ctx, req)
	}
	if steeringMethod(req.Method) {
		return c.dispatchSteering(ctx, req)
	}
	if rootTurnsMethod(req.Method) {
		return c.dispatchRootTurns(ctx, req)
	}
	if taskHistoryMethod(req.Method) {
		return c.dispatchTaskHistory(ctx, req)
	}
	if inspectionMethod(req.Method) {
		return c.dispatchInspection(ctx, req)
	}
	if configMethod(req.Method) {
		return c.dispatchConfig(ctx, req)
	}
	if sharedContextMethod(req.Method) {
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return errSharedContext
		}
		req.Params, err = decodeParams(req.Method, o, nil)
		if err != nil {
			return err
		}
	}
	if handoffQuery(req.Method) || req.Method == ToolCallCapabilities {
		raw := req.Params.(object)
		params, err := decodeParams(req.Method, raw, nil)
		if err != nil {
			return err
		}
		req.Params = params
	}
	if lacksOfficialAuth(ack, req.Params) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	switch req.Method {
	case HandoffCapabilities:
		c.continuity = c.enqueueControl(outbound{reply: fixedFrame(Result{RequestID: req.RequestID,
			Value: HandoffCapabilitiesResult{Version: HandoffCapabilitiesVersion}})})
	case ToolCallCapabilities:
		c.toolCalls = c.enqueueControl(outbound{reply: fixedFrame(Result{RequestID: req.RequestID,
			Value: ToolCallCapabilitiesResult{Version: ToolCallCapabilitiesVersion}})})
	case methodPing:
		if c.wire.logs == logsDedicated {
			params, err := parseObject(req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			if _, err := decodeParams(req.Method, params, nil); err != nil {
				return err
			}
		}
		c.reply(fixedFrame(Result{RequestID: req.RequestID, Value: Empty{}}))
	case methodStatus:
		p := req.Params.(RunParams)
		c.readProjection(ctx, req.RequestID, p.TreeID, "not_found", func(ctx context.Context, h *historyReply) (any, error) {
			status, err := scopedHost(ctx, c.server.host).Status(p)
			// A terminal status is visible after publication. Capture a finite
			// stream boundary even when the delivery window is awaiting ACKs.
			if err == nil && status.State != "running" && h.tree != nil {
				h.tree.mu.Lock()
				status.HeadSeq = h.tree.head
				h.tree.mu.Unlock()
			}
			return status, err
		})
	case GetCommandReceipt:
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		p, err := decodeReceiptParams(o)
		if err != nil {
			return err
		}
		continuity := c.continuity
		c.readCommand(req.RequestID, func() (any, error) { return c.commandReceipt(ctx, p, continuity) })
	case LatestRoot:
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		params, err := decodeLatestRootParams(o)
		if err == errInvalidWorkspace {
			c.reply(errorReply(req.RequestID, string(errInvalidWorkspace)))
			return nil
		}
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			return c.server.latestRoot.LatestRootID(context.Background(), params)
		})
	case RootView:
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		params, err := decodeRootViewParams(o)
		if err != nil {
			return err
		}
		c.readProjection(ctx, req.RequestID, params.TreeID, "not_found", func(ctx context.Context, _ *historyReply) (any, error) {
			result, err := scopedHost(ctx, c.server.host).(rootViewHost).RootView(params)
			if err == nil && result.RootView.TreeID != params.TreeID {
				return nil, CommandError("invalid_result")
			}
			return result, err
		})
	case ListRoots:
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		params, err := decodeListRootsParams(o)
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			return c.server.listRoots.ListRoots(context.Background(), params)
		})
	case RootHistory:
		raw := req.Params.(json.RawMessage)
		if missingHistoryCapability(raw, true, allowsField(c.capabilities, req.Method, "include_media")) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		o, err := parseObject(raw)
		if err != nil {
			return err
		}
		params, err := decodeRootHistoryParams(o)
		if err != nil {
			return err
		}
		params.ModelFallbackNotice = slices.Contains(c.capabilities, GroupCore)
		params.ProfileModelCandidates = c.profileCandidates
		params.ToolCalls = c.toolCalls
		params.Steering = allowsSteering(c.capabilities)
		c.readHistory(ctx, req.RequestID, params.TreeID, func(ctx context.Context) (any, error) {
			result, err := c.server.rootHistory.RootHistory(ctx, params)
			if err == nil && !result.Matches(params) {
				return nil, CommandError("invalid_result")
			}
			if params.IncludeInput || params.IncludeMedia || params.ProfileModelCandidates || params.Steering {
				return result, historyError(err)
			}
			return result, err
		})
	case TurnRules:
		c.readCommand(req.RequestID, func() (any, error) { return c.server.rules.TurnRules(req.Params.(TurnRulesParams)) })
	case GetInteraction:
		params, err := decodeInteractionParams(req.Params.(object))
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := c.server.interactions.GetInteraction(params)
			if params.Kind == QuestionKind {
				if err == nil && v.Interaction.InteractionParams != params {
					return nil, CommandError("invalid_result")
				}
				return v, questionError(GetInteraction, err)
			}
			if !slices.Contains(c.capabilities, GroupMedia) {
				v.Interaction.Media = nil
				return v, err
			}
			if !c.videoInput && containsVideo(v) {
				v.Interaction.Media = withoutVideos(v.Interaction.Media)
			}
			if err == nil && v.Interaction.InteractionParams != params {
				return nil, CommandError("invalid_result")
			}
			return v, profileUseError(err)
		})
	case ReadSharedContext:
		c.readSharedContext(ctx, req.RequestID, req.Params.(ReadSharedContextParams))
	case PrepareHandoff:
		p := req.Params.(PrepareHandoffParams)
		if p.Body != nil && !validHandoffBody(*p.Body) {
			c.reply(errorReply(req.RequestID, "invalid_handoff"))
			return nil
		}
		p.NoProfileCandidates = !c.profileCandidates
		p.NoAntigravity = c.server.mode == ModeEphemeral
		p.NoInputHistory = false
		p.Continuity = c.continuity
		p.AllowRecall = c.allowRecall
		p.MediaOutput = c.mediaOutput
		p.VideoInput = c.videoInput
		c.readHandoffPreview(req.RequestID, p)
	case GetTurnHandoff:
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := c.server.handoffs.GetTurnHandoff(req.Params.(RunParams))
			if allowsSharedContext(c.capabilities) {
				return v, sharedContextError(err)
			}
			if v.Handoff != nil {
				record := *v.Handoff
				record.Reason, record.Import = "", nil
				v.Handoff = &record
			}
			return v, err
		})
	case methodStartTurn, UpdateSharedContext, methodCancelRun, CancelTask, RenameRoot, DeleteRoot, SetRootArchived, SetRootPinned, ResolveRootRun, methodApproval, methodQuestion,
		ProfileSave, ProfileArchive, ProfileDelete, WorkflowSave, WorkflowArchive, WorkflowDelete, WorkflowStart,
		WorkflowDecide, WorkflowResolveRun, WorkflowSupplement, MediaUpload, MediaUploadBegin, MediaUploadChunk, MediaUploadCommit, MediaExport:
		if p, ok := req.Params.(StartTurnParams); ok {
			p.Continuity = c.continuity
			p.VideoInput = c.videoInput
			p.MediaOutput = c.mediaOutput
			p.AllowRecall = c.allowRecall
			p.NoProfileCandidates = !c.profileCandidates
			// A candidate list can name another driver even on a turn that
			// explicitly selects one, or in a later child admission.
			p.NoAntigravity = (p.MayUseAntigravity() || c.profileCandidates) && c.server.mode == ModeEphemeral
			req.Params = p
		}
		if req.Method == WorkflowStart {
			fields, err := parseTurnFields(req.Params.(json.RawMessage))
			if hasAttachments(fields) && !allowsField(c.capabilities, req.Method, "seed_attachment") {
				c.reply(errorReply(req.RequestID, "unsupported_command"))
				return nil
			}
			if err != nil {
				return errWorkflowParams
			}
			params, err := decodeWorkflowStartParams(fields)
			if err != nil {
				return err
			}
			params.MediaOutput = c.mediaOutput
			params.VideoInput = c.videoInput
			params.NoProfileCandidates = !c.profileCandidates
			req.Params = params
		}
		if workflowControlMethod(req.Method) {
			params, err := decodeWorkflowControlParams(req.Method, req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			if p, ok := params.(WorkflowDecideParams); ok && p.Action != "terminate" {
				p.NoProfileCandidates = !c.profileCandidates
				params = p
			}
			req.Params = params
		}
		if req.Method == CancelTask {
			params, err := decodeCancelTaskParams(req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			req.Params = params
		}
		if sessionManageMethod(req.Method) {
			params, err := decodeSessionManageParams(req.Method, req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			req.Params = params
		}
		if interactionMethod(req.Method) {
			params, err := decodeParams(req.Method, req.Params.(object), nil)
			if err != nil {
				return err
			}
			req.Params = params
		}
		c.writeCommand(req)
	case methodSubscribe, methodUnsubscribe:
		c.dispatchSubscription(ctx, req)
	default:
		c.reply(errorReply(req.RequestID, "unsupported_command"))
	}
	return nil
}

func (c *serverConn) writeCommand(req Request) {
	// Registration can start host work that outlives this connection.
	if !c.reserveControl(false) {
		return
	}
	r, code := c.server.registerWrite(req)
	if code != "" {
		c.enqueueReserved(outbound{reply: errorReply(req.RequestID, code)})
		return
	}
	c.waitReserved(r)
}

func (c *serverConn) readCommand(id string, run func() (any, error)) {
	c.readReply(id, nil, false, run)
}

func (c *serverConn) readReply(id string, history *historyReply, preview bool, run func() (any, error)) {
	r := &receipt{done: make(chan struct{}), preview: preview}
	if c.waitReply(r) {
		go func() {
			value, err := run()
			if err == nil {
				r.history = history
			}
			limit := MaxPayloadBytes
			if preview && err == nil {
				limit = MaxHandoffPreviewPayloadBytes
			}
			r.bytes, r.detailedBytes = encodeReply(id, value, err, c.wire.frameLimit(limit))
			close(r.done)
		}()
	} else if preview {
		// Bound the small busy replies separately. Backpressure the reader
		// on a flood without consuming a control slot or starting more work.
		select {
		case c.previewBusy <- struct{}{}:
			c.mu.Lock()
			if c.endErr == nil && !c.rejecting {
				c.pushLocked(outbound{reply: errorReply(id, "run_busy"), previewBusy: true})
			}
			c.mu.Unlock()
		case <-c.done:
		}
	}
}

func (c *serverConn) dispatchSubscription(ctx context.Context, req Request) {
	key := signature(req)
	if r, ok := c.requests[req.RequestID]; ok {
		if r.signature != key {
			c.reply(errorReply(req.RequestID, "request_id_conflict"))
		} else if r.workflow != nil {
			c.waitReply(r.workflow)
		} else {
			c.enqueueControl(outbound{reply: r.reply, tree: r.tree, id: req.RequestID})
		}
		return
	}

	var reply []byte
	var t *tree
	if len(c.requests) >= maxConnectionIDs && req.Method != methodUnsubscribe {
		c.reply(errorReply(req.RequestID, "idempotency_full"))
		return
	}
	switch params := req.Params.(type) {
	case SubscribeParams:
		reply, t = c.subscribe(ctx, req.RequestID, params)
	case WorkflowSubscribeParams:
		c.subscribeWorkflow(ctx, req.RequestID, key, params)
		return
	case UnsubscribeParams:
		owner := c.requests[params.SubscriptionID]
		method := owner.signature.method
		if !slices.Contains(Methods[req.Method].SubscriptionMethods, method) || !c.ack.Allows(method) {
			reply = c.reply(errorReply(req.RequestID, CodeUnsupportedCommand))
			break
		}
		if owner.cancel != nil {
			owner.cancel()
		} else {
			c.unsubscribe(params.SubscriptionID)
		}
		reply = c.reply(fixedFrame(Result{RequestID: req.RequestID, Value: Empty{}}))
	}
	if len(c.requests) < maxConnectionIDs {
		c.requests[req.RequestID] = localReceipt{signature: key, reply: reply, tree: t}
	}
}

func (c *serverConn) reply(raw []byte) []byte {
	c.enqueueControl(outbound{reply: raw})
	return raw
}

func (c *serverConn) enqueueControl(job outbound) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.reserveControlLocked(false) {
		return false
	}
	c.pushLocked(job)
	return true
}

func (c *serverConn) reserveControl(preview bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reserveControlLocked(preview)
}

func (c *serverConn) reserveControlLocked(preview bool) bool {
	if c.endErr != nil || c.rejecting {
		return false
	}
	if preview {
		if c.previews == maxHandoffPreviews {
			return false
		}
		c.previews++
		return true
	}
	if c.controls == maxControlReplies {
		c.stopLocked(errSlowClient)
		return false
	}
	c.controls++
	return true
}

func (c *serverConn) waitReply(r *receipt) bool {
	if !c.reserveControl(r.preview) {
		return false
	}
	c.waitReserved(r)
	return true
}

// Wait in a connection-scoped slot so the socket reader can detect a lost
// peer, even if the host is still executing the shared command.
func (c *serverConn) waitReserved(r *receipt) {
	select {
	case <-r.done:
		c.enqueueReceipt(r)
	default:
		go func() {
			select {
			case <-r.done:
				c.enqueueReceipt(r)
			case <-c.done:
			}
		}()
	}
}

func (c *serverConn) enqueueReceipt(r *receipt) {
	job := outbound{reply: r.bytes, preview: r.preview}
	if slices.Contains(c.capabilities, GroupCore) && len(r.detailedBytes) != 0 {
		job.reply = r.detailedBytes
	}
	if h := r.history; h != nil {
		job.tree, job.id, job.removedCode = h.tree, h.id, h.removedCode
		job.head = h.head
	}
	c.enqueueReserved(job)
}

func (c *serverConn) enqueueReserved(job outbound) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endErr == nil && !c.rejecting {
		c.pushLocked(job)
	}
}

// Each bounded workflow reader waits for its previous send, so no workflow
// can occupy more than one queue entry or borrow a root stream's allowance.
func (c *serverConn) enqueueStream(ctx context.Context, job outbound) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endErr != nil || c.rejecting || ctx.Err() != nil {
		return false
	}
	c.pushLocked(job)
	return true
}

func (c *serverConn) pushLocked(job outbound) {
	c.queue = append(c.queue, job)
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *serverConn) stop(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked(err)
}

func (c *serverConn) stopLocked(err error) {
	if c.endErr == nil {
		c.endErr = err
		c.queue = nil
		close(c.done)
	}
}

func (c *serverConn) reject() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endErr == nil {
		c.rejecting = true
		c.queue = nil
		c.pushLocked(outbound{reply: errorReply("", "protocol_error"), terminal: true})
	}
}

func (c *serverConn) next() (outbound, bool) {
	for {
		c.mu.Lock()
		if c.endErr != nil {
			c.mu.Unlock()
			return outbound{}, false
		}
		if len(c.queue) != 0 {
			job := c.queue[0]
			c.queue[0] = outbound{}
			c.queue = c.queue[1:]
			if stream := job.stream; stream != nil {
				if c.subscriptions[job.id] != stream {
					c.mu.Unlock()
					continue
				}
				job.reply, job.count = packEvents(job.id, stream.treeID, stream.frames[stream.sent:])
			} else if job.sent == nil && !job.streamEnd && !job.terminal && !job.preview && !job.previewBusy {
				c.controls--
			}
			c.mu.Unlock()
			return job, true
		}
		c.mu.Unlock()

		// Check controls before every physical record, including filtered ones.
		var changed <-chan struct{}
		if s := c.logStream; s != nil {
			changed = s.changed
			if changed == nil {
				if raw := c.nextLog(); raw != nil {
					return outbound{reply: raw}, true
				}
				continue
			}
		}
		select {
		case <-c.done:
			return outbound{}, false
		case <-c.wake:
		case <-changed:
			c.logStream.changed = nil
		}
	}
}

func (c *serverConn) isSending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.endErr == nil && !c.rejecting
}

func (c *serverConn) writeLoop() {
	for {
		job, ok := c.next()
		if !ok {
			return
		}
		if !job.terminal && !c.isSending() {
			continue
		}
		sent, err := c.writeOutbound(job)
		if err != nil {
			c.stop(err)
			return
		}
		if job.preview {
			// Even a dequeued preview may still block on a slow peer.
			c.mu.Lock()
			c.previews--
			c.mu.Unlock()
		} else if job.previewBusy {
			<-c.previewBusy
		}
		if job.sent != nil {
			job.sent <- sent
		}
		if job.terminal {
			c.stop(Error{Code: "protocol_error"})
			return
		}
	}
}

func (c *serverConn) writeOutbound(job outbound) (bool, error) {
	if job.logControl != nil {
		job.reply = c.logsControl(*job.logControl)
	}
	if job.tree == nil {
		return true, c.wire.write(job.reply, time.Time{})
	}
	if sent, err := c.writeTreeFrame(job); err != nil || sent || job.stream != nil {
		return sent, err
	}
	if job.removedCode != "" {
		return false, c.wire.write(errorReply(job.id, job.removedCode), time.Time{})
	}
	return false, c.wire.write(errorReply(job.id, "tree_not_found"), time.Time{})
}

// Check each frame after encoding and deadline setup, including a prefix the
// writer has already dequeued. Admission under the tree lock starts the send.
// Never hold that lock across transport I/O or charge a move to a write timeout.
func (c *serverConn) writeTreeFrame(job outbound) (bool, error) {
	t, raw, head := job.tree, job.reply, job.head
	for !t.removed.Load() {
		if err := c.wire.prepareWrite(raw, time.Time{}); err != nil {
			return false, err
		}
		if t.mu.TryLock() {
			removed := t.removed.Load() || head != 0 && t.head != head
			if !removed && job.stream != nil {
				removed = !c.admitBatch(job)
			}
			t.mu.Unlock()
			if removed {
				break
			}
			return true, writeBytes(c.wire.Conn, raw)
		}
		// Wait without spinning, then arm a fresh deadline.
		t.mu.Lock()
		t.mu.Unlock()
	}
	return false, nil
}

// Client owns an already-connected, handshaken stream. Send and Read may run
// at the same time. Use one reader to dispatch subscription frames to Cursor.
type Client struct {
	wire       frameConn
	ack        HelloAck
	continuity atomic.Bool
	toolCalls  atomic.Bool
	writeMu    sync.Mutex
	itemBatch  EventsBatch
	frameBytes int
	// Never retain prompts, titles or workspace paths while waiting for a reply.
	privateRequests sync.Map // request ID -> method or expected private reply
}

// A protected continuation can only be acknowledged on its original tree.
type turnReply struct {
	treeID           string
	mediaPrivacy     bool
	allowUnavailable bool
}

func NewClient(conn net.Conn, hello Hello) (_ *Client, err error) {
	wire := frameConn{Conn: conn, now: time.Now}
	deadline := wire.now().Add(frameTimeout)
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()
	raw, err := EncodeFrame(hello)
	if err != nil {
		return nil, err
	}
	if err := wire.write(raw, deadline); err != nil {
		return nil, err
	}
	frame, err := wire.readHandshake(deadline)
	if err != nil {
		return nil, err
	}
	switch f := frame.(type) {
	case Error:
		if f.RequestID == "" {
			switch {
			case f.Code == "protocol_error" && f.SupportedMajor == nil:
				return nil, f
			case f.Code == "version_mismatch" && f.SupportedMajor != nil &&
				*f.SupportedMajor > 0 && *f.SupportedMajor != hello.Major:
				return nil, f
			}
		}
	case HelloAck:
		if f.Major != ProtocolMajor || f.Major != hello.Major || f.Minor != ProtocolMinor || f.Minor != hello.Minor || f.logsMode() == logsMixed ||
			!slices.Equal(f.Capabilities, intersectCapabilities(f.Capabilities, hello.Capabilities)) {
			return nil, Error{Code: "protocol_error"}
		}
		wire.logs = f.logsMode()
		if f.Supports(GroupCore) {
			wire.readPayload, wire.writePayload = MaxHandoffPreviewPayloadBytes, MaxHandoffStartPayloadBytes
		} else if f.Supports(GroupWorkflows) {
			wire.writePayload = MaxTurnPayloadBytes
		}
		return &Client{wire: wire, ack: f}, nil
	}
	return nil, Error{Code: "protocol_error"}
}

func (c *Client) Negotiated() HelloAck {
	ack := c.ack
	ack.Capabilities = slices.Clone(ack.Capabilities)
	return ack
}

func (c *Client) Send(id, method string, params any) error {
	if !c.ack.Allows(method) {
		return Error{RequestID: id, Code: CodeUnsupportedCommand}
	}
	readMedia := c.ack.Supports(GroupMedia)
	var sessions ListSessionsParams
	if method == ListSessions {
		if err := checkTypedRequestParams(params, func(p ListSessionsParams) error {
			sessions = p
			sessions.Workspace = ""
			return nil
		}); err != nil {
			return err
		}
	}
	steering := steeringReply{method: method, id: id}
	if method == SteerTurn {
		if err := checkTypedRequestParams(params, func(p SteerTurnParams) error { steering.after = max(p.StartSeq, p.BindingSeq); return nil }); err != nil {
			return err
		}
	}
	if method == GetTurnSteers {
		if err := checkTypedRequestParams(params, func(p GetTurnSteersParams) error { steering.run, steering.id = p.RunID, p.SteerID; return nil }); err != nil {
			return err
		}
	}
	var taskHistory TaskHistoryParams
	if method == TaskHistory {
		if err := checkTypedRequestParams(params, func(p TaskHistoryParams) error {
			taskHistory = p
			taskHistory.Workspace = ""
			taskHistory.AllowWorkflows = allowsField(c.ack.Capabilities, method, "include_planet_failure")
			if p.IncludePlanetFailure && !taskHistory.AllowWorkflows {
				return Error{RequestID: id, Code: CodeUnsupportedCommand}
			}
			taskHistory.Steering = true
			taskHistory.ModelFallbackNotice = true
			taskHistory.ProfileModelCandidates = c.ack.Supports(GroupProfiles)
			taskHistory.ToolCalls = c.toolCalls.Load()
			if p.AdmissionSeq != nil {
				taskHistory.AdmissionSeq = new(*p.AdmissionSeq)
			}
			if p.BeforeSeq != nil {
				taskHistory.BeforeSeq = new(*p.BeforeSeq)
			}
			if p.AfterSeq != nil {
				taskHistory.AfterSeq = new(*p.AfterSeq)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var turns any
	if rootTurnsMethod(method) {
		var err error
		turns, err = c.rootTurnsExpectation(id, method, params)
		if err != nil {
			return err
		}
	}
	var history RootHistoryParams
	if method == RootHistory {
		if err := checkTypedRequestParams(params, func(p RootHistoryParams) error {
			if p.IncludeMedia && !allowsField(c.ack.Capabilities, method, "include_media") {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			history = p
			history.Steering = true
			history.ModelFallbackNotice = true
			history.ProfileModelCandidates = c.ack.Supports(GroupProfiles)
			history.ToolCalls = c.toolCalls.Load()
			history.Workspace = ""
			if p.BeforeSeq != nil {
				history.BeforeSeq = new(*p.BeforeSeq)
			}
			if p.AfterSeq != nil {
				history.AfterSeq = new(*p.AfterSeq)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var groupAnswer bool
	if method == methodQuestion {
		if err := checkTypedRequestParams(params, func(p QuestionParams) error {
			groupAnswer = p.Answers != nil
			return nil
		}); err != nil {
			return err
		}
	}
	var interaction InteractionParams
	if method == GetInteraction {
		if err := checkTypedRequestParams(params, func(p InteractionParams) error {
			interaction = p
			return nil
		}); err != nil {
			return err
		}
	}
	var shared sharedContextReply
	if method == UpdateSharedContext || method == GetTurnHandoff {
		shared.method = method
	}
	if method == ReadSharedContext {
		if err := checkTypedRequestParams(params, func(p ReadSharedContextParams) error {
			shared = p.sharedReply()
			return nil
		}); err != nil {
			return err
		}
	}
	if method == PrepareHandoff {
		if err := checkTypedRequestParams(params, func(p PrepareHandoffParams) error {
			shared = sharedContextReply{method: method, basic: true, driver: p.Driver, model: p.Model}
			if p.Context != nil {
				shared = p.previewReply()
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var use profileUseReply
	if method == ProfilePreflight {
		if err := checkTypedRequestParams(params, func(p ProfilePreflightParams) error {
			use = profileUseReply{method: method, ref: p.Ref, budget: p.IncludeBudget}
			return nil
		}); err != nil {
			return err
		}
	}
	if method == WorkflowStart && !allowsField(c.ack.Capabilities, method, "seed_attachment") {
		if err := checkTypedRequestParams(params, func(p WorkflowStartParams) error {
			if p.SeedAttachment != nil {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var turn *turnReply
	if method == methodStartTurn {
		if err := checkTypedRequestParams(params, func(p StartTurnParams) error {
			if err := p.ValidatePermissionTier(); err != nil {
				return Error{RequestID: id, Code: "invalid_selection"}
			}
			private := p.NeedsMediaPrivacy(readMedia, readMedia) || p.Handoff != nil && p.Handoff.Context != nil
			eligible := c.continuity.Load() && p.SessionID != nil && !p.HasAttachments() && p.ProfileRef == nil && p.Handoff == nil
			if private || p.Handoff != nil && p.ProfileRef == nil || eligible {
				turn = &turnReply{mediaPrivacy: private, allowUnavailable: eligible}
				if p.SessionID != nil {
					turn.treeID = *p.SessionID
				}
			}
			if p.ProfileRef != nil && !allowsField(c.ack.Capabilities, method, "profile_ref") ||
				p.HasAttachments() && !allowsField(c.ack.Capabilities, method, "attachments") {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			if p.ProfileRef != nil {
				use.method = method
			}
			return nil
		}); err != nil {
			return err
		}
	}
	frame, err := encodeFrame(Request{InstanceID: c.ack.InstanceID, RequestID: id, Method: method, Params: params}, sendParams)
	if err != nil {
		return err
	}
	if chunkedUpload(method) && !params.(interface{ mediaReply() mediaReply }).mediaReply().uploadAllowed(readMedia, readMedia) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if p, ok := params.(interface{ ruleProfile() bool }); ok && p.ruleProfile() && !allowsRuleProfile(c.ack.Capabilities) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if lacksOfficialAuth(c.ack, params) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if method == HandoffCapabilities || method == ToolCallCapabilities {
		c.privateRequests.Store(id, method)
	} else if method == ConfigCatalog {
		c.privateRequests.Store(id, catalogReply{continuity: c.continuity.Load()})
	} else if method == ConfigGet {
		c.privateRequests.Store(id, params.(interface{ configReply() configGetReply }).configReply())
	} else if method == MCPProbe {
		c.privateRequests.Store(id, params.(interface{ probeReply() MCPProbeParams }).probeReply())
	} else if modelRuleMethod(method) {
		c.privateRequests.Store(id, params.(interface{ ruleReply() modelRuleReply }).ruleReply())
	} else if mediaMethod(method) {
		c.privateRequests.Store(id, params.(interface{ mediaReply() mediaReply }).mediaReply())
	} else if checkpointMethod(method) {
		_ = checkTypedRequestParams(params, func(p CheckpointParams) error { c.privateRequests.Store(id, checkpointExpected(method, p)); return nil })
	} else if rootWorktreeMethod(method) {
		c.privateRequests.Store(id, params)
	} else if method == WorkspaceDiff {
		c.privateRequests.Store(id, params.(interface{ diffReply() workspaceDiffReply }).diffReply())
	} else if method == WorkspaceGitSummary {
		c.privateRequests.Store(id, workspaceGitSummaryReply{})
	} else if method == OfficialQuotaRead {
		c.privateRequests.Store(id, params)
	} else if method == OfficialModelsDiscover {
		_ = checkTypedRequestParams(params, func(p OfficialModelsDiscoverParams) error {
			c.privateRequests.Store(id, p)
			return nil
		})
	} else if executionIndexMethod(method) {
		c.privateRequests.Store(id, params.(interface{ indexReply() executionIndexReply }).indexReply())
	} else if steeringMethod(method) {
		c.privateRequests.Store(id, steering)
	} else if turns != nil {
		c.privateRequests.Store(id, turns)
	} else if history.IncludeInput || history.IncludeMedia || history.ProfileModelCandidates || history.Steering {
		c.privateRequests.Store(id, history)
	} else if method == TaskHistory {
		c.privateRequests.Store(id, taskHistory)
	} else if method == ReadTaskNotebook {
		c.privateRequests.Store(id, notebookReply(signature(Request{Method: method, Params: params})))
	} else if shared.method != "" {
		shared.continuity = c.continuity.Load()
		c.privateRequests.Store(id, shared)
	} else if groupAnswer {
		c.privateRequests.Store(id, methodQuestion)
	} else if method == GetInteraction && (readMedia || interaction.Kind == QuestionKind) {
		c.privateRequests.Store(id, interaction)
	} else if turn != nil {
		c.privateRequests.Store(id, *turn)
	} else if method == ListSessions {
		c.privateRequests.Store(id, sessions)
	} else if taskHistoryMethod(method) || sessionManageMethod(method) || method == WorkflowStart || workflowControlMethod(method) {
		c.privateRequests.Store(id, method)
	} else if workflowViewMethod(method) {
		c.privateRequests.Store(id, params.(interface{ viewReply() workflowViewReply }).viewReply())
	} else if profileMethod(method) {
		c.privateRequests.Store(id, params.(profileParams).reply())
	} else if workflowMethod(method) {
		c.privateRequests.Store(id, params.(workflowParams).reply())
	} else if use.method != "" {
		c.privateRequests.Store(id, use)
	}
	if err := c.wire.write(frame, time.Time{}); err != nil {
		c.privateRequests.Delete(id)
		_ = c.Close()
		if groupAnswer {
			return Error{RequestID: id, Code: CodeRunUnresolved}
		}
		return err
	}
	return nil
}

func (c *Client) GetCommandReceipt(id string, p GetCommandReceiptParams) error {
	return c.Send(id, GetCommandReceipt, p)
}

// LatestRoot sends a read-only query. Read returns its result or command error.
func (c *Client) LatestRoot(id string, params LatestRootParams) error {
	return c.Send(id, LatestRoot, params)
}

// RootView sends a read-only query. Read returns its result or command error.
func (c *Client) RootView(id string, params RootViewParams) error {
	return c.Send(id, RootView, params)
}

// ListRoots sends a read-only workspace query. Read returns its result or error.
func (c *Client) ListRoots(id string, params ListRootsParams) error {
	return c.Send(id, ListRoots, params)
}

// ListWorkspaces sends a read-only query for one page of workspaces.
func (c *Client) ListWorkspaces(id string, params ListWorkspacesParams) error {
	return c.Send(id, ListWorkspaces, params)
}

// ListSessions sends a read-only query for one page of sessions in a workspace.
func (c *Client) ListSessions(id string, params ListSessionsParams) error {
	return c.Send(id, ListSessions, params)
}

func (c *Client) ModelUsage(id string, params ModelUsageParams) error {
	return c.Send(id, ModelUsage, params)
}
func (c *Client) OfficialQuotaRead(id string, params OfficialQuotaReadParams) error {
	return c.Send(id, OfficialQuotaRead, params)
}

func (c *Client) ProfileUsage(id string, params ProfileUsageParams) error {
	return c.Send(id, ProfileUsage, params)
}

func (c *Client) ListWorkflowRuns(id string, params ListWorkflowRunsParams) error {
	return c.Send(id, ListWorkflowRuns, params)
}

func (c *Client) ListWorkflowSessions(id string, params ListWorkflowSessionsParams) error {
	return c.Send(id, ListWorkflowSessions, params)
}

func (c *Client) WorkspaceDiff(id string, params WorkspaceDiffParams) error {
	return c.Send(id, WorkspaceDiff, params)
}

func (c *Client) WorkspaceGitSummary(id string, params WorkspaceGitSummaryParams) error {
	return c.Send(id, WorkspaceGitSummary, params)
}

// RootHistory sends a read-only page query. Read returns its result or error.
func (c *Client) RootHistory(id string, params RootHistoryParams) error {
	return c.Send(id, RootHistory, params)
}

// TaskHistory sends a read-only query for one node at a fixed tree head.
func (c *Client) TaskHistory(id string, params TaskHistoryParams) error {
	return c.Send(id, TaskHistory, params)
}

// HistoryInputRead sends a read-only query for a committed input chunk.
func (c *Client) HistoryInputRead(id string, params HistoryInputReadParams) error {
	return c.Send(id, HistoryInputRead, params)
}

func (c *Client) Subscribe(id, treeID string, afterSeq int64) (*Cursor, error) {
	cursor, err := NewCursor(id, treeID, afterSeq)
	if err != nil {
		return nil, err
	}
	if err := c.Send(id, methodSubscribe, SubscribeParams{TreeID: treeID, AfterSeq: afterSeq}); err != nil {
		return nil, err
	}
	return cursor, nil
}

// SubscribeApplied is a one-way, cumulative acknowledgement on this connection.
func (c *Client) SubscribeApplied(id string, seq int64) error {
	if !c.ack.Supports(GroupCore) {
		return Error{Code: CodeUnsupportedCommand}
	}
	raw, err := EncodeFrame(SubscribeApplied{SubscriptionID: id, Seq: seq})
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if err := c.wire.write(raw, time.Time{}); err != nil {
		_ = c.Close()
		return err
	}
	return nil
}

// ReadItem expands batches in order for a single-item consumer. Do not mix
// with Read. The caller still acknowledges only successfully applied items.
func (c *Client) ReadItem() (Frame, error) {
	if len(c.itemBatch.Events) == 0 {
		frame, err := c.Read()
		b, ok := frame.(EventsBatch)
		if !ok {
			return frame, err
		}
		c.itemBatch = b
	}
	item := Event{SubscriptionID: c.itemBatch.SubscriptionID, Event: c.itemBatch.Events[0]}
	c.itemBatch.Events[0] = TreeEvent{}
	c.itemBatch.Events = c.itemBatch.Events[1:]
	return item, nil
}

// FrameBytes is the size of the most recent physical Read including its header.
func (c *Client) FrameBytes() int { return c.frameBytes }

func (c *Client) Read() (Frame, error) {
	// Turn receipts share a result type. Use the outstanding request to
	// enforce their original frame budget, including the header.
	var frameBytes int
	frame, err := c.wire.readReady(func(body []byte) (Frame, error) {
		frameBytes = len(body) + frameHeaderSize
		c.frameBytes = frameBytes
		return decodeFrame(body)
	})
	if err == nil {
		dedicated := c.wire.logs == logsDedicated
		switch f := frame.(type) {
		case Result:
			method, _ := c.privateRequests.LoadAndDelete(f.RequestID)
			if method == HandoffCapabilities || method == ToolCallCapabilities {
				v, ok := f.Value.(HandoffCapabilitiesResult)
				if !ok {
					return Error{RequestID: f.RequestID, Code: CodeProtocolError}, nil
				}
				if method == ToolCallCapabilities {
					f.Value = ToolCallCapabilitiesResult(v)
					c.toolCalls.Store(true)
				} else {
					c.continuity.Store(true)
				}
				return f, nil
			}
			if want, ok := method.(catalogReply); ok {
				if v, ok := f.Value.(ConfigCatalogResult); !ok || !v.matchesContinuity(want.continuity) {
					return Error{RequestID: f.RequestID, Code: CodeProtocolError}, nil
				}
				return f, nil
			}
			if method == methodQuestion {
				if _, ok := f.Value.(Empty); !ok || frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: CodeRunUnresolved}, nil
				}
				return f, nil
			}
			if want, ok := method.(turnReply); ok {
				started, ok := f.Value.(StartTurnResult)
				if !ok || frameBytes > maxReceiptBytes || started.RunID == "" || want.mediaPrivacy && !hexIDPattern.MatchString(started.RunID) ||
					want.treeID != "" && started.TreeID != want.treeID {
					return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
				}
				return f, nil
			}
			if want, ok := method.(sharedContextReply); ok {
				if !want.matches(f.Value) || want.method == UpdateSharedContext && frameBytes > maxReceiptBytes {
					if want.method == UpdateSharedContext {
						return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
					}
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			switch f.Value.(type) {
			case HandoffCapabilitiesResult, PrepareHandoffResult, ConfigCatalogResult:
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if v, ok := f.Value.(TurnHandoffResult); ok && v.Handoff != nil && (v.Handoff.Reason != "" || v.Handoff.Import != nil) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if result, ok := f.Value.(RootViewResult); ok &&
				(result.RootView.ArchivedAt != "" && !slices.Contains(c.ack.Capabilities, GroupCore) ||
					result.RootView.PinnedAt != "" && !slices.Contains(c.ack.Capabilities, GroupCore)) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if page, ok := f.Value.(ListWorkspacesResult); ok && !page.matchesProjects(c.ack.Allows(RootWorktreeBranches)) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if page, ok := f.Value.(WorkflowSessionsPage); ok && !page.matchesConnection(c.ack) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			sessions, listed := method.(ListSessionsParams)
			if page, ok := f.Value.(ListSessionsResult); ok || listed {
				if !ok || !listed || !page.matchesStatus(c.ack, sessions.Archived) || !page.Matches(sessions) {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if lacksOfficialAuth(c.ack, f.Value) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if want, ok := method.(interface{ matches(any) bool }); ok {
				if !want.matches(f.Value) || containsVideo(f.Value) && !c.ack.Supports(GroupMedia) {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if v, ok := f.Value.(ReadTaskNotebookResult); ok && !c.ack.Supports(GroupWorkflows) && v.TaskNotebook.needsWorkflows() {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if v, ok := f.Value.(ProfileGetResult); ok && !c.ack.Supports(GroupProfiles) && v.Profile.UsesModelCandidates() {
					return Error{RequestID: f.RequestID, Code: "unsupported_command"}, nil
				}
				return f, nil
			}
			if method == WorkflowStart {
				if _, ok := f.Value.(StartTurnResult); !ok || frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if name, ok := method.(string); ok && workflowControlMethod(name) {
				if _, ok := f.Value.(Empty); !ok || frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if name, ok := method.(string); ok && sessionManageMethod(name) {
				if _, ok := f.Value.(Empty); !ok {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
			}
			switch value := f.Value.(type) {
			case OfficialModelsDiscoverResult, OfficialQuotaReadResult, ConfigGetResult, ModelRuleGetResult, ModelRulePreviewResult, ModelRuleSaveResult,
				ProfileGetResult, ProfilePreflightResult, WorkflowsListResult, WorkflowGetResult, WorkflowWriteResult, WorkflowPreflightResult,
				WorkflowViewResult, WorkflowSubscribeResult, UsagePage, ModelUsagePage, WorkflowRunsPage, WorkflowSessionsPage, MediaUploadResult, MediaUploadBeginResult, MediaUploadChunkResult,
				CheckpointResult, RootWorktreeBranchesResult, RootWorktreeCreateResult, RootWorktreeDiffResult, RootWorktreeCleanResult,
				MediaUploadCommitResult, MediaStatResult, MediaReadResult, MediaExportResult, WorkspaceDiffResult, WorkspaceGitSummaryResult,
				RootTurnsResult, RootTurnItemsResult, TurnUsageResult, TaskHistoryResult, ReadSharedContextResult, ReadTaskNotebookResult, SteerTurnResult, TurnSteersResult:
				// Private replies belong to their outstanding requests.
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			case HistoryInputReadResult:
				if method == HistoryInputRead {
					return f, nil
				}
			case RootHistoryResult:
				if !dedicated && value.matchesOptions(false, false, c.ack.Supports(GroupCore), false, false, false) {
					return f, nil
				}
			case InteractionResult:
				if !dedicated && len(value.Interaction.Media) == 0 && value.Interaction.Kind != QuestionKind {
					return f, nil
				}
			case Empty:
				return f, nil
			case LogsQueryResult, LogsSubscribeResult:
				if dedicated {
					return f, nil
				}
			default:
				if !dedicated {
					return f, nil
				}
			}
		case EventsBatch:
			if !dedicated && c.validEvents(f.Events) {
				return f, nil
			}
		case Event:
			if !dedicated && c.validEvents([]TreeEvent{f.Event}) {
				return f, nil
			}
		case Snapshot:
			if !dedicated {
				return frame, nil
			}
		case WorkflowDeltaFrame:
			if !dedicated && c.ack.Supports(GroupWorkflows) {
				return f, nil
			}
		case LogEntry, LogGap:
			if dedicated {
				return frame, nil
			}
		case Error:
			method, _ := c.privateRequests.LoadAndDelete(f.RequestID)
			if f.hasModelCheck() {
				if want, ok := method.(OfficialModelsDiscoverParams); !ok || want.Product != f.Failure.Source {
					return Error{RequestID: f.RequestID, Code: CodeProtocolError}, nil
				}
			}
			if name, ok := method.(string); ok && (name == HandoffCapabilities || name == ToolCallCapabilities) && (!slices.Contains(Methods[name].Errors, f.Code) ||
				f != (Error{RequestID: f.RequestID, Code: f.Code})) {
				return Error{RequestID: f.RequestID, Code: CodeProtocolError}, nil
			}
			if f.Code == CodeResumeUnavailable {
				if want, ok := method.(turnReply); !ok || !want.allowUnavailable || f != (Error{RequestID: f.RequestID, Code: f.Code}) {
					return Error{RequestID: f.RequestID, Code: CodeRunUnresolved}, nil
				}
			}
			if method == methodQuestion {
				if frameBytes > maxReceiptBytes || !slices.Contains(Methods[methodQuestion].Errors, f.Code) {
					return Error{RequestID: f.RequestID, Code: CodeRunUnresolved}, nil
				}
				return Error{RequestID: f.RequestID, Code: f.Code}, nil
			}
			if want, ok := method.(sharedContextReply); ok && !want.basic {
				if want.method == UpdateSharedContext && frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
				}
				f = SafeSharedContextError(f)
			}
			if _, ok := method.(steeringReply); ok {
				f.Detail = ""
			}
			if _, ok := method.(ListSessionsParams); ok {
				method = ListSessions
			}
			switch method.(type) {
			case checkpointExpectation:
				f.Detail, f.Failure = "", nil
			case RootWorktreeCreateParams, RootWorktreeCleanParams, *RootWorktreeCreateParams, *RootWorktreeCleanParams:
				if frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return Error{RequestID: f.RequestID, Code: rootWorktreeError(CommandError(f.Code), false).Error()}, nil
			case RootWorktreeBranchesParams, RootWorktreeDiffParams, *RootWorktreeBranchesParams, *RootWorktreeDiffParams:
				return Error{RequestID: f.RequestID, Code: rootWorktreeError(CommandError(f.Code), false).Error()}, nil
			case RootTurnsParams, RootTurnItemsParams:
				f.Failure = nil
				method = RootTurns
			case notebookReply:
				if !slices.Contains(Methods[ReadTaskNotebook].Errors, f.Code) {
					return Error{RequestID: f.RequestID, Code: CodeProtocolError}, nil
				}
				return Error{RequestID: f.RequestID, Code: f.Code}, nil
			case TurnUsageParams:
				if !slices.Contains(Methods[TurnUsage].Errors, f.Code) {
					return Error{RequestID: f.RequestID, Code: CodeProtocolError}, nil
				}
				return Error{RequestID: f.RequestID, Code: f.Code}, nil
			case RootHistoryParams:
				method = RootHistory
			}
			if _, ok := method.(TaskHistoryParams); ok {
				method = TaskHistory
			}
			if r, ok := method.(modelRuleReply); ok {
				if r.method == ModelRuleSave && frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if f.Code == "config_conflict" {
					f = Error{RequestID: f.RequestID, Code: f.Code}
				} else {
					f = SafeProfileUseError(f)
				}
			} else if _, ok := method.(executionIndexReply); ok || method == ListSessions {
				f = SafeIndexError(f)
			} else if _, ok := method.(workspaceDiffReply); ok || method == (workspaceGitSummaryReply{}) {
				if frameBytes+maxRequestID-len(f.RequestID) > MaxPayloadBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				f = SafeWorkspaceDiffError(f)
			} else if want, ok := method.(turnReply); ok {
				if frameBytes > maxReceiptBytes || !validStartTurnError(f, want.mediaPrivacy) {
					return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
				}
			} else if want, ok := method.(mediaReply); ok {
				if want.method == MediaRead && frameBytes > MaxPayloadBytes ||
					want.method != MediaRead && want.method != MediaStat && frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				f = SafeProfileUseError(f)
			} else if _, ok := method.(InteractionParams); ok {
				f = SafeProfileUseError(f)
			} else if name, ok := method.(string); ok && (name == WorkflowStart || workflowControlMethod(name)) {
				if frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if method == WorkflowStart {
					f = SafeWorkflowStartError(f)
				} else {
					f = SafeWorkflowControlError(f)
				}
			} else if _, ok := method.(workflowReply); ok {
				f = SafeWorkflowError(f)
			} else if _, ok := method.(workflowViewReply); ok {
				f = SafeWorkflowViewError(f)
			} else if f.Diagnostic != nil {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if _, ok := method.(profileReply); ok {
				f = SafeProfileError(f)
			}
			if want, ok := method.(profileUseReply); ok {
				if want.method == methodStartTurn && (frameBytes > maxReceiptBytes || !validStartTurnError(f, false)) {
					return Error{RequestID: f.RequestID, Code: CodeRunUnresolved}, nil
				}
				f = SafeProfileUseError(f)
			}
			switch method {
			case RenameRoot, DeleteRoot, SetRootArchived, SetRootPinned, ResolveRootRun:
				f = SafeSessionManageError(f)
			case TaskHistory, HistoryInputRead, RootHistory, RootTurns:
				f.Detail = ""
				switch f.Code {
				case "unsupported_command", "instance_changed", "protocol_error", "invalid_result", "receipt_too_large":
				default:
					f.Code = string(historyCode(CommandError(f.Code)))
				}
			}
			if f.RequestID != "" && f.SupportedMajor == nil && f.Code != "version_mismatch" && (!dedicated || f.Detail == "") {
				return f, nil
			}
		}
		err = Error{Code: "protocol_error"}
	}
	_ = c.Close()
	return nil, err
}

func (c *Client) validEvents(events []TreeEvent) bool {
	allowed := c.ack.Supports(GroupProfiles) && c.ack.Supports(GroupCore)
	for _, e := range events {
		if !allowed && e.Candidate != nil || allowed && e.Type == CandidateSwitched && e.Candidate == nil ||
			!c.toolCalls.Load() && e.hasToolCall() {
			return false
		}
	}
	return c.ack.Supports(GroupCore)
}

func (c *Client) Close() error { return c.wire.Close() }
