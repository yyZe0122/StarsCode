package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func useProfileParams() localipc.ProfilePreflightParams {
	return localipc.ProfilePreflightParams{
		Workspace: "/private", Ref: driver.ProfileRef{Scope: driver.WorkspaceScope, ProfileID: "review", Revision: treeA + treeA},
	}
}

func openProfileUsePeer(t *testing.T, ctx context.Context, grant []string) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.GroupCore, localipc.GroupProfiles}
	opened := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, coreclient.Handshake{OptionalCapabilities: caps},
			func(context.Context) (net.Conn, error) { t.Error("unexpected redial"); return nil, net.ErrClosed })
	})
	if hello := readFrame(t, peer).(localipc.Hello); hello.Minor != localipc.ProtocolMinor || !slices.Equal(hello.Capabilities, caps) {
		t.Fatal("wrong offer")
	}
	sendFrame(t, peer, localipc.HelloAck{Mode: localipc.ModePersistent, Major: localipc.ProtocolMajor, Minor: localipc.ProtocolMinor, Capabilities: grant, InstanceID: instance})
	ready := wait(t, ctx, opened)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	t.Cleanup(func() { _ = ready.value.Close() })
	return ready.value, peer
}

func TestProfileUseClientWeakPeerSendsNothing(t *testing.T) {
	for _, tc := range []struct {
		minor uint32
		caps  []string
	}{
		{7, []string{localipc.GroupCore}}, {7, []string{localipc.GroupProfiles}},
	} {
		ctx := testContext(t)
		c, peer := openProfileUsePeer(t, ctx, tc.caps)
		p := useProfileParams()
		if !slices.Contains(tc.caps, localipc.GroupProfiles) {
			if slices.Contains(c.Negotiated().Capabilities, localipc.GroupProfiles) {
				t.Fatal("accepted old peer echo")
			}
			_, err := c.ProfilePreflight(ctx, p)
			checkCode(t, err, "unsupported_command")
		}
		_, next, err := c.StartTurn(ctx, localipc.StartTurnParams{Workspace: p.Workspace, Input: "task", ProfileRef: &p.Ref})
		if next != nil || checkCode(t, err, "unsupported_command").Detail != "" {
			t.Fatal("weak peer accepted profile start")
		}
		_ = c.Close()
		expectPipeClosed(t, peer)
	}
}

func TestProfilePreflightClientChecksTargetAndNeverRedials(t *testing.T) {
	ctx := testContext(t)
	c, peer := openProfileUsePeer(t, ctx, []string{localipc.GroupProfiles})
	p := useProfileParams()
	call := func() (localipc.ProfilePreflightResult, error) { return c.ProfilePreflight(ctx, p) }
	value := localipc.ProfilePreflightResult{Ref: p.Ref, Basis: "prospective", State: "conditional", Reason: "parent_required"}
	done := async(call)
	req := readRequest(t, peer, localipc.ProfilePreflight)
	if !reflect.DeepEqual(req.Params, p) {
		t.Fatal("preflight changed target")
	}
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: value})
	if got := wait(t, ctx, done); got.err != nil || got.value != value {
		t.Fatalf("preflight response: %#v", got)
	}
	value.Ref.Revision = treeB + treeB
	for _, bad := range []any{value, localipc.StatusResult{State: "private-marker"}} {
		done = async(call)
		req = readRequest(t, peer, localipc.ProfilePreflight)
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: bad})
		if got := wait(t, ctx, done); got.err != (localipc.Error{RequestID: req.RequestID, Code: "protocol_error"}) || got.value != (localipc.ProfilePreflightResult{}) {
			t.Fatal("accepted unrelated preflight result")
		}
	}
	for code, want := range map[string]string{"private-marker": "command_failed", "profile_conflict": "profile_conflict"} {
		done = async(call)
		req = readRequest(t, peer, localipc.ProfilePreflight)
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: "/private/marker"})
		if got := wait(t, ctx, done); got.err != (localipc.Error{RequestID: req.RequestID, Code: want}) {
			t.Fatal("unsafe preflight error")
		}
	}
	done = async(call)
	readRequest(t, peer, localipc.ProfilePreflight)
	_ = peer.Close()
	if got := wait(t, ctx, done); got.err == nil {
		t.Fatal("successful preflight after disconnect")
	}
}

