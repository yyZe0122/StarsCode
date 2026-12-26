package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/tui"
)

var tuiOffer = localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore, localipc.GroupInspection, localipc.GroupProfiles, localipc.GroupWorkflows}}

func fixtureTUICommand(ctx context.Context, args []string, errOut io.Writer, connector coreConnector, render coreTUIRun) error {
	_, flags := splitCommand(args)
	return runTUI(ctx, flags, os.Stdout, errOut, func(file *os.File) bool { return file == os.Stdin || file == os.Stdout }, connector, render)
}

func fixtureTUIInput(t *testing.T) (*io.PipeReader, *io.PipeWriter) {
	t.Helper()
	reader, keyboard := io.Pipe()
	t.Cleanup(func() {
		_ = keyboard.Close()
		_ = reader.Close()
	})
	return reader, keyboard
}

func fixtureTUIPipe(t *testing.T, ctx context.Context) (net.Conn, net.Conn) {
	t.Helper()
	conn, peer := net.Pipe()
	t.Cleanup(func() {
		_ = conn.Close()
		_ = peer.Close()
	})
	deadline, _ := ctx.Deadline()
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	return conn, peer
}

func fixtureTUIConnector(t *testing.T, conn net.Conn) coreConnector {
	t.Helper()
	connector := rejectPersistentCoreCalls(t)
	connector.resolve = resolveCoreEndpoint
	connector.dialOrLaunch = func(context.Context, endpoint.Endpoint, func(context.Context) error) (net.Conn, error) {
		return conn, nil
	}
	return connector
}

func tuiPeerAck(t *testing.T, peer net.Conn, ack localipc.HelloAck) {
	t.Helper()
	frame, err := localipc.ReadFrame(peer)
	if err != nil || !reflect.DeepEqual(frame, tuiOffer) {
		t.Fatalf("TUI hello = %+v, %v, want %+v", frame, err, tuiOffer)
	}
	if err := localipc.WriteFrame(peer, ack); err != nil {
		t.Fatal(err)
	}
	if ack.Allows(localipc.HandoffCapabilities) {
		tuiPeerResult(t, peer, localipc.HandoffCapabilities, localipc.HandoffCapabilitiesParams{Version: 1}, localipc.HandoffCapabilitiesResult{Version: 1})
		tuiPeerResult(t, peer, localipc.ToolCallCapabilities, localipc.ToolCallCapabilitiesParams{Version: 1}, localipc.ToolCallCapabilitiesResult{Version: 1})
	}
}

func tuiPeerResult(t *testing.T, peer net.Conn, method string, params, result any) {
	t.Helper()
	frame, err := localipc.ReadFrame(peer)
	request, ok := frame.(localipc.Request)
	if err != nil || !ok || request.Method != method || !reflect.DeepEqual(request.Params, params) {
		t.Fatalf("received %+v, %v, want %s %+v", frame, err, method, params)
	}
	if err := localipc.WriteFrame(peer, localipc.Result{RequestID: request.RequestID, Value: result}); err != nil {
		t.Fatal(err)
	}
}

func tuiPeerClosed(t *testing.T, peer net.Conn) {
	t.Helper()
	if frame, err := localipc.ReadFrame(peer); frame != nil || !errors.Is(err, io.EOF) {
		t.Fatalf("received %+v, %v, want a closed connection without more frames", frame, err)
	}
}

