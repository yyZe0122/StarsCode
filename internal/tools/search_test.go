package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func writeSearchFixture(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func searchPaths(root string, names ...string) []string {
	var paths []string
	for _, name := range names {
		paths = append(paths, filepath.Join(root, filepath.FromSlash(name)))
	}
	return paths
}

func isolatedSearchEnv(t *testing.T, workspace string) Env {
	t.Helper()
	path, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return Env{Workspace: path, Worktree: root}
}

func executeSearch(t *testing.T, registry *Registry, workspace, tool, args string) (Result, searchReport) {
	t.Helper()
	result, err := registry.Execute(context.Background(), Env{Workspace: workspace}, tool, json.RawMessage(args))
	if err != nil || result.Failed {
		t.Fatalf("%s(%s) = %+v, %v", tool, args, result, err)
	}
	var report searchReport
	decoder := json.NewDecoder(strings.NewReader(result.Text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&report); err != nil || report.TruncationReasons == nil {
		t.Fatalf("search report = %s, decode error = %v", result.Text, err)
	}
	return result, report
}

func completeSearchReport(report searchReport) searchReport {
	report.TruncationReasons = []string{}
	return report
}

func checkSearchReport(t *testing.T, got, want searchReport) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("search report = %+v\nwant %+v", got, want)
	}
}

func TestSearchFileCountersAndLinePreview(t *testing.T) {
	workspace := t.TempDir()
	exact := strings.Repeat("b", searchFileBytes-len("needle")) + "needle"
	fixtures := map[string]string{
		"01-lines.txt":            "no match\r\nneedle first\r\nneedle second\n",
		"02-exact.txt":            exact,
		"03-large.txt":            "\x00" + strings.Repeat("b", searchFileBytes),
		"04-nul.txt":              "needle\x00\n",
		"05-bad-utf8.txt":         "needle\xff\n",
		"06-denied.txt":           "needle\n",
		"07-denied-dir/child.txt": "needle\n",
		"08-after.txt":            "needle\n",
		"09-empty.txt":            "",
	}
	for path, text := range fixtures {
		writeSearchFixture(t, workspace, path, text)
	}
	fileDenied := denySearchRead(t, filepath.Join(workspace, "06-denied.txt"))
	dirDenied := denySearchRead(t, filepath.Join(workspace, "07-denied-dir"))

	reg := New()
	_, got := executeSearch(t, reg, workspace, "glob", `{"pattern":"**/*.txt","path":""}`)
	names := []string{"01-lines.txt", "02-exact.txt", "03-large.txt", "04-nul.txt", "05-bad-utf8.txt", "06-denied.txt"}
	if !dirDenied {
		names = append(names, "07-denied-dir/child.txt")
	}
	names = append(names, "08-after.txt", "09-empty.txt")
	want := completeSearchReport(searchReport{Matches: searchPaths(workspace, names...), ScannedFiles: len(names)})
	if dirDenied {
		want.SkippedUnreadable = 1
	}
	checkSearchReport(t, got, want)

	_, got = executeSearch(t, reg, workspace, "grep", `{"pattern":"needle"}`)
	want.SkippedOversized = 1
	want.SizeLimitReached = true
	want.truncate("file_size_limit")
	want.SkippedNonText = 2
	lines, exactPath, after := filepath.Join(workspace, "01-lines.txt"), filepath.Join(workspace, "02-exact.txt"), filepath.Join(workspace, "08-after.txt")
	want.Matches = []string{lines + ":2:needle first", lines + ":3:needle second", exactPath + ":1:" + exact[len(exact)-searchLineBytes:]}
	if fileDenied {
		want.SkippedUnreadable++
	} else {
		want.Matches = append(want.Matches, filepath.Join(workspace, "06-denied.txt")+":1:needle")
	}
	if !dirDenied {
		want.Matches = append(want.Matches, filepath.Join(workspace, "07-denied-dir", "child.txt")+":1:needle")
	}
	want.Matches = append(want.Matches, after+":1:needle")
	checkSearchReport(t, got, want)
	if !utf8.ValidString(got.Matches[2]) {
		t.Fatal("grep preview split a UTF-8 character")
	}
}

func TestGrepCentersUTF8PreviewOnMatch(t *testing.T) {
	workspace := t.TempDir()
	line := strings.Repeat("汉", 2000) + "needle" + strings.Repeat("🌟", 2000)
	writeSearchFixture(t, workspace, "long.txt", line)
	_, report := executeSearch(t, New(), workspace, "grep", `{"pattern":"n.edle"}`)
	if len(report.Matches) != 1 {
		t.Fatalf("matches = %d", len(report.Matches))
	}
	window := strings.TrimPrefix(report.Matches[0], filepath.Join(workspace, "long.txt")+":1:")
	if len(window) > 2048 || len(window) < 2042 || !utf8.ValidString(window) || !strings.Contains(line, window) ||
		strings.Index(window, "needle") != 1020 {
		t.Fatalf("invalid UTF-8 match window: length=%d offset=%d", len(window), strings.Index(window, "needle"))
	}
}

