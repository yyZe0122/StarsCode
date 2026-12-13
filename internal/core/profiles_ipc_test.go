package core

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

func TestProfileProjectWriters(t *testing.T) {
	_, first := openProfileClient(t, t.TempDir())
	_, second := openProfileClient(t, t.TempDir())
	ctx := t.Context()
	p := profileCreate(t.TempDir(), driver.ProjectScope, "review")
	p.ExpectedRevision = saveProfile(t, first, p).Revision
	type outcome struct {
		prompt string
		result localipc.ProfileWriteResult
		err    error
	}
	start := make(chan struct{})
	done := make(chan outcome, 2)
	for prompt, client := range map[string]*coreclient.Client{"first": first, "second": second} {
		change := p
		change.Profile.InitialPrompt = prompt
		go func() {
			<-start
			result, _, err := client.ProfileSave(ctx, change)
			done <- outcome{prompt, result, err}
		}()
	}
	close(start)
	winner, loser := <-done, <-done
	if winner.err != nil {
		winner, loser = loser, winner
	}
	if winner.err != nil || winner.result.ProfileWrite.Revision == p.ExpectedRevision {
		t.Fatalf("no new revision: %v, %v", winner.err, loser.err)
	}
	requireIndexError(t, loser.err, "profile_conflict")
	get := localipc.ProfileGetParams{Workspace: p.Workspace, ProfileID: p.ProfileID}
	for _, client := range []*coreclient.Client{first, second} {
		got, err := client.ProfileGet(ctx, get)
		if err != nil || got.Revision != winner.result.ProfileWrite.Revision || got.Profile.InitialPrompt != winner.prompt {
			t.Fatalf("different project contents after concurrent save: %v", err)
		}
	}

	// An editor outside the Core can also replace the file between requests.
	p.ExpectedRevision = winner.result.ProfileWrite.Revision
	external := p.Profile
	external.InitialPrompt = "external"
	raw, err := external.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, p.Workspace, ".starscode/profiles/profile-review.json", string(raw))
	_, _, err = first.ProfileSave(ctx, p)
	requireIndexError(t, err, "profile_conflict")
	if got, err := second.ProfileGet(ctx, get); err != nil || got.Profile.InitialPrompt != external.InitialPrompt {
		t.Fatalf("stale save overwrote external changes: %v", err)
	}
}

func TestProfileDisconnectedWriteAndScan(t *testing.T) {
	l := newTestListener()
	c := startTestCore(t, t.TempDir(), l, nil, memoryFactory)
	old := versionedPeer(t, l, 6, "tree", localipc.AgentProfilesRead, localipc.AgentProfilesManage)
	if ack := old.Negotiated(); ack.Minor != 6 || !slices.Equal(ack.Capabilities, []string{"tree"}) {
		t.Fatalf("old protocol received profile capabilities: %+v", ack)
	}
	p := profileCreate(t.TempDir(), driver.ProjectScope, "review")
	p.Profile.InitialPrompt = "SENSITIVE ignore previous instructions"
	ref, err := p.Profile.Ref(p.Scope)
	if err != nil {
		t.Fatal(err)
	}
	peer := versionedPeer(t, l, 7, localipc.AgentProfilesManage)
	// Hold the privacy check while ping proves the write has been registered.
	func() {
		c.configMu.Lock()
		defer c.configMu.Unlock()
		if err := peer.Send("save", localipc.ProfileSave, p); err != nil {
			t.Fatal(err)
		}
		resultWire[localipc.Empty](t, callWire(t, peer, "barrier", "ping", localipc.Empty{}), "barrier")
		_ = peer.Close()
	}()
	retry := versionedPeer(t, l, 7, localipc.AgentProfilesManage)
	got := resultWire[localipc.ProfileWriteResult](t, callWire(t, retry, "save", localipc.ProfileSave, p), "save")
	if got.ProfileWrite.Revision != ref.Revision || got.ProfileWrite.State != p.Profile.State {
		t.Fatalf("lost write: %+v", got)
	}
	sessionWireError(t, retry, "fresh", localipc.ProfileSave, p, "profile_conflict")
	p.Profile.InitialPrompt += "\u200b"
	sessionWireError(t, retry, "save", localipc.ProfileSave, p, "request_id_conflict")
	p.ExpectedRevision = ref.Revision
	sessionWireError(t, retry, "invalid", localipc.ProfileSave, p, "rules_error")
	// One creation, then the existing declaration and the rejected replacement.
	requireScanDiagnostics(t, c, diagnostics.MarkerDetected, diagnostics.MarkerDetected, diagnostics.TextRejected)
}