func TestTUIFlagsAndRedirectedHelp(t *testing.T) {
	for _, prefix := range [][]string{nil, {"tui"}} {
		for _, tc := range []struct {
			flags []string
			want  string
		}{
			{[]string{"--session", strings.ToUpper(fixtureTree)}, "32 lowercase hexadecimal"},
			{[]string{"--session= " + fixtureTree}, "32 lowercase hexadecimal"},
			{[]string{"--session="}, "non-empty session ID"},
			{[]string{"--session", "--continue"}, "not a flag"},
			{[]string{"--session=" + fixtureTree, "--ephemeral"}, "--ephemeral cannot be used"},
			{[]string{"--continue", "--ephemeral"}, "--ephemeral cannot be used"},
			{[]string{"--session=" + fixtureTree, "--continue"}, "use only one"},
			{[]string{"--model=provider/"}, "provider/model format"},
			{[]string{"--model=/model"}, "provider/model format"},
			{[]string{"--model", "--continue"}, "provider/model format"},
			{[]string{"--model", "-provider/model"}, "provider/model format"},
			{[]string{"--mode=PLAN"}, "mode must be plan or agent"},
			{[]string{"--mode="}, "mode must be plan or agent"},
			{[]string{"--config-dir=."}, "flag provided but not defined: -config-dir"},
			{[]string{"--", "extra"}, "usage: starscode tui"},
		} {
			args := slices.Concat(prefix, tc.flags)
			t.Run(strings.Join(args, " "), func(t *testing.T) {
				home := filepath.Join(t.TempDir(), "missing")
				t.Setenv("STARSCODE_HOME", home)
				if err := run(t.Context(), args, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("run(%v) = %v, want %q before the TTY check", args, err, tc.want)
				}
				if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("invalid command touched the configuration directory: %v", err)
				}
			})
		}
		t.Run(strings.Join(prefix, " ")+" help", func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			args := slices.Concat(prefix, []string{"--json", "--help"})
			if err := run(t.Context(), args, &stdout, &stderr); err != nil || stdout.String() != usage || stderr.Len() != 0 {
				t.Fatalf("redirected help = %v, stdout = %q, stderr = %q", err, &stdout, &stderr)
			}
		})
	}
}

// Supplying the strict turn connector must still enforce its launch policy.
// The production persistent TUI selects tuiCoreConnector instead.
func TestTUIRequiresExistingConfigBeforeStartup(t *testing.T) {
	for _, args := range [][]string{nil, {"tui"}, {"--ephemeral"}, {"tui", "--ephemeral"}} {
		for _, exists := range []bool{false, true} {
			home := t.TempDir()
			if !exists {
				home = filepath.Join(home, "missing")
			}
			t.Setenv("STARSCODE_HOME", home)
			connector := defaultCoreConnector()
			if slices.Contains(args, "--ephemeral") {
				connector = rejectPersistentCoreCalls(t)
			} else {
				connector.launch = func(ctx context.Context, dir string) error {
					_, err := launchCore(ctx, dir, func() (string, error) {
						t.Error("looked up the Core executable without configuration")
						return "", errors.New("unexpected Core launch")
					})
					return err
				}
			}
			err := fixtureTUICommand(fixtureTurnContext(t), args, io.Discard, connector, nil)
			if err == nil || !strings.Contains(err.Error(), coreConfigHint) ||
				(!strings.Contains(err.Error(), home) && !strings.Contains(err.Error(), fmt.Sprintf("%q", home))) {
				t.Fatalf("missing config with args %v, dir %q: %v", args, home, err)
			}
			entries, err := os.ReadDir(home)
			if exists && (err != nil || len(entries) != 0) || !exists && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("startup touched the configuration directory: %v, %v", entries, err)
			}
		}
	}
}

func tuiPeerConfig(t *testing.T, peer net.Conn, state string) {
	t.Helper()
	view := localipc.ConfigView{SavedRevision: strings.Repeat("c", 64)}
	view.State = state
	if state != "missing" {
		view.ActiveFile = new(providerconfig.Filename)
	}
	tuiPeerResult(t, peer, localipc.ConfigGet, localipc.ConfigGetParams{}, localipc.ConfigGetResult{Config: view})
}

