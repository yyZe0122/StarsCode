package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/mcp"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/tools"
)

const MCPInitializationTimeout = mcp.DefaultInitializationTimeout

func MCPTimeout(server providerconfig.MCPServer) time.Duration {
	if server.InitializationTimeoutMS > 0 {
		return time.Duration(server.InitializationTimeoutMS) * time.Millisecond
	}
	return MCPInitializationTimeout
}

var ErrInvalidMCPResponse = errors.New("invalid MCP response")

// Check the original JSON and decoded strings (including keys) before a
// reply can be truncated or published. Keep the original number spelling.
func mcpReflectsCredential(raw json.RawMessage, contains func(string) bool) bool {
	if contains(string(raw)) {
		return true
	}
	if !bytes.ContainsRune(raw, '\\') {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if err != nil {
			return err != io.EOF
		}
		if text, ok := token.(string); ok && contains(text) {
			return true
		}
	}
}

func checkMCPDirectory(directory []mcp.ToolDesc, contains func(string) bool) error {
	for _, tool := range directory {
		if contains(tool.Name) || contains(tool.Description) || mcpReflectsCredential(tool.InputSchema, contains) {
			return ErrInvalidMCPResponse
		}
	}
	return nil
}

type mcpConnection struct {
	session mcp.Session
	cancel  context.CancelFunc
}

func (c *mcpConnection) close(ctx context.Context) error {
	c.cancel()
	if session, ok := c.session.(interface{ CloseContext(context.Context) error }); ok {
		return session.CloseContext(ctx)
	}
	return c.session.Close()
}

func (c *mcpConnection) closeForRun(ctx context.Context) error {
	if run := lifetimeOf(ctx); run != nil {
		if cleanup := run.cancellationContext(); cleanup != nil {
			return c.close(cleanup)
		}
	}
	return c.close(context.WithoutCancel(ctx))
}

func closeMCPConnections(ctx context.Context, clients map[string]*mcpConnection) error {
	results := make(chan error, len(clients))
	for _, client := range clients {
		go func() { results <- client.close(ctx) }()
	}
	var err error
	for range clients {
		select {
		case closeErr := <-results:
			err = errors.Join(err, closeErr)
		case <-ctx.Done():
			return errors.Join(err, fmt.Errorf("engine MCP teardown: %w", ctx.Err()))
		}
	}
	return err
}

func connectMCP(ctx context.Context, name string, server providerconfig.MCPServer, workspace string, observe func(string, bool)) (mcp.Session, error) {
	if !server.IsEnabled() {
		return nil, providerconfig.ErrInstanceDisabled
	}
	if server.CredentialError != nil {
		return nil, server.CredentialError
	}
	kind, err := server.ResolvedType()
	if err != nil {
		return nil, err
	}
	if kind == providerconfig.MCPTypeStdio {
		return mcp.Start(ctx, mcp.ServerConfig{
			Name: name, Command: server.Command, Args: server.Args, Env: server.Env, Dir: workspace,
			ObserveReclaim: observe, InitializationTimeout: MCPTimeout(server),
		})
	}
	return mcp.Dial(ctx, mcp.RemoteConfig{Name: name, URL: server.URL, Headers: server.Headers, Mode: kind, InitializationTimeout: MCPTimeout(server)})
}

// ProbeMCP shares the transport and initialization budget with normal calls,
// but owns a short-lived connection outside every Engine's session cache.
func ProbeMCP(ctx context.Context, name string, server providerconfig.MCPServer, workspace string, observe func(string, bool)) ([]mcp.ToolDesc, error) {
	ctx, cancel := context.WithTimeout(ctx, MCPTimeout(server))
	defer cancel()
	session, err := connectMCP(ctx, name, server, workspace, observe)
	if err != nil {
		return nil, errors.Join(ctx.Err(), err)
	}
	tools, err := session.ListTools(ctx)
	closeErr := session.Close()
	if err != nil || closeErr != nil || ctx.Err() != nil {
		return nil, errors.Join(ctx.Err(), err, closeErr)
	}
	if err := checkMCPDirectory(tools, server.CredentialMatcher()); err != nil {
		return nil, err
	}
	return tools, nil
}