func TestSearchHardPrune(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, ".gitignore", "ignored.txt\n")
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	writeSearchFixture(t, workspace, "ignored.txt", "needle\n")
	writeSearchFixture(t, workspace, "work/.git", "gitdir: nowhere\n")
	writeSearchFixture(t, workspace, ".git/objects/secret", "needle\n")
	hard := []string{".git", ".cache", "node_modules"}
	for _, dir := range hard {
		writeSearchFixture(t, workspace, dir+"/hooks/.gitignore", "\x00")
		writeSearchFixture(t, workspace, dir+"/hooks/inside.txt", "needle\n")
	}
	reg := New()
	for _, respect := range []bool{true, false} {
		t.Run(fmt.Sprintf("ignore=%t", respect), func(t *testing.T) {
			args := fmt.Sprintf(`{"pattern":"**","respect_gitignore":%t}`, respect)
			_, got := executeSearch(t, reg, workspace, "glob", args)
			names := []string{".gitignore", "found.txt", "work/.git"}
			want := completeSearchReport(searchReport{ScannedFiles: 3, SkippedIgnored: 4})
			if !respect {
				names = []string{".cache/hooks/.gitignore", ".cache/hooks/inside.txt", ".git/hooks/.gitignore", ".git/hooks/inside.txt",
					".gitignore", "found.txt", "ignored.txt", "node_modules/hooks/.gitignore", "node_modules/hooks/inside.txt", "work/.git"}
				want.ScannedFiles = len(names)
				want.SkippedIgnored = 1
			}
			want.Matches = searchPaths(workspace, names...)
			checkSearchReport(t, got, want)

			starts := append(slices.Clone(hard), ".git/hooks", ".cache/hooks", "node_modules/hooks")
			if _, err := os.Stat(filepath.Join(workspace, ".GIT")); err == nil {
				starts = append(starts, ".GIT", ".GIT/hooks")
			}
			for _, path := range starts {
				args := fmt.Sprintf(`{"pattern":"needle","path":%q,"respect_gitignore":%t}`, path, respect)
				_, got := executeSearch(t, reg, workspace, "grep", args)
				dir, _, _ := strings.Cut(path, "/")
				want := completeSearchReport(searchReport{ScannedFiles: 2, SkippedNonText: 1,
					Matches: []string{filepath.Join(workspace, strings.ToLower(dir), "hooks", "inside.txt") + ":1:needle"}})
				if respect {
					want.IgnoreErrors = 1
				}
				if strings.EqualFold(path, ".git") {
					want.SkippedIgnored = 1
				}
				checkSearchReport(t, got, want)
			}
			for _, path := range []string{".git/objects", ".git/objects/secret"} {
				args := fmt.Sprintf(`{"pattern":"needle","path":%q,"respect_gitignore":%t}`, path, respect)
				_, got := executeSearch(t, reg, workspace, "grep", args)
				checkSearchReport(t, got, completeSearchReport(searchReport{SkippedIgnored: 1}))
			}
		})
	}
}

func TestSearchMatchLimit(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, "a.txt", "first\nsecond\n")
	writeSearchFixture(t, workspace, "z.txt", "third\n")
	reg := New()
	_, got := executeSearch(t, reg, workspace, "grep", `{"pattern":".","limit":2}`)
	a := filepath.Join(workspace, "a.txt")
	checkSearchReport(t, got, searchReport{
		Matches: []string{a + ":1:first", a + ":2:second"}, ScannedFiles: 1,
		Truncated: true, TruncationReasons: []string{"match_limit"},
	})
	_, got = executeSearch(t, reg, workspace, "glob", `{"pattern":"*.txt","limit":2}`)
	checkSearchReport(t, got, searchReport{
		Matches: searchPaths(workspace, "a.txt", "z.txt"), ScannedFiles: 2,
		Truncated: true, TruncationReasons: []string{"match_limit"},
	})
}