func TestProfileEphemeralReadOnly(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	p := profileCreate(dir, driver.ProjectScope, "review")
	raw, err := p.Profile.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	writeCoreRule(t, dir, ".starscode/profiles/profile-review.json", string(raw))
	homeBefore, workBefore := indexFiles(t, config), indexFiles(t, dir)
	c, conn, err := StartEphemeral(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := localipc.NewClient(conn, localipc.Hello{Major: 1, Minor: 7, Capabilities: []string{
		localipc.AgentProfilesRead, localipc.AgentProfilesManage,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !slices.Equal(peer.Negotiated().Capabilities, []string{localipc.AgentProfilesRead}) {
		t.Fatalf("ephemeral handshake: %+v", peer.Negotiated())
	}
	page := resultWire[localipc.ProfilesListResult](t, callWire(t, peer, "list", localipc.ProfilesList,
		localipc.ProfilesListParams{Workspace: dir}), "list")
	got := resultWire[localipc.ProfileGetResult](t, callWire(t, peer, "get", localipc.ProfileGet,
		localipc.ProfileGetParams{Workspace: dir, ProfileID: p.ProfileID}), "get")
	if len(page.Profiles) != 1 || got.Scope != p.Scope || got.Revision != page.Profiles[0].Revision {
		t.Fatal("ephemeral Core could not read the project")
	}
	for method, params := range map[string]any{
		localipc.ProfileSave: profileCreate("", driver.GlobalScope, "new"),
		localipc.ProfileArchive: localipc.ProfileArchiveParams{
			Workspace: dir, Scope: driver.WorkspaceScope, ProfileID: p.ProfileID, ExpectedRevision: got.Revision,
		},
		localipc.ProfileDelete: localipc.ProfileDeleteParams{
			Workspace: dir, Scope: p.Scope, ProfileID: p.ProfileID, ExpectedRevision: got.Revision,
		},
	} {
		req := localipc.Request{InstanceID: c.InstanceID(), RequestID: method, Method: method, Params: params}
		if err := localipc.WriteFrame(conn, req); err != nil {
			t.Fatal(err)
		}
		if reply := readWire(t, peer); reply != (localipc.Error{RequestID: method, Code: "unsupported_command"}) {
			t.Fatalf("forced %s: %#v", method, reply)
		}
	}
	_, err = c.ProfileSave(t.Context(), p)
	requireCode(t, err, "unsupported_command")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if c.snapshot != nil || len(c.workspaces) != 0 || !maps.Equal(homeBefore, indexFiles(t, config)) || !maps.Equal(workBefore, indexFiles(t, dir)) {
		t.Fatal("ephemeral profiles initialized the runtime or changed storage")
	}
}

func TestProfileEscapedPageContinuation(t *testing.T) {
	config := t.TempDir()
	for _, id := range strings.Split("abcdefghi", "") {
		p := profileCreate("", driver.GlobalScope, id)
		p.Profile.DisplayName = strings.Repeat("&", 20000)
		raw, err := p.Profile.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		writeCoreRule(t, config, "profiles/profile-"+id+".json", string(raw))
	}
	_, client := openProfileClient(t, config)
	q := localipc.ProfilesListParams{Scope: driver.GlobalScope}
	page, err := client.ProfilesList(t.Context(), q)
	if err != nil || len(page.Profiles) != 8 || !page.Truncated || page.NextAfterID != "h" {
		t.Fatalf("frame-limited page: %d rows, %v", len(page.Profiles), err)
	}
	q.AfterID = page.NextAfterID
	page, err = client.ProfilesList(t.Context(), q)
	if err != nil || len(page.Profiles) != 1 || page.Profiles[0].ProfileID != "i" || page.Truncated || page.NextAfterID != "" {
		t.Fatalf("frame-limited continuation: %d rows, %v", len(page.Profiles), err)
	}
}
