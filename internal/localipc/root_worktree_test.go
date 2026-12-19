package localipc

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootWorktreeStrictWire(t *testing.T) {
	if _, err := NewServer(testInstance, ModePersistent, []string{GroupCore}, struct{ Host }{}, ipcTestStore(t)); err == nil {
		t.Fatal("missing host accepted")
	}
	peer, _ := inspectionClient(t, testServer(t, &fakeHost{}, GroupCore))
	for _, method := range []string{RootWorktreeBranches, RootWorktreeCreate, RootWorktreeDiff, RootWorktreeClean} {
		if err := peer.Send("a", method, nil); err != (Error{RequestID: "a", Code: "unsupported_command"}) {
			t.Fatal(method, err)
		}
	}
	dir := t.TempDir()
	oid := strings.Repeat("a", 40)
	good := RootWorktreeCreateParams{ProjectRoot: dir, ProjectToken: indexKey, WorktreeID: testTree, BaseRef: "refs/heads/main", BaseOID: oid}
	for _, f := range []func(*RootWorktreeCreateParams){
		func(p *RootWorktreeCreateParams) { p.BaseRef = "refs/remotes/origin/main" },
		func(p *RootWorktreeCreateParams) { p.BaseOID = "abcd" },
		func(p *RootWorktreeCreateParams) { p.ProjectToken = "" },
		func(p *RootWorktreeCreateParams) { p.WorktreeID = "../other" },
		func(p *RootWorktreeCreateParams) { p.Name = strings.Repeat("x", 1025) },
	} {
		p := good
		f(&p)
		if _, err := EncodeFrame(Request{testInstance, "a", RootWorktreeCreate, p}); err == nil {
			t.Fatal("accepted invalid creation request")
		}
	}
	for _, method := range []string{RootWorktreeDiff, RootWorktreeClean} {
		for _, extra := range []string{`"force":true`, `"workspace":"." `, `"base_oid":"HEAD"`, `"worktree_id":null`} {
			if _, err := decodeFrame(logsRequestPayload(testInstance, method, `{"worktree_id":"`+testTree+`",`+extra+`}`)); err == nil {
				t.Fatal(extra)
			}
		}
	}
	if _, err := EncodeFrame(Result{"a", RootWorktreeCreateResult{RootWorktreeCreated{testTree, filepath.Join(dir, "root-"+testTree), "starscode/" + strings.Repeat("a", 950)}}}); err == nil {
		t.Fatal("oversized receipt")
	}
	var row SessionSummary
	if json.Unmarshal([]byte(`{"tree_id":"`+testTree+`","title":"title","head_seq":"1","updated_at":"`+testAt+`","worktree_state":"cleaned"}`), &row) == nil {
		t.Fatal("unbound worktree metadata")
	}
	if _, err := EncodeFrame(Result{"a", RootWorktreeDiffResult{RootWorktreeDiffPage{WorktreeID: testTree, BaseOID: oid, Entries: []DiffEntry{}, Preview: &DiffPreview{EntryID: indexKey, Kind: "binary"}}}}); err == nil {
		t.Fatal("unbound preview")
	}
}