func TestSearchScanLimit(t *testing.T) {
	workspace := t.TempDir()
	for i := range searchFileLimit {
		name := filepath.Join(workspace, fmt.Sprintf("%05d.txt", i))
		if err := os.WriteFile(name, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeSearchFixture(t, workspace, "trailing/node_modules/ignored.txt", "needle\n")
	reg := New()
	_, got := executeSearch(t, reg, workspace, "glob", `{"pattern":"no-match"}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{ScannedFiles: 50000, ScanLimitReached: true, SkippedIgnored: 1}))
	writeSearchFixture(t, workspace, "50000.txt", "needle\n")
	_, got = executeSearch(t, reg, workspace, "glob", `{"pattern":"50000.txt"}`)
	checkSearchReport(t, got, searchReport{
		ScannedFiles: 50000, ScanLimitReached: true, Truncated: true, TruncationReasons: []string{"scan_limit"},
	})
}

func TestSearchOutputLimitAndDigest(t *testing.T) {
	workspace := t.TempDir()
	row := strings.Repeat("中文 \"<&>\\\t ", 48)
	writeSearchFixture(t, workspace, "one.txt", row+"first\n"+row+"second\n"+row+"third\n")
	reg := New()
	const args = `{"pattern":"中文","limit":3}`
	full, fullReport := executeSearch(t, reg, workspace, "grep", args)
	reg.MaxOutput = len(full.Text)
	equal, _ := executeSearch(t, reg, workspace, "grep", args)
	if equal != full {
		t.Fatalf("result changed at the exact byte limit: %+v", equal)
	}

	want := fullReport
	want.Matches = want.Matches[:1]
	want.TruncationReasons = []string{"match_limit", "output_limit"}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	reg.MaxOutput = len(encoded)
	first, got := executeSearch(t, reg, workspace, "grep", args)
	checkSearchReport(t, got, want)
	if first.Text != string(encoded) || !strings.Contains(first.Text, `\u003c`) {
		t.Fatalf("result failed exact JSON byte fitting: %s", first.Text)
	}
	writeSearchFixture(t, workspace, "one.txt", row+"first\n"+row+"second\n"+row+"THIRD\n")
	second, got := executeSearch(t, reg, workspace, "grep", args)
	checkSearchReport(t, got, want)
	if first.Text != second.Text || first.Digest == second.Digest {
		t.Fatalf("trimmed outputs must agree while the digests differ: %x and %x", first.Digest, second.Digest)
	}

	want.Matches = nil
	encoded, err = json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	reg.MaxOutput = len(encoded)
	_, got = executeSearch(t, reg, workspace, "grep", args)
	checkSearchReport(t, got, want)
	reg.MaxOutput--
	assertSearchError(t, reg, workspace, "grep", args, "search report metadata exceeds")
}

func TestSearchDefaultLimitAndOutputBound(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, "one.txt", strings.Repeat("needle\n", 201))
	reg := New()
	for _, test := range []struct {
		limit string
		hits  int
	}{
		{"", 200},
		{`,"limit":0`, 200},
		{`,"limit":-2`, 200},
		{`,"limit":1001`, 200},
		{`,"limit":900000000000000000000000`, 200},
		{`,"limit":1`, 1},
		{`,"limit":1000`, 201},
	} {
		_, report := executeSearch(t, reg, workspace, "grep", `{"pattern":"needle"`+test.limit+"}")
		if len(report.Matches) != test.hits || report.Truncated != (test.hits < 201) {
			t.Fatalf("limit argument %q: got %d matches, reasons %v", test.limit, len(report.Matches), report.TruncationReasons)
		}
	}
	row := strings.Repeat("中文 \"<&>\\\t", 70)
	writeSearchFixture(t, workspace, "one.txt", strings.Repeat(row+"\n", 201))
	result, report := executeSearch(t, reg, workspace, "grep", `{"pattern":"中文"}`)
	if len(result.Text) > 160<<10 || len(report.Matches) == 0 || len(report.Matches) >= 200 ||
		!slices.Equal(report.TruncationReasons, []string{"match_limit", "output_limit"}) {
		t.Fatalf("default output bound: got %d bytes, %d matches, reasons %v", len(result.Text), len(report.Matches), report.TruncationReasons)
	}
}

func assertSearchError(t *testing.T, registry *Registry, workspace, tool, args, message string) {
	t.Helper()
	result, err := registry.Execute(context.Background(), Env{Workspace: workspace}, tool, json.RawMessage(args))
	if err == nil || !strings.Contains(err.Error(), message) || result != (Result{}) {
		t.Fatalf("%s(%s) = %+v, %v, want error containing %q", tool, args, result, err, message)
	}
}

func TestSearchArgumentsAndEmptyReport(t *testing.T) {
	reg := New()
	workspace := t.TempDir()
	badWorkspace := filepath.Join(workspace, "missing")
	for _, test := range []struct{ args, message string }{
		{"null", "JSON object"},
		{"[]", "JSON object"},
		{"{}", "pattern is required"},
		{`{"pattern":null}`, "pattern is required"},
		{`{"pattern":""}`, "pattern is required"},
		{`{"pattern":2}`, "cannot unmarshal"},
		{`{"pattern":"["}`, "error parsing regexp"},
		{`{"pattern":".","path":null}`, "path cannot be null"},
		{`{"pattern":".","path":2}`, "cannot unmarshal"},
		{`{"pattern":".","limit":null}`, "limit cannot be null"},
		{`{"pattern":".","limit":2.5}`, "limit must be an integer"},
		{`{"pattern":".","limit":"2"}`, "limit must be an integer"},
		{`{"pattern":".","respect_gitignore":null}`, "respect_gitignore cannot be null"},
		{`{"pattern":".","respect_gitignore":"false"}`, "cannot unmarshal"},
		{`{"pattern":".","other":true}`, "unknown argument"},
	} {
		assertSearchError(t, reg, badWorkspace, "grep", test.args, test.message)
	}
	assertSearchError(t, reg, badWorkspace, "glob", `{"pattern":"*"}`, "open search workspace")

	for _, name := range []string{"glob", "grep"} {
		def := reg.tools[name]
		var schema struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
		if err := json.Unmarshal(def.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		var ignore struct {
			Type    string
			Default bool
		}
		if err := json.Unmarshal(schema.Properties["respect_gitignore"], &ignore); err != nil {
			t.Fatal(err)
		}
		if !def.ReadOnly || !slices.Equal(schema.Required, []string{"pattern"}) || ignore.Type != "boolean" || !ignore.Default {
			t.Fatalf("%s tool schema = %s, readonly = %t", name, def.Schema, def.ReadOnly)
		}
	}

	writeSearchFixture(t, workspace, "one.txt", "text")
	result, got := executeSearch(t, reg, workspace, "glob", `{"pattern":"absent"}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{ScannedFiles: 1}))
	const want = `{"matches":null,"truncated":false,"truncation_reasons":[],"scanned_files":1,"scan_limit_reached":false,"file_size_limit_reached":false,"skipped_ignored":0,"skipped_non_regular":0,"skipped_unreadable":0,"skipped_oversized":0,"skipped_non_text":0,"ignore_errors":0}`
	if result.Text != want {
		t.Fatalf("empty report = %s", result.Text)
	}
}

func TestSearchPathRejectionAndCancellation(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	writeSearchFixture(t, workspace, ".gitignore", "/skipped/\n")
	writeSearchFixture(t, workspace, "skipped/.gitignore", "[malformed\n")
	writeSearchFixture(t, workspace, "sub/ok.txt", "needle")
	writeSearchFixture(t, outside, "outside.txt", "needle")
	reg := New()
	for _, path := range []string{outside, filepath.Join(outside, "outside.txt")} {
		args, _ := json.Marshal(map[string]string{"pattern": "needle", "path": path})
		_, got := executeSearch(t, reg, workspace, "grep", string(args))
		checkSearchReport(t, got, completeSearchReport(searchReport{ScannedFiles: 1, Matches: []string{filepath.Join(outside, "outside.txt") + ":1:needle"}}))
		if _, err := reg.Execute(t.Context(), Env{Workspace: workspace, ReadOnly: true}, "grep", args); !errors.Is(err, driver.ApprovalUnavailable) {
			t.Fatalf("outside plan search %q: %v", path, err)
		}
	}
	for _, path := range []string{"../outside.txt", "sub/../../outside.txt", ".git/../../escape"} {
		args, err := json.Marshal(map[string]string{"pattern": "**", "path": path})
		if err != nil {
			t.Fatal(err)
		}
		assertSearchError(t, reg, workspace, "glob", string(args), "outside the workspace")
	}
	if runtime.GOOS == "windows" {
		otherDrive := "Z:"
		if strings.EqualFold(filepath.VolumeName(workspace), otherDrive) {
			otherDrive = "C:"
		}
		for _, path := range []string{otherDrive + "other.txt", "/sub/ok.txt"} {
			args, err := json.Marshal(map[string]string{"pattern": "**", "path": path})
			if err != nil {
				t.Fatal(err)
			}
			assertSearchError(t, reg, workspace, "glob", string(args), "outside the workspace")
		}
	}
	assertSearchError(t, reg, workspace, "glob", `{"pattern":"**","path":"missing"}`, "search path")
	assertSearchError(t, reg, workspace, "glob", `{"pattern":"**","path":"sub/ok.txt/child"}`, "is not a directory")
	absolute := filepath.Join(outside, "outside.txt", "child")
	assertSearchError(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"**","path":%q}`, absolute), "is not a directory")
	missing := filepath.Join(outside, "missing", "child")
	missingArgs := json.RawMessage(fmt.Sprintf(`{"pattern":"**","path":%q}`, missing))
	if _, err := reg.Execute(t.Context(), Env{Workspace: workspace}, "glob", missingArgs); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing search parent: %v", err)
	}
	for _, env := range []Env{{Workspace: workspace, ReadOnly: true}, isolatedSearchEnv(t, workspace)} {
		args := json.RawMessage(`{"pattern":"needle","path":"sub/ok.txt/child"}`)
		if out, err := reg.Execute(t.Context(), env, "grep", args); err == nil || !strings.Contains(err.Error(), "is not a directory") || out != (Result{}) {
			t.Fatalf("search with plan=%t isolated=%t: %+v, %v", env.ReadOnly, env.Worktree != nil, out, err)
		}
	}
	_, got := executeSearch(t, reg, workspace, "glob", `{"pattern":"ok.?xt","path":"sub/../sub"}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{Matches: searchPaths(workspace, "sub/ok.txt"), ScannedFiles: 1}))
	_, got = executeSearch(t, reg, workspace, "glob", `{"pattern":"ok.?xt","path":"skipped/../sub"}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{Matches: searchPaths(workspace, "sub/ok.txt"), ScannedFiles: 1}))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env := Env{Workspace: workspace}
	args := json.RawMessage(`{"pattern":"needle"}`)
	if result, err := reg.Execute(ctx, env, "grep", args); !errors.Is(err, context.Canceled) || result != (Result{}) {
		t.Fatalf("canceled grep = %+v, %v", result, err)
	}
	reg.Timeout = 0
	if result, err := reg.Execute(context.Background(), env, "grep", args); !errors.Is(err, context.DeadlineExceeded) || result != (Result{}) {
		t.Fatalf("expired grep = %+v, %v", result, err)
	}
}

func TestSearchPathParentTraversal(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, "sub/other.txt", "needle\n")
	writeSearchFixture(t, workspace, "visible.txt", "needle\n")
	_, got := executeSearch(t, New(), workspace, "glob", `{"pattern":".","path":"sub/../visible.txt"}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{
		Matches: searchPaths(workspace, "visible.txt"), ScannedFiles: 1,
	}))
}

