package tools

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFileCheckpointPublicationBoundary(t *testing.T) {
	dir := t.TempDir()
	r, env := New(), Env{Workspace: dir, SessionID: "checkpoint"}
	type receipt struct {
		name, before, after string
		existed, published  bool
	}
	var got []receipt
	ctx := WithFileCheckpoint(t.Context(), func(path string, existed bool, before, after []byte) func(bool) {
		name := filepath.Base(path)
		if existed {
			checkFileFixture(t, path, string(before))
		} else if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("creation already published: %v", err)
		}
		if name == "race" {
			writeFileFixture(t, path, "someone else")
		}
		return func(published bool) {
			got = append(got, receipt{name, string(before), string(after), existed, published})
			if published {
				checkFileFixture(t, path, string(after))
			}
		}
	})
	call := func(tool, name, old, value string, wantErr bool) {
		t.Helper()
		_, err := r.Execute(ctx, env, tool, json.RawMessage(fileMutationArgs(tool, name, old, value)))
		if (err != nil) != wantErr {
			t.Fatalf("%s %s: %v", tool, name, err)
		}
	}
	call("write", "file", "", "first", false)
	call("edit", "file", "missing", "never", true)
	call("edit", "file", "first", "second", false)
	call("write", "race", "", "ours", true)
	checkFileFixture(t, filepath.Join(dir, "race"), "someone else")
	callFileTool(t, r, env, "write", fileMutationArgs("write", "plain", "", "plain"), "")
	want := []receipt{{"file", "", "first", false, true}, {"file", "first", "second", true, true}, {"race", "", "ours", false, false}}
	if !slices.Equal(got, want) {
		t.Fatalf("receipts: %+v", got)
	}
}