func TestTUIPersistentFirstSetup(t *testing.T) {
	for _, tc := range []struct {
		name, state string
		args        []string
		newHome     bool
		setup       bool
	}{
		{name: "new home", newHome: true, state: "missing", setup: true},
		{name: "empty home", args: []string{"tui"}, state: "missing", setup: true},
		{name: "initialized elsewhere", state: "editable"},
		{name: "invalid", state: "invalid"},
		{name: "unreadable", state: "config_io_error"},
		{name: "no profiles"},
		{name: "explicit tree", args: []string{"--session", fixtureTree}},
		{name: "latest tree", args: []string{"--continue"}},
		{name: "existing config"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := fixtureTurnContext(t)
			home := t.TempDir()
			if tc.newHome {
				home = filepath.Join(home, "new home")
			}
			t.Setenv("STARSCODE_HOME", home)
			if tc.name == "existing config" {
				coreTestCheck(t, os.WriteFile(filepath.Join(home, providerconfig.LocalFilename), []byte("{}"), 0o600))
			}
			conn, peer := fixtureTUIPipe(t, ctx)
			connector := tuiCoreConnector()
			connector.dialOrLaunch = func(context.Context, endpoint.Endpoint, func(context.Context) error) (net.Conn, error) {
				return conn, nil
			}
			var diagnostics bytes.Buffer
			render := func(_ context.Context, cfg tui.CoreConfig) (tui.CoreExit, error) {
				if !cfg.Persistent || cfg.FirstSetup != tc.setup || tc.state == "config_io_error" {
					t.Errorf("unexpected setup decision: %t", cfg.FirstSetup)
				}
				return tui.CoreExit{}, nil
			}
			done := make(chan error, 1)
			go func() { done <- fixtureTUICommand(ctx, tc.args, &diagnostics, connector, render) }()
			caps := tuiOffer.Capabilities
			if tc.name == "no profiles" {
				caps = []string{localipc.GroupCore}
			}
			tuiPeerAck(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: fixtureInstance})
			switch tc.state {
			case "":
			case "config_io_error":
				frame, err := localipc.ReadFrame(peer)
				req, ok := frame.(localipc.Request)
				if !ok || err != nil || req.Method != localipc.ConfigGet {
					t.Fatal("missing first setup check")
				}
				coreTestCheck(t, localipc.WriteFrame(peer, localipc.Error{RequestID: req.RequestID, Code: tc.state, Detail: "private"}))
			default:
				tuiPeerConfig(t, peer, tc.state)
			}
			err := waitForTurnExit(t, done)
			tuiPeerClosed(t, peer)
			if tc.state == "config_io_error" {
				if err == nil || strings.Contains(err.Error(), "private") {
					t.Fatal("failed read allowed setup or exposed a diagnostic")
				}
				assertCoreDir(t, home)
				return
			}
			coreTestCheck(t, err)
			if tc.name == "no profiles" && !strings.Contains(diagnostics.String(), "profiles") {
				t.Fatal("missing setup permission was not explained")
			}
			if tc.name == "existing config" {
				assertCoreDir(t, home, providerconfig.LocalFilename, "starscode.log")
			} else {
				assertCoreDir(t, home, "starscode.log")
			}
		})
	}
}

func TestTUIPreflightRejectsUnsafeOrUnreadableActiveFile(t *testing.T) {
	for _, tc := range []string{"directory", "unreadable"} {
		t.Run(tc, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("STARSCODE_HOME", home)
			coreTestCheck(t, os.WriteFile(filepath.Join(home, providerconfig.Filename), []byte("{}"), 0o600))
			local := filepath.Join(home, providerconfig.LocalFilename)
			want := providerconfig.ErrUnsafe
			if tc == "directory" {
				coreTestCheck(t, os.Mkdir(local, 0o700))
			} else {
				coreTestCheck(t, os.WriteFile(local, []byte("{}"), 0o600))
				denyReadCoreConfig(t, local)
				want = os.ErrPermission
			}
			connector := rejectPersistentCoreCalls(t)
			connector.resolve = tuiCoreConnector().resolve
			if err := fixtureTUICommand(t.Context(), nil, io.Discard, connector, nil); !errors.Is(err, want) {
				t.Fatalf("unsafe active file: %v, want %v", err, want)
			}
		})
	}
}