func (e *Engine) mcpClient(ctx context.Context, id, name string, server providerconfig.MCPServer, workspace string) (*mcpConnection, error) {
	key := id + "/" + name
	e.mu.Lock()
	if e.closeDone != nil {
		e.mu.Unlock()
		return nil, errEngineClosed
	}
	client, ok := e.mcpClients[key]
	e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if ok {
		return client, nil
	}
	life, cancel := context.WithCancel(e.life)
	stop := context.AfterFunc(ctx, cancel)
	if ctx.Err() != nil {
		cancel()
	}
	timer := time.AfterFunc(MCPTimeout(server), cancel)
	var connectCtx context.Context
	if run := lifetimeOf(ctx); run != nil {
		connectCtx = proctree.WithTeardownContextSource(life, run.cleanupContext)
	} else {
		connectCtx = proctree.WithTeardownDeadlineSource(life, func() time.Time {
			return proctree.TeardownDeadline(ctx)
		})
	}
	connected, err := connectMCP(connectCtx, name, server, workspace, e.observeReclaim)
	timer.Stop()
	stop()
	if err != nil {
		cancel()
		return nil, err
	}
	// The session lease serializes calls for this key; other sessions may connect independently.
	client = &mcpConnection{session: connected, cancel: cancel}
	e.mu.Lock()
	switch {
	case e.closeDone != nil:
		err = errEngineClosed
	case ctx.Err() != nil:
		err = ctx.Err()
	case life.Err() != nil:
		err = life.Err()
	default:
		e.mcpClients[key] = client
	}
	e.mu.Unlock()
	if err != nil {
		return nil, errors.Join(err, client.closeForRun(ctx))
	}
	return client, nil
}

func (e *Engine) dropMCP(ctx context.Context, id, name string, client *mcpConnection) error {
	e.mu.Lock()
	key := id + "/" + name
	if e.mcpClients[key] == client {
		delete(e.mcpClients, key)
	}
	e.mu.Unlock()
	// Close may already have detached the cache. The connection still needs
	// this run's deadline, which can be earlier than the engine's.
	return client.closeForRun(ctx)
}

func (e *Engine) registerMCP(lang promptlang.Language, r *tools.Registry) {
	if !e.mcp.IsEnabled() {
		return
	}
	for name, server := range e.mcp.Servers {
		if !server.IsEnabled() {
			continue
		}
		serverCredential := server.CredentialMatcher()
		contains := func(text string) bool {
			return serverCredential(text) || e.snapshot != nil && e.snapshot.ContainsCredential(text)
		}
		description := fmt.Sprintf(lang.Text("MCP 服务 %s。省略 tool 可列出其工具和参数结构，否则用 arguments 调用指定的 tool。仅在 agent 模式可用。",
			"MCP server %s. Omit tool to list its tools and schemas; otherwise call tool with arguments. Available only in agent mode."), name)
		r.Register(tools.Tool{Name: "mcp_" + name, Effects: driver.MCP, Description: description, Schema: tools.Schema(`{"tool":{"type":"string"},"arguments":{"type":"object"}}`), Handler: func(ctx context.Context, env tools.Env, raw json.RawMessage) (any, error) {
			var a struct {
				Tool      string          `json:"tool"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := tools.Decode(raw, &a); err != nil {
				return nil, err
			}
			if a.Tool != "" && !server.AllowsTool(a.Tool) {
				return nil, errors.New(lang.Text("该 MCP 工具已被配置禁用。", "This MCP tool is disabled by configuration."))
			}
			client, err := e.mcpClient(ctx, env.SessionID, name, server, env.Workspace)
			if err != nil {
				return nil, err
			}

			if a.Tool == "" {
				result, err := client.session.ListTools(ctx)
				if err != nil {
					return nil, errors.Join(err, e.dropMCP(ctx, env.SessionID, name, client))
				}
				result = slices.DeleteFunc(result, func(t mcp.ToolDesc) bool { return !server.AllowsTool(t.Name) })
				if err := checkMCPDirectory(result, contains); err != nil {
					return nil, err
				}
				return result, nil
			}
			if len(a.Arguments) == 0 {
				a.Arguments = json.RawMessage(`{}`)
			}
			if env.BeforeEffect != nil {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if err := env.BeforeEffect(); err != nil {
					return nil, err
				}
			}
			result, err := client.session.CallTool(ctx, a.Tool, a.Arguments)
			if err != nil {
				return nil, errors.Join(err, e.dropMCP(ctx, env.SessionID, name, client))
			}
			// Never send a server's error body through JSONResult. A case
			// alias must not override a true isError in the same object.
			var fields map[string]json.RawMessage
			if json.Unmarshal(result, &fields) != nil || fields == nil {
				return nil, ErrInvalidMCPResponse
			}
			for key, value := range fields {
				if strings.EqualFold(key, "isError") && (key != "isError" || string(value) != "false") {
					return nil, errors.New("MCP tool failed")
				}
			}
			if mcpReflectsCredential(result, contains) {
				return nil, ErrInvalidMCPResponse
			}
			return result, nil
		}})
	}
}