func TestSearchPrunedPathValidation(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, ".gitignore", "a.tmp\n/ignored/\n")
	writeSearchFixture(t, workspace, "a.tmp", "needle\n")
	writeSearchFixture(t, workspace, ".cache/local.txt", "needle\n")
	writeSearchFixture(t, workspace, "ignored/.gitignore", "[malformed\n")
	writeSearchFixture(t, workspace, "ignored/kept.txt", "needle\n")
	reg := New()
	for _, respect := range []bool{true, false} {
		for _, test := range []struct{ path, message string }{
			{".cache/missing.txt", "missing.txt"},
			{"ignored/missing.txt", "missing.txt"},
			{"a.tmp/child", "is not a directory"},
			{".cache/local.txt/child", "is not a directory"},
		} {
			args := fmt.Sprintf(`{"pattern":"**","path":%q,"respect_gitignore":%t}`, test.path, respect)
			assertSearchError(t, reg, workspace, "glob", args, test.message)
		}
		args := fmt.Sprintf(`{"pattern":".","path":"ignored/kept.txt","respect_gitignore":%t}`, respect)
		_, got := executeSearch(t, reg, workspace, "glob", args)
		want := searchReport{SkippedIgnored: 1}
		if !respect {
			want = searchReport{Matches: searchPaths(workspace, "ignored/kept.txt"), ScannedFiles: 1}
		}
		checkSearchReport(t, got, completeSearchReport(want))
	}

	t.Run("unreadable ancestor", func(t *testing.T) {
		if !denySearchRead(t, filepath.Join(workspace, ".cache")) {
			t.Skip("current account can read the restricted directory")
		}
		args := json.RawMessage(`{"pattern":"**","path":".cache/local.txt"}`)
		result, err := reg.Execute(context.Background(), Env{Workspace: workspace, ReadOnly: true}, "glob", args)
		if err != nil {
			if result != (Result{}) || !strings.Contains(err.Error(), ".cache") {
				t.Fatalf("restricted explicit path = %+v, %v", result, err)
			}
			return
		}
		var got searchReport
		if err := json.Unmarshal([]byte(result.Text), &got); err != nil || result.Failed {
			t.Fatalf("restricted explicit path = %+v, decode error = %v", result, err)
		}
		checkSearchReport(t, got, completeSearchReport(searchReport{SkippedUnreadable: 1}))
	})
}