func TestTUIHandshakeRequiresCore(t *testing.T) {
	cases := []struct {
		name, missing, code string
		major               uint32
	}{
		{name: "all", major: 2},
		{name: "previous major", major: 1, code: "version_mismatch"},
		{name: "no core", major: 2, missing: localipc.GroupCore, code: "unsupported_command"},
		{name: "no profiles", major: 2, missing: localipc.GroupProfiles},
		{name: "no inspection", major: 2, missing: localipc.GroupInspection},
		{name: "no workflows", major: 2, missing: localipc.GroupWorkflows},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := fixtureTurnContext(t)
			home := t.TempDir()
			t.Setenv("STARSCODE_HOME", home)
			workspace := t.TempDir()
			t.Chdir(workspace)
			conn, peer := fixtureTUIPipe(t, ctx)
			caps := slices.DeleteFunc(slices.Clone(tuiOffer.Capabilities), func(cap string) bool { return cap == tc.missing })
			render := func(ctx context.Context, cfg tui.CoreConfig) (tui.CoreExit, error) {
				if tc.code != "" {
					return tui.CoreExit{}, errors.New("renderer started after failed negotiation")
				}
				if got := cfg.Client.Negotiated().Capabilities; !slices.Equal(got, caps) || !cfg.Client.HandoffNegotiated() {
					t.Errorf("negotiated capabilities = %v, want %v", got, caps)
				}
				if tc.missing == localipc.GroupProfiles {
					_, err := cfg.Client.ProfilePreflight(ctx, localipc.ProfilePreflightParams{Workspace: cfg.Workspace})
					assertTurnCode(t, err, "unsupported_command")
				}
				_, _, err := cfg.Client.StartTurn(ctx, localipc.StartTurnParams{Workspace: cfg.Workspace, Input: "plain draft"})
				return tui.CoreExit{}, err
			}
			done := make(chan error, 1)
			go func() {
				done <- fixtureTUICommand(ctx, []string{"tui"}, io.Discard, fixtureTUIConnector(t, conn), render)
			}()
			tuiPeerAck(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: tc.major, Minor: localipc.ProtocolMinor, Capabilities: caps, InstanceID: fixtureInstance})
			if tc.code != "" {
				tuiPeerClosed(t, peer)
				assertTurnCode(t, waitForTurnExit(t, done), tc.code)
				if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
					t.Fatalf("rejected handshake wrote files: %v, %v", entries, err)
				}
				return
			}
			if tc.missing != localipc.GroupProfiles {
				tuiPeerConfig(t, peer, "editable")
			}
			tuiPeerResult(t, peer, "start_turn", localipc.StartTurnParams{Workspace: workspace, Input: "plain draft"},
				localipc.StartTurnResult{TreeID: fixtureTree, RunID: fixtureRun})
			if err := waitForTurnExit(t, done); err != nil {
				t.Fatal(err)
			}
			tuiPeerClosed(t, peer)
		})
	}
}

func TestTUIEphemeralHandshakeDoesNotOfferInspection(t *testing.T) {
	ctx := fixtureTurnContext(t)
	conn, peer := fixtureTUIPipe(t, ctx)
	done := make(chan error, 1)
	go func() {
		client, err := openTurnIPC(ctx, &coreConnection{conn: conn}, "tui")
		if err == nil {
			err = client.Close()
		}
		done <- err
	}()
	frame, err := localipc.ReadFrame(peer)
	want := localipc.Hello{Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: []string{localipc.GroupCore, localipc.GroupProfiles, localipc.GroupWorkflows}}
	if err != nil || !reflect.DeepEqual(frame, want) {
		t.Fatalf("ephemeral hello: %v, %v", frame, err)
	}
	coreTestCheck(t, localipc.WriteFrame(peer, localipc.HelloAck{Mode: localipc.ModeEphemeral, Major: want.Major, Minor: want.Minor, Capabilities: want.Capabilities, InstanceID: fixtureInstance}))
	tuiPeerResult(t, peer, localipc.HandoffCapabilities, localipc.HandoffCapabilitiesParams{Version: 1}, localipc.HandoffCapabilitiesResult{Version: 1})
	tuiPeerResult(t, peer, localipc.ToolCallCapabilities, localipc.ToolCallCapabilitiesParams{Version: 1}, localipc.ToolCallCapabilitiesResult{Version: 1})
	coreTestCheck(t, waitForTurnExit(t, done))
	tuiPeerClosed(t, peer)
}

