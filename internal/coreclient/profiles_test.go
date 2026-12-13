package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"reflect"
	"slices"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func profileTemplate() agentprofile.ProfileV1 {
	return agentprofile.ProfileV1{
		SchemaVersion: 1, ProfileID: "review", DisplayName: "审查", State: agentprofile.Active,
		Kind: agentprofile.Planet, Role: "reviewer", InitialPrompt: "private-marker",
		Binding: agentprofile.Binding{Slot: agentprofile.DefaultSlot}, Mode: driver.Agent, Worktree: agentprofile.Inherit,
		PermissionCeiling: []string{"task"}, InputModalities: []string{"text"}, OutputModalities: []string{"text"},
	}
}

func openProfilePeer(t *testing.T, ctx context.Context, minor uint32, grant []string) (*coreclient.Client, net.Conn) {
	t.Helper()
	conn, peer := pipePair(t, ctx)
	caps := []string{localipc.AgentProfilesManage, localipc.AgentProfilesRead}
	h := coreclient.Handshake{MinMinor: 6, MaxMinor: 7, OptionalCapabilities: caps}
	opened := async(func() (*coreclient.Client, error) {
		return coreclient.Open(ctx, conn, h, func(context.Context) (net.Conn, error) {
			t.Error("unexpected redial")
			return nil, net.ErrClosed
		})
	})
	if hello := readFrame(t, peer).(localipc.Hello); hello.Minor != 7 || !slices.Equal(hello.Capabilities, caps) {
		t.Fatal("wrong profile offer")
	}
	sendFrame(t, peer, localipc.HelloAck{Major: 1, Minor: minor, Capabilities: grant, InstanceID: instance})
	ready := wait(t, ctx, opened)
	if ready.err != nil {
		t.Fatal(ready.err)
	}
	t.Cleanup(func() { _ = ready.value.Close() })
	return ready.value, peer
}

func TestProfileClientWeakPeerSendsNothing(t *testing.T) {
	ctx := testContext(t)
	c, peer := openProfilePeer(t, ctx, 6, []string{localipc.AgentProfilesRead, localipc.AgentProfilesManage})
	if len(c.Negotiated().Capabilities) != 0 {
		t.Fatal("accepted echoed profile capabilities on 1.6")
	}
	_, err := c.ProfilesList(ctx, localipc.ProfilesListParams{})
	checkCode(t, err, "unsupported_command")
	_, err = c.ProfileGet(ctx, localipc.ProfileGetParams{})
	checkCode(t, err, "unsupported_command")
	_, _, err = c.ProfileSave(ctx, localipc.ProfileSaveParams{})
	checkCode(t, err, "unsupported_command")
	_, _, err = c.ProfileArchive(ctx, localipc.ProfileArchiveParams{})
	checkCode(t, err, "unsupported_command")
	_, _, err = c.ProfileDelete(ctx, localipc.ProfileDeleteParams{})
	checkCode(t, err, "unsupported_command")
	_ = c.Close()
	expectPipeClosed(t, peer)
}