func TestSearchPathDirectoryConstraint(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, ".gitignore", "a.tmp\n")
	writeSearchFixture(t, workspace, "f", "needle\n")
	writeSearchFixture(t, workspace, "a.tmp", "needle\n")
	reg := New()
	separators := []string{"/"}
	if runtime.GOOS == "windows" {
		separators = append(separators, `\`)
	}
	for _, separator := range separators {
		for _, file := range []string{"f", "a.tmp"} {
			for _, last := range []string{"", ".", ".."} {
				args := fmt.Sprintf(`{"pattern":"**","path":%q}`, file+separator+last)
				assertSearchError(t, reg, workspace, "glob", args, "is not a directory")
			}
		}
	}
}

func TestSearchPathPartsAbsolutePrefix(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "Work", "Repo")
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	checkPrefix := func(path string) {
		t.Helper()
		start, err := searchPathParts(workspace, info, path+"/sub/../dir/.")
		if err != nil || !slices.Equal(start.parts, []string{"sub", "..", "dir"}) ||
			!slices.Equal(start.route, []int{2}) || !start.mustBeDir {
			t.Fatalf("searchPathParts(%q) = %+v, %v", path, start, err)
		}
	}
	checkOutside := func(info os.FileInfo, path string) {
		t.Helper()
		if _, err := searchPathParts(workspace, info, path); err == nil || !strings.Contains(err.Error(), "outside the workspace") {
			t.Fatalf("searchPathParts(%q) error = %v", path, err)
		}
	}
	checkPrefix(workspace)
	for _, path := range []string{parent, workspace + "-sibling/found.txt", workspace + "/../outside.txt"} {
		checkOutside(info, path)
	}

	alias := filepath.Join(parent, "WORK", "repo")
	otherInfo, err := os.Stat(alias)
	if errors.Is(err, os.ErrNotExist) {
		// The same folded spelling can be a different directory on this volume.
		writeSearchFixture(t, alias, "found.txt", "other\n")
		checkOutside(info, alias)
		if runtime.GOOS != "windows" {
			link := filepath.Join(parent, "work")
			if err := os.Symlink("Work", link); err != nil {
				t.Fatal(err)
			}
			checkOutside(info, filepath.Join(link, "Repo", "found.txt"))
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(info, otherInfo) {
			t.Fatal("case variant did not resolve to the workspace")
		}
		checkPrefix(alias)
		parentInfo, err := os.Stat(parent)
		if err != nil {
			t.Fatal(err)
		}
		checkOutside(parentInfo, alias)
	}
}

func TestSearchAbsoluteWorkspaceCaseAlias(t *testing.T) {
	parent := t.TempDir()
	workspace, alias := filepath.Join(parent, "Repo"), filepath.Join(parent, "repo")
	writeSearchFixture(t, workspace, "Sub/found.txt", "needle\n")
	if _, err := os.Stat(alias); errors.Is(err, os.ErrNotExist) {
		t.Skip("requires a case-insensitive filesystem")
	} else if err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]string{"pattern": ".", "path": filepath.Join(alias, "SUB", "found.txt")})
	if err != nil {
		t.Fatal(err)
	}
	_, got := executeSearch(t, New(), workspace, "glob", string(args))
	checkSearchReport(t, got, completeSearchReport(searchReport{
		Matches: searchPaths(workspace, "Sub/found.txt"), ScannedFiles: 1,
	}))
}

func TestSameSearchWorkspacePrefixDirectoryIdentity(t *testing.T) {
	parent := t.TempDir()
	long := filepath.Join(parent, "Long Workspace Directory")
	workspace := filepath.Join(long, "Repo")
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	info, err := os.Stat(workspace)
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "LONGWO~1")
	volume := filepath.VolumeName(workspace)
	workspaceParts := splitSearchPath(workspace[len(volume):])
	prefix := splitSearchPath(filepath.Join(alias, "Repo")[len(volume):])
	for _, test := range []struct {
		name, ancestor, last string
		want                 bool
	}{
		{"alias", long, workspace, true},
		{"different ancestor", parent, workspace, false},
		{"different root", long, parent, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			lstat := func(path string) (fs.FileInfo, error) {
				switch path {
				case alias:
					return os.Lstat(test.ancestor)
				case filepath.Join(alias, "Repo"):
					return os.Lstat(test.last)
				default:
					t.Fatalf("unexpected prefix lookup %q", path)
					return nil, fs.ErrNotExist
				}
			}
			if got := sameSearchWorkspacePrefix(info, volume, volume, workspaceParts, prefix, lstat); got != test.want {
				t.Fatalf("sameSearchWorkspacePrefix = %t, want %t", got, test.want)
			}
		})
	}
}

func TestSearchWorkspaceRootPruneUsesEntryName(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "node_modules")
	writeSearchFixture(t, workspace, ".gitignore", "\x00")
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	reg := New()
	for _, name := range []string{"node_modules", "NODE_MODULES"} {
		t.Run(name, func(t *testing.T) {
			root := filepath.Join(parent, name)
			if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
				t.Skip("requires a case-insensitive filesystem")
			} else if err != nil {
				t.Fatal(err)
			}
			_, got := executeSearch(t, reg, root, "glob", `{"pattern":"**"}`)
			checkSearchReport(t, got, completeSearchReport(searchReport{SkippedIgnored: 1}))
			_, got = executeSearch(t, reg, root, "glob", `{"pattern":"**","path":"."}`)
			checkSearchReport(t, got, completeSearchReport(searchReport{Matches: searchPaths(root, ".gitignore", "found.txt"), ScannedFiles: 2, IgnoreErrors: 1}))
			assertSearchError(t, reg, root, "glob", `{"pattern":"**","path":"missing.txt"}`, "missing.txt")
			assertSearchError(t, reg, root, "glob", `{"pattern":"**","path":"found.txt/"}`, "is not a directory")
		})
	}
}

func TestSearchWorkspaceRootPruneWithoutParentListing(t *testing.T) {
	parent := t.TempDir()
	workspace := filepath.Join(parent, "node_modules")
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}

	// Simulate a case-insensitive alias with the opened directory's real identity.
	alias := filepath.Join(parent, "NODE_MODULES")
	pruned := searchWorkspacePruned(alias, info, func(path string) ([]os.DirEntry, error) {
		if path != parent {
			t.Fatalf("unexpected directory listing %q", path)
		}
		return nil, fs.ErrPermission
	})
	if !pruned {
		t.Fatal("workspace alias was not pruned")
	}
	scan := workspaceSearch{root: root}
	if err := scan.start(t.Context(), searchPath{}, pruned); err != nil {
		t.Fatal(err)
	}
	checkSearchReport(t, scan.report, searchReport{SkippedIgnored: 1})
	missing, err := searchPathParts(alias, info, "missing.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := scan.start(t.Context(), missing, pruned); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("explicit missing path under pruned workspace: %v", err)
	}
}

type cancelOnSearchScan struct {
	context.Context
	cancel context.CancelFunc
}

func (ctx cancelOnSearchScan) Err() error {
	// Cancel at the scanner's first line check after it has read the file.
	var pcs [8]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, ".(*workspaceSearch).scanFile") {
			ctx.cancel()
			break
		}
		if !more {
			break
		}
	}
	return ctx.Context.Err()
}

func TestSearchCancellationDuringScan(t *testing.T) {
	workspace := t.TempDir()
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	reg := New()
	tool := reg.tools["grep"]
	handler := tool.Handler
	tool.Handler = func(ctx context.Context, env Env, args json.RawMessage) (any, error) {
		return handler(cancelOnSearchScan{ctx, cancel}, env, args)
	}
	reg.tools["grep"] = tool
	result, err := reg.Execute(ctx, Env{Workspace: workspace, ReadOnly: true}, "grep", json.RawMessage(`{"pattern":"needle"}`))
	if !errors.Is(err, context.Canceled) || result != (Result{}) {
		t.Fatalf("canceling grep during scanning = %+v, %v", result, err)
	}
}

func TestSearchSymlinks(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	writeSearchFixture(t, workspace, "found.txt", "needle\n")
	writeSearchFixture(t, workspace, "nested/other.txt", "needle\n")
	writeSearchFixture(t, outside, "secret.txt", "needle\n")
	writeSearchFixture(t, outside, ".gitignore", "*.txt\n")
	for _, link := range []struct{ name, target string }{
		{"loop", "."},
		{"outside.txt", filepath.Join(outside, "secret.txt")},
		{"nested/.gitignore", filepath.Join(outside, ".gitignore")},
	} {
		if err := os.Symlink(link.target, filepath.Join(workspace, filepath.FromSlash(link.name))); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("creating symbolic links requires privileges: %v", err)
			}
			t.Fatal(err)
		}
	}
	reg := New()
	_, got := executeSearch(t, reg, workspace, "grep", `{"pattern":"needle"}`)
	want := completeSearchReport(searchReport{
		Matches:      []string{filepath.Join(workspace, "found.txt") + ":1:needle", filepath.Join(workspace, "nested", "other.txt") + ":1:needle"},
		ScannedFiles: 2, SkippedNonRegular: 3, IgnoreErrors: 1,
	})
	checkSearchReport(t, got, want)
	_, got = executeSearch(t, reg, workspace, "grep", `{"pattern":"needle","respect_gitignore":false}`)
	want.IgnoreErrors = 0
	checkSearchReport(t, got, want)
	for _, path := range []string{"outside.txt", "nested/.gitignore"} {
		assertSearchError(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"**","path":%q}`, path), "permission denied")
	}
	checkSearchDirectoryLinks(t, workspace, outside, func(t *testing.T, link, target string) {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	})
}