func TestProfileTurnClientStripsOnlyProfileDiagnostics(t *testing.T) {
	ctx := testContext(t)
	c, peer := openProfileUsePeer(t, ctx, []string{localipc.GroupCore, localipc.GroupProfiles})
	p := useProfileParams()
	for _, ref := range []*driver.ProfileRef{&p.Ref, nil} {
		done := async(func() (*coreclient.Client, error) {
			_, next, err := c.StartTurn(ctx, localipc.StartTurnParams{Workspace: p.Workspace, Input: "task", ProfileRef: ref})
			return next, err
		})
		req := readRequest(t, peer, "start_turn")
		problem := localipc.Error{RequestID: req.RequestID, Code: "rules_error", Detail: "/private/marker"}
		sendFrame(t, peer, problem)
		if ref != nil {
			problem.Detail = ""
		}
		if got := wait(t, ctx, done); got.value != nil || got.err != problem {
			t.Fatalf("wrong diagnostic: %v", got.err)
		}
	}
	for code, want := range map[string]string{"invalid_media": "invalid_media", "export_conflict": "run_unresolved"} {
		done := async(func() (*coreclient.Client, error) {
			_, next, err := c.StartTurn(ctx, localipc.StartTurnParams{Workspace: p.Workspace, Input: "task", ProfileRef: &p.Ref})
			return next, err
		})
		req := readRequest(t, peer, "start_turn")
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code})
		if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: req.RequestID, Code: want}) {
			t.Fatalf("profile start %s: %v", code, got.err)
		}
	}
}

type profileUseReceiptHost struct{ receiptHost }

func (h *profileUseReceiptHost) ProfilePreflight(context.Context, localipc.ProfilePreflightParams) (localipc.ProfilePreflightResult, error) {
	return localipc.ProfilePreflightResult{}, errors.New("unexpected preflight")
}

func TestProfileStartRecoversFrozenRequestOnlyOnSameCore(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sends int
	}{
		{"same generation", 2}, {"changed generation", 1}, {"weak retry", 1}, {"missing Core", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := testContext(t)
			caps := []string{localipc.GroupCore, localipc.GroupProfiles}
			host := &profileUseReceiptHost{}
			s, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
			if err != nil {
				t.Fatal(err)
			}
			capture := &capturedWrites{}
			p := useProfileParams()
			original := p.Ref
			c, err := coreclient.Open(ctx, receiptPipe(t, ctx, s, capture, true), coreclient.Handshake{OptionalCapabilities: caps},
				func(ctx context.Context) (net.Conn, error) {
					p.Ref.Scope, p.Ref.ProfileID, p.Ref.Revision = driver.GlobalScope, "changed", treeB+treeB
					retry := s
					var err error
					switch tc.name {
					case "changed generation":
						retry, err = localipc.NewServer(nextInstance, localipc.ModePersistent, caps, host, ipcTestStore(t))
					case "weak retry":
						retry, err = localipc.NewServer(instance, localipc.ModePersistent, []string{localipc.GroupCore}, host, ipcTestStore(t))
					case "missing Core":
						return nil, errors.New("/private/marker")
					}
					if err != nil {
						return nil, err
					}
					return receiptPipe(t, ctx, retry, capture, false), nil
				})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			v, next, err := c.StartTurn(ctx, localipc.StartTurnParams{Workspace: p.Workspace, Input: "task", ProfileRef: &p.Ref})
			if next != nil {
				defer next.Close()
			}
			if len(capture.requests) != tc.sends || host.executions.Load() != 1 {
				t.Fatal("unexpected request or host call count")
			}
			req := mustSessionRequest(t, capture.requests[0])
			if req.Method != "start_turn" || *req.Params.(localipc.StartTurnParams).ProfileRef != original {
				t.Fatal("incorrect first request")
			}
			if tc.sends == 2 {
				if next == nil || next == c || err != nil || v != (localipc.StartTurnResult{TreeID: treeA, RunID: runID}) || !bytes.Equal(capture.requests[0], capture.requests[1]) {
					t.Fatalf("recovery changed original request or receipt: %v", err)
				}
			} else if next != nil || err != (localipc.Error{RequestID: req.RequestID, Code: "run_unresolved"}) {
				t.Fatalf("unsafe or incorrect recovery failure: %v", err)
			}
		})
	}
}