func TestProfileClientReadsAndPrivateReplies(t *testing.T) {
	ctx := testContext(t)
	c, peer := openProfilePeer(t, ctx, 7, []string{localipc.AgentProfilesRead})
	_, _, err := c.ProfileDelete(ctx, localipc.ProfileDeleteParams{})
	checkCode(t, err, "unsupported_command")
	p := profileTemplate()
	ref, err := p.Ref(driver.GlobalScope)
	if err != nil {
		t.Fatal(err)
	}
	get := func() (localipc.ProfileGetResult, error) {
		return c.ProfileGet(ctx, localipc.ProfileGetParams{Scope: ref.Scope, ProfileID: ref.ProfileID})
	}
	list := func() (localipc.ProfilesListResult, error) {
		return c.ProfilesList(ctx, localipc.ProfilesListParams{Workspace: "/w", AfterID: "a", Limit: 1})
	}
	one := async(get)
	getReq := readRequest(t, peer, localipc.ProfileGet)
	two := async(list)
	listReq := readRequest(t, peer, localipc.ProfilesList)
	page := localipc.ProfilesListResult{Profiles: []localipc.ProfileSummary{{
		ProfileID: ref.ProfileID, DisplayName: p.DisplayName, Scope: ref.Scope, Revision: ref.Revision, State: p.State,
	}}}
	template := localipc.ProfileGetResult{Scope: ref.Scope, Revision: ref.Revision, Profile: p}
	sendFrame(t, peer, localipc.Result{RequestID: listReq.RequestID, Value: page})
	sendFrame(t, peer, localipc.Result{RequestID: getReq.RequestID, Value: template})
	if got := wait(t, ctx, one); got.err != nil || !reflect.DeepEqual(got.value, template) {
		t.Fatal("wrong profile get result")
	}
	if got := wait(t, ctx, two); got.err != nil || !reflect.DeepEqual(got.value, page) {
		t.Fatal("wrong list page")
	}
	page.Profiles[0].ProfileID = "a"
	for _, bad := range []any{page, template} {
		done := async(list)
		req := readRequest(t, peer, localipc.ProfilesList)
		sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: bad})
		if got := wait(t, ctx, done); got.err != (localipc.Error{RequestID: req.RequestID, Code: "protocol_error"}) || len(got.value.Profiles) != 0 {
			t.Fatal("accepted a repeated cursor or returned a body for a list")
		}
	}
	template.Scope = driver.ProjectScope
	one = async(get)
	req := readRequest(t, peer, localipc.ProfileGet)
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: template})
	if got := wait(t, ctx, one); got.value.Profile.InitialPrompt != "" || checkCode(t, got.err, "protocol_error").Detail != "" {
		t.Fatal("wrong scope returned a private template")
	}
	for code, want := range map[string]string{"private-marker": "command_failed", "profile_conflict": "profile_conflict"} {
		done := async(get)
		req := readRequest(t, peer, localipc.ProfileGet)
		sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: p.InitialPrompt})
		if got := wait(t, ctx, done); got.err != (localipc.Error{RequestID: req.RequestID, Code: want}) {
			t.Fatal("unsafe profile error")
		}
	}
	done := async(list)
	readRequest(t, peer, localipc.ProfilesList)
	_ = peer.Close()
	if got := wait(t, ctx, done); got.err == nil {
		t.Fatal("successful list after disconnect")
	}
}

func TestProfileClientRejectsWrongWriteTarget(t *testing.T) {
	ctx := testContext(t)
	c, peer := openProfilePeer(t, ctx, 7, []string{localipc.AgentProfilesManage})
	p := localipc.ProfileDeleteParams{Scope: driver.GlobalScope, ProfileID: "review", ExpectedRevision: treeA + treeA}
	remove := func() (*coreclient.Client, error) {
		_, next, err := c.ProfileDelete(ctx, p)
		return next, err
	}
	done := async(remove)
	req := readRequest(t, peer, localipc.ProfileDelete)
	wrong := localipc.ProfileWriteReceipt{Scope: p.Scope, ProfileID: "other", Revision: localipc.ProfileAbsent}
	sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ProfileWriteResult{ProfileWrite: wrong}})
	if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: req.RequestID, Code: "protocol_error"}) {
		t.Fatal("accepted another profile's write receipt")
	}
	done = async(remove)
	req = readRequest(t, peer, localipc.ProfileDelete)
	sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: "private-marker", Detail: "private-marker"})
	if got := wait(t, ctx, done); got.value != nil || got.err != (localipc.Error{RequestID: req.RequestID, Code: "command_failed"}) {
		t.Fatal("unsafe write diagnostic")
	}
}

type profileReceiptHost struct {
	receiptHost
	want localipc.ProfileWriteResult
}

func (h *profileReceiptHost) ProfileSave(context.Context, localipc.ProfileSaveParams) (localipc.ProfileWriteResult, error) {
	return h.want, h.execute()
}