func TestTUIInspectionDoesNotReplaceMainSubscription(t *testing.T) {
	ctx := fixtureTurnContext(t)
	t.Setenv("STARSCODE_HOME", t.TempDir())
	conn, peer := fixtureTUIPipe(t, ctx)
	short, inspection := fixtureTUIPipe(t, ctx)
	connector := fixtureTUIConnector(t, conn)
	connector.dial = func(context.Context, endpoint.Endpoint) (net.Conn, error) { return short, nil }
	render := func(ctx context.Context, cfg tui.CoreConfig) (tui.CoreExit, error) {
		sub, err := cfg.Client.Subscribe(ctx, localipc.SubscribeParams{TreeID: fixtureTree})
		if err != nil {
			return tui.CoreExit{}, err
		}
		check, err := cfg.Client.OpenInspection(ctx, cfg.Redial)
		if err != nil {
			return tui.CoreExit{}, err
		}
		if err := check.Close(); err != nil {
			return tui.CoreExit{}, err
		}
		ok, err := sub.Next(ctx, nil, func(localipc.Frame) error { return nil })
		if !ok || sub.LastApplied() != 1 {
			t.Error("main subscription did not receive the next event")
		}
		return tui.CoreExit{}, err
	}
	done := make(chan error, 1)
	go func() {
		done <- fixtureTUICommand(ctx, []string{"--session", fixtureTree}, io.Discard, connector, render)
	}()
	ack := localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: tuiOffer.Capabilities, InstanceID: fixtureInstance}
	tuiPeerAck(t, peer, ack)
	frame, err := localipc.ReadFrame(peer)
	req, ok := frame.(localipc.Request)
	if !ok || err != nil || req.Method != "subscribe" {
		t.Fatal("missing main subscription")
	}
	coreTestCheck(t, localipc.WriteFrame(peer, localipc.Result{RequestID: req.RequestID, Value: localipc.SubscribeResult{Mode: "replay"}}))
	tuiPeerAck(t, inspection, ack)
	tuiPeerClosed(t, inspection)
	coreTestCheck(t, localipc.WriteFrame(peer, localipc.Event{SubscriptionID: req.RequestID, Event: localipc.TreeEvent{
		TreeID: fixtureTree, Seq: 1, At: "2026-12-09T00:00:00Z", Type: "fixture.event", Payload: []byte("null"),
	}}))
	coreTestCheck(t, waitForTurnExit(t, done))
	tuiPeerClosed(t, peer)
}

type tuiDiagnostics func([]byte) (int, error)

func (w tuiDiagnostics) Write(data []byte) (int, error) { return w(data) }