func checkSearchDirectoryLinks(t *testing.T, workspace, outside string, makeLink func(*testing.T, string, string)) {
	t.Helper()
	reg := New()
	for _, tc := range []struct{ path, want string }{
		{"loop", "loop/found.txt"},
		{"loop/found.txt", "loop/found.txt"},
		{"loop/../found.txt", "found.txt"},
	} {
		_, result := executeSearch(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"**/found.txt","path":%q}`, tc.path))
		if !slices.Equal(result.Matches, searchPaths(workspace, tc.want)) {
			t.Errorf("explicit directory link %s: %+v", tc.path, result)
		}
	}
	writeSearchFixture(t, workspace, ".gitignore", "/ignored/\n")
	for _, dir := range []string{".cache", "ignored"} {
		writeSearchFixture(t, workspace, dir+"/kept.txt", "needle\n")
		makeLink(t, filepath.Join(workspace, dir, "link"), outside)
		_, got := executeSearch(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"**","path":%q}`, dir+"/link/secret.txt"))
		checkSearchReport(t, got, completeSearchReport(searchReport{Matches: searchPaths(workspace, dir+"/link/secret.txt"), ScannedFiles: 1}))
		path := dir + "/link/../kept.txt"
		assertSearchError(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"**","path":%q}`, path), "permission denied")
	}
	// Selecting the directory still loads its own ignore file.
	_, got := executeSearch(t, reg, workspace, "glob", `{"pattern":"*.txt","path":".cache/link"}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{ScannedFiles: 1, SkippedIgnored: 1}))

	// Trailing directory constraints still reject external regular files.
	separators := []string{"/"}
	if runtime.GOOS == "windows" {
		separators = append(separators, `\`)
	}
	for _, sep := range separators {
		for _, suffix := range []string{"", "."} {
			assertSearchError(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"*.txt","path":%q}`, ".cache/link/secret.txt"+sep+suffix), "is not a directory")
			assertSearchError(t, reg, workspace, "glob", fmt.Sprintf(`{"pattern":"*.txt","path":%q}`, filepath.Join(outside, "secret.txt")+sep+suffix), "is not a directory")
		}
	}

	// An external alias pointing back into the workspace keeps workspace ignore rules.
	writeSearchFixture(t, workspace, "aliased/.gitignore", "*.txt\n")
	writeSearchFixture(t, workspace, "aliased/hidden.txt", "needle\n")
	alias := filepath.Join(t.TempDir(), "workspace-alias")
	makeLink(t, alias, workspace)
	aliasedFile := filepath.Join(alias, "aliased", "hidden.txt")
	_, got = executeSearch(t, reg, workspace, "grep", fmt.Sprintf(`{"pattern":"needle","path":%q}`, aliasedFile))
	checkSearchReport(t, got, completeSearchReport(searchReport{SkippedIgnored: 1}))
	_, got = executeSearch(t, reg, workspace, "grep", fmt.Sprintf(`{"pattern":"needle","path":%q,"respect_gitignore":false}`, aliasedFile))
	checkSearchReport(t, got, completeSearchReport(searchReport{Matches: []string{aliasedFile + ":1:needle"}, ScannedFiles: 1}))

	writeSearchFixture(t, workspace, ".git/objects/hidden.txt", "needle\n")
	makeLink(t, filepath.Join(workspace, "objects"), filepath.Join(workspace, ".git", "objects"))
	_, got = executeSearch(t, reg, workspace, "glob", `{"pattern":"*.txt","path":"objects/hidden.txt","respect_gitignore":false}`)
	checkSearchReport(t, got, completeSearchReport(searchReport{SkippedIgnored: 1}))

	isolated := isolatedSearchEnv(t, workspace)
	for _, path := range []string{"objects/hidden.txt", ".cache/link/secret.txt", "ignored/link/secret.txt"} {
		args := json.RawMessage(fmt.Sprintf(`{"pattern":"**","path":%q,"respect_gitignore":false}`, path))
		if out, err := reg.Execute(t.Context(), isolated, "glob", args); err == nil || out != (Result{}) {
			t.Fatalf("isolated search accepted %q: %+v, %v", path, out, err)
		}
	}
}