func (h *profileReceiptHost) ProfileArchive(context.Context, localipc.ProfileArchiveParams) (localipc.ProfileWriteResult, error) {
	return h.want, h.execute()
}

func (h *profileReceiptHost) ProfileDelete(context.Context, localipc.ProfileDeleteParams) (localipc.ProfileWriteResult, error) {
	return h.want, h.execute()
}

func TestProfileClientRecoversOriginalWriteOnly(t *testing.T) {
	for _, method := range []string{localipc.ProfileSave, localipc.ProfileArchive, localipc.ProfileDelete} {
		for _, tc := range []struct {
			generation, code string
			sends            int
		}{{instance, "", 2}, {nextInstance, "instance_changed", 1}, {"", "run_unresolved", 1}} {
			t.Run(method+"/"+tc.code, func(t *testing.T) {
				ctx := testContext(t)
				template := profileTemplate()
				ref, err := template.Ref(driver.WorkspaceScope)
				if err != nil {
					t.Fatal(err)
				}
				r := localipc.ProfileWriteReceipt{Scope: ref.Scope, ProfileID: ref.ProfileID, Revision: ref.Revision, State: template.State}
				switch method {
				case localipc.ProfileArchive:
					r.Revision, r.State = treeB+treeB, agentprofile.Archived
				case localipc.ProfileDelete:
					r.Revision, r.State = localipc.ProfileAbsent, ""
				}
				host := &profileReceiptHost{want: localipc.ProfileWriteResult{ProfileWrite: r}}
				caps := []string{localipc.AgentProfilesManage}
				server, err := localipc.NewServer(instance, caps, host)
				if err != nil {
					t.Fatal(err)
				}
				capture := &capturedWrites{}
				c, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), coreclient.Handshake{MaxMinor: 7, OptionalCapabilities: caps},
					func(ctx context.Context) (net.Conn, error) {
						template.PermissionCeiling[0], template.InputModalities[0], template.OutputModalities[0] = "shell", "image", "video"
						if tc.generation == "" {
							return nil, errors.New(template.InitialPrompt)
						}
						retry := server
						if tc.generation != instance {
							var err error
							retry, err = localipc.NewServer(tc.generation, caps, host)
							if err != nil {
								return nil, err
							}
						}
						return receiptPipe(t, ctx, retry, capture, false), nil
					})
				if err != nil {
					t.Fatal(err)
				}
				defer c.Close()
				var result localipc.ProfileWriteResult
				var next *coreclient.Client
				target := localipc.ProfileArchiveParams{Workspace: "/w", Scope: ref.Scope, ProfileID: ref.ProfileID, ExpectedRevision: ref.Revision}
				switch method {
				case localipc.ProfileSave:
					result, next, err = c.ProfileSave(ctx, localipc.ProfileSaveParams{
						Workspace: "/w", Scope: ref.Scope, ProfileID: ref.ProfileID, ExpectedRevision: localipc.ProfileAbsent, Profile: template})
				case localipc.ProfileArchive:
					result, next, err = c.ProfileArchive(ctx, target)
				case localipc.ProfileDelete:
					result, next, err = c.ProfileDelete(ctx, localipc.ProfileDeleteParams(target))
				}
				if next != nil {
					defer next.Close()
				}
				if host.executions.Load() != 1 || len(capture.requests) != tc.sends {
					t.Fatal("repeated write or replayed to another instance")
				}
				req := mustSessionRequest(t, capture.requests[0])
				if req.Method != method || tc.sends == 2 && !bytes.Equal(capture.requests[0], capture.requests[1]) {
					t.Fatal("recovery changed original request")
				}
				if tc.code != "" {
					if next != nil || err != (localipc.Error{RequestID: req.RequestID, Code: tc.code}) {
						t.Fatalf("unsafe or incorrect recovery failure: %v", err)
					}
				} else if err != nil || next == nil || next == c || result != host.want {
					t.Fatalf("wrong recovered receipt or client: %v", err)
				}
			})
		}
	}
}