func TestTUIEntryAndTakeoverAfterTerminalRestoration(t *testing.T) {
	writeErr := errors.New("stderr write failed")
	runErr := errors.New("renderer failed after settling the view")
	closeErr := errors.New("transport close failed")
	for _, tc := range []struct {
		name, state, keys string
		args              []string
		target            tui.CoreTarget
		model             string
		mode              driver.Mode
		reconnect         bool
		stderrErr         error
		renderErr         error
		closeErr          error
	}{
		{name: "blank", keys: "\x03"},
		{name: "sensitive input", keys: "private-keypress\x1b[200~private-paste\x1b[201~\x03"},
		{name: "session", state: "running", keys: "\x03",
			args:   []string{"--session=" + fixtureTree, "--model=provider/vendor/model", "--mode=plan"},
			target: tui.CoreTarget{TreeID: fixtureTree}, model: "provider/vendor/model", mode: driver.Plan},
		{name: "continue and dial-only recovery", state: "running", keys: "/quit\r",
			args: []string{"tui", "--continue", "--mode=agent"}, target: tui.CoreTarget{Continue: true}, mode: driver.Agent, reconnect: true},
		{name: "stderr failure", state: "running", keys: "\x03", stderrErr: writeErr,
			args: []string{"tui", "--session=" + fixtureTree}, target: tui.CoreTarget{TreeID: fixtureTree}},
		{name: "keep first error", state: "running", keys: "\x03", stderrErr: writeErr, renderErr: runErr,
			args: []string{"tui", "--session=" + fixtureTree}, target: tui.CoreTarget{TreeID: fixtureTree}},
		{name: "transport close before stderr failure", state: "running", keys: "\x03", stderrErr: writeErr, closeErr: closeErr,
			args: []string{"tui", "--session=" + fixtureTree}, target: tui.CoreTarget{TreeID: fixtureTree}},
		{name: "terminal", state: "completed", keys: "\x03",
			args: []string{"tui", "--session=" + fixtureTree, "--model=provider/model", "--model="}, target: tui.CoreTarget{TreeID: fixtureTree}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := fixtureTurnContext(t)
			home, workspace := t.TempDir(), t.TempDir()
			t.Setenv("STARSCODE_HOME", home)
			t.Setenv("TERM", "xterm-256color")
			t.Chdir(workspace)
			if tc.name == "sensitive input" {
				t.Setenv("TEA_TRACE", filepath.Join(workspace, "trace.log"))
				t.Setenv("TEA_DEBUG", "true")
			}
			for name, contents := range map[string]string{"agent.json": "{", "sessions": "old Store path is a file"} {
				if err := os.WriteFile(filepath.Join(home, name), []byte(contents), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			conn, peer := fixtureTUIPipe(t, ctx)
			var closes atomic.Int32
			if tc.closeErr != nil {
				conn = failCoreTransportClose{conn, tc.closeErr, &closes}
			}
			connector := fixtureTUIConnector(t, conn)
			var redials int
			var nextPeer net.Conn
			if tc.reconnect {
				var nextConn net.Conn
				nextConn, nextPeer = fixtureTUIPipe(t, ctx)
				connector.dial = func(_ context.Context, ep endpoint.Endpoint) (net.Conn, error) {
					redials++
					if redials != 1 || ep.ConfigDir() == "" {
						return nil, errors.New("unexpected redial")
					}
					return nextConn, nil
				}
			}
			reader, keyboard := fixtureTUIInput(t)
			var terminal, stderr bytes.Buffer
			render := func(ctx context.Context, cfg tui.CoreConfig) (tui.CoreExit, error) {
				if cfg.ConfigDir != home || cfg.Workspace != workspace || cfg.Target != tc.target ||
					cfg.InitialModel != tc.model || cfg.InitialMode != tc.mode || !cfg.Persistent || cfg.FirstSetup ||
					cfg.Input != os.Stdin || cfg.Output != os.Stdout {
					t.Errorf("unexpected assembled TUI config: %+v", cfg)
				}
				if os.Getenv("TEA_TRACE") != "" || os.Getenv("TEA_DEBUG") != "" {
					t.Error("Bubble Tea diagnostics enabled during persistent input")
				}
				cfg.Input, cfg.Output = reader, &terminal
				exit, err := tui.RunCore(ctx, cfg)
				if err == nil {
					err = tc.renderErr
				}
				return exit, err
			}
			var writes int
			diagnostics := tuiDiagnostics(func(data []byte) (int, error) {
				writes++
				if !strings.Contains(terminal.String(), ansi.ResetModeAltScreenSaveCursor) {
					t.Error("takeover written before the alternate screen was restored")
				}
				if tc.stderrErr != nil {
					return 0, tc.stderrErr
				}
				return stderr.Write(data)
			})
			done := make(chan error, 1)
			go func() { done <- fixtureTUICommand(ctx, tc.args, diagnostics, connector, render) }()
			ack := localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: tuiOffer.Capabilities, InstanceID: fixtureInstance}
			tuiPeerAck(t, peer, ack)
			if tc.target.Continue {
				tuiPeerResult(t, peer, localipc.LatestRoot, localipc.LatestRootParams{Workspace: workspace}, localipc.LatestRootResult{RootID: fixtureTree})
			}
			if tc.state != "" {
				turn := localipc.ConversationTurn{RunID: fixtureRun, StartSeq: 1, StartedAt: "2026-12-09T00:00:00Z", State: tc.state, Source: "user",
					Input: &localipc.HistoryInput{Kind: "user", State: "unrecorded"}}
				head := int64(1)
				if tc.state == "completed" {
					head = 2
					turn.EndSeq, turn.EndedAt = head, "2026-12-09T00:00:01Z"
				}
				root := localipc.RootViewSnapshot{
					TreeID: fixtureTree, RunID: fixtureRun, State: tc.state, StartSeq: 1, HeadSeq: head,
					RootReply: localipc.RootReply{Text: "first screen"},
					TreeState: []localipc.TreeNode{{TaskID: fixtureTree, State: tc.state}},
					Selection: localipc.HandoffSelection{Driver: "native", Provider: "test", Model: "test/model", Role: "general",
						RequestedMode: "agent", Mode: "agent", PermissionTier: "work", PermissionRules: driver.PermissionRuleSummary{SHA256: strings.Repeat("a", 64)}, BackendRef: fixtureTree},
				}
				tuiPeerResult(t, peer, localipc.RootView, localipc.RootViewParams{Workspace: workspace, TreeID: fixtureTree}, localipc.RootViewResult{RootView: root})
				tuiPeerResult(t, peer, "subscribe", localipc.SubscribeParams{TreeID: fixtureTree, AfterSeq: head}, localipc.SubscribeResult{Mode: "replay", HeadSeq: head})
				tuiPeerResult(t, peer, localipc.RootTurns, localipc.RootTurnsParams{Workspace: workspace, TreeID: fixtureTree, HeadSeq: head, IncludeInput: true}, localipc.RootTurnsResult{RootTurns: localipc.RootTurnsPage{TreeID: fixtureTree, HeadSeq: head, Turns: []localipc.ConversationTurn{turn}}})
			}
			if tc.reconnect {
				_ = peer.Close()
				peer = nextPeer
				tuiPeerAck(t, peer, ack)
				tuiPeerResult(t, peer, "subscribe", localipc.SubscribeParams{TreeID: fixtureTree, AfterSeq: 1}, localipc.SubscribeResult{Mode: "replay", HeadSeq: 1})
			}
			go func() { _, _ = io.WriteString(keyboard, tc.keys) }()
			wantErr := tc.renderErr
			if wantErr == nil {
				wantErr = tc.closeErr
			}
			if wantErr == nil {
				wantErr = tc.stderrErr
			}
			if err := waitForTurnExit(t, done); !errors.Is(err, wantErr) {
				t.Fatalf("TUI exit = %v, want %v", err, wantErr)
			}
			tuiPeerClosed(t, peer)
			if tc.closeErr != nil && closes.Load() != 1 {
				t.Fatalf("transport close calls = %d, want 1", closes.Load())
			}
			if tc.reconnect && redials != 1 {
				t.Fatalf("redials = %d, want 1", redials)
			}
			want := ""
			wantWrites := 0
			if tc.state == "running" {
				wantWrites = 1
			}
			if tc.state == "running" && tc.stderrErr == nil {
				want = "starscode attach " + fixtureTree + " " + fixtureRun + "\nstarscode cancel " + fixtureTree + " " + fixtureRun + "\n"
			}
			if stderr.String() != want || writes != wantWrites || strings.Contains(terminal.String(), "starscode attach ") {
				t.Fatalf("takeover diagnostics = %q, want %q; terminal = %q", &stderr, want, &terminal)
			}
			if got, err := os.ReadFile(filepath.Join(home, "sessions")); err != nil || string(got) != "old Store path is a file" {
				t.Fatalf("legacy sessions path = %q, %v", got, err)
			}
			if tc.name == "sensitive input" {
				assertCoreDir(t, workspace)
				logs, err := os.ReadFile(filepath.Join(home, "starscode.log"))
				if err != nil || bytes.Contains(logs, []byte("private-")) {
					t.Fatal("TUI log unavailable or contains private input")
				}
			}
		})
	}
}
