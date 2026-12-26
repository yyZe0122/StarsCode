package coreclient_test

import (
	"context"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestStarProfileSingleSubmissionAndExactReceipt(t *testing.T) {
	for _, method := range []string{localipc.ProfileSave, localipc.ProfileArchive, localipc.ProfileDelete, "start_turn"} {
		t.Run(method, func(t *testing.T) {
			ctx := testContext(t)
			caps := []string{localipc.GroupCore, localipc.GroupProfiles}
			c, peer := openProfileUsePeer(t, ctx, caps)
			v := profileTemplate()
			v.Kind = agentprofile.Star
			ref, err := v.Ref(driver.GlobalScope)
			if err != nil {
				t.Fatal(err)
			}
			change := localipc.ProfileArchiveParams{Workspace: "/project", Scope: ref.Scope, ProfileID: ref.ProfileID, ExpectedRevision: ref.Revision}
			submit := async(func() (coreclient.ProfileReceipt, error) {
				switch method {
				case localipc.ProfileSave:
					return c.ProfileSaveOnce(ctx, localipc.ProfileSaveParams{Workspace: change.Workspace, Scope: ref.Scope, ProfileID: ref.ProfileID, ExpectedRevision: localipc.ProfileAbsent, Profile: v})
				case localipc.ProfileArchive:
					return c.ProfileArchiveOnce(ctx, change, v)
				case localipc.ProfileDelete:
					return c.ProfileDeleteOnce(ctx, localipc.ProfileDeleteParams(change))
				default:
					return c.StartProfileOnce(ctx, localipc.StartTurnParams{Workspace: change.Workspace, Input: "private-marker", ProfileRef: &ref})
				}
			})
			req := readRequest(t, peer, method)
			_ = peer.Close() // Redial on the original client is a test failure.
			got := wait(t, ctx, submit)
			q := localipc.GetCommandReceiptParams{OriginInstance: instance, Method: method, RequestID: req.RequestID}
			if checkCode(t, got.err, "run_unresolved").RequestID != req.RequestID || got.value.Query() != q {
				t.Fatal("lost original write identity")
			}
			weak, _ := openProfileUsePeer(t, ctx, []string{localipc.GroupCore})
			_, err = weak.CheckProfileReceipt(ctx, got.value)
			checkCode(t, err, "run_unresolved")

			other, receiver := openProfileUsePeer(t, ctx, caps)
			want := localipc.ProfileWriteReceipt{Scope: ref.Scope, ProfileID: ref.ProfileID, Revision: ref.Revision, State: v.State}
			switch method {
			case localipc.ProfileArchive:
				v.State = agentprofile.Archived
				archived, err := v.Ref(ref.Scope)
				if err != nil {
					t.Fatal(err)
				}
				want.Revision, want.State = archived.Revision, v.State
			case localipc.ProfileDelete:
				want.Revision, want.State = localipc.ProfileAbsent, ""
			}
			for _, state := range []string{"pending", "unknown", "wrong", "done"} {
				check := async(func() (coreclient.ProfileReceipt, error) { return other.CheckProfileReceipt(ctx, got.value) })
				lookup := readRequest(t, receiver, localipc.GetCommandReceipt)
				if lookup.Params != q {
					t.Fatal("lookup retargeted")
				}
				receipt := localipc.CommandReceipt{State: state}
				if state == "wrong" || state == "done" {
					value := want
					if state == "wrong" {
						value.ProfileID = "other"
					}
					result := localipc.Result{RequestID: req.RequestID, Value: localipc.ProfileWriteResult{ProfileWrite: value}}
					if method == "start_turn" && state == "done" {
						result.Value = localipc.StartTurnResult{TreeID: treeA, RunID: runID}
					}
					raw, err := localipc.EncodeFrame(result)
					if err != nil {
						t.Fatal(err)
					}
					receipt = localipc.CommandReceipt{State: "done", Reply: string(raw[4:])}
				}
				sendFrame(t, receiver, localipc.Result{RequestID: lookup.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: receipt}})
				verified := wait(t, ctx, check)
				if state != "done" {
					checkCode(t, verified.err, "run_unresolved")
					continue
				}
				if verified.err != nil || verified.value.Query() != q || method == "start_turn" && verified.value.Started.TreeID != treeA ||
					method != "start_turn" && verified.value.Written != want {
					t.Fatalf("unexpected verified receipt %+v", verified)
				}
			}
		})
	}
}

func TestStarProfileLocalRefusalHasNoPendingReceipt(t *testing.T) {
	ctx := testContext(t)
	c, _ := openProfileUsePeer(t, ctx, []string{localipc.GroupCore, localipc.GroupProfiles})
	p := useProfileParams()
	for _, tc := range []localipc.StartTurnParams{
		{Input: "input"},
		{Input: "input", ProfileRef: &p.Ref, SessionID: new(treeA)},
		{Input: "input", ProfileRef: &p.Ref, PermissionTier: new("full")},
	} {
		r, err := c.StartProfileOnce(ctx, tc)
		if err == nil || r.Query().RequestID != "" {
			t.Fatal("invalid first turn reached submission")
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	r, err := c.StartProfileOnce(cancelled, localipc.StartTurnParams{Workspace: "/project", ProfileRef: &p.Ref, Input: "input"})
	if err == nil || r.Query().RequestID != "" {
		t.Fatal("local cancellation created a pending write")
	}
}
