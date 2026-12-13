package diagnostics

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mustLogFiles(t *testing.T, config string) *logFiles {
	t.Helper()
	files, err := openLogFiles(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := files.Close(); err != nil {
			t.Error(err)
		}
	})
	return files
}

func rejectLogFiles(t *testing.T, config string) {
	t.Helper()
	files, err := openLogFiles(config)
	if files != nil {
		_ = files.Close()
	}
	if files != nil || err != errLogFiles {
		t.Fatalf("openLogFiles accepted unsafe target or exposed a system error: %v", err)
	}
}

func mustSegment(t *testing.T, files *logFiles, first int64, mode segmentMode) *os.File {
	t.Helper()
	file, err := files.openSegment(first, mode)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func rejectSegment(t *testing.T, files *logFiles, first int64, modes ...segmentMode) {
	t.Helper()
	for _, mode := range modes {
		file, err := files.openSegment(first, mode)
		if file != nil {
			_ = file.Close()
		}
		if file != nil || err != errLogFiles {
			t.Fatalf("openSegment(%d, %d) accepted unsafe target or exposed a system error: %v", first, mode, err)
		}
	}
}

func TestLogFilesLockAndIsolation(t *testing.T) {
	root := t.TempDir()
	files := mustLogFiles(t, root)
	busy := make(chan error, 1)
	go func() {
		other, err := openLogFiles(root)
		if other != nil {
			_ = other.Close()
		}
		busy <- err
	}()
	select {
	case err := <-busy:
		if err != errLogFiles {
			t.Fatalf("second writer error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("second writer waited on writer.lock")
	}
	other := mustLogFiles(t, t.TempDir())
	one := mustSegment(t, files, 1, segmentCreate)
	if _, err := one.WriteString("first\n"); err != nil {
		t.Fatal(err)
	}
	rejectSegment(t, other, 1, segmentRead, segmentAppend)
	two := mustSegment(t, other, 1, segmentCreate)
	if _, err := two.WriteString("second\n"); err != nil {
		t.Fatal(err)
	}
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	if err := files.Close(); err != nil {
		t.Fatal(err)
	}
	rejectSegment(t, files, 2, segmentCreate)
	reopened := mustLogFiles(t, root)
	buf, err := io.ReadAll(mustSegment(t, reopened, 1, segmentRead))
	if err != nil || string(buf) != "first\n" {
		t.Fatalf("wrong root after reopen: %q, %v", buf, err)
	}
}

func TestLogFilesSegmentAccess(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "platform", "v2")
	if err := os.MkdirAll(parent, 0o755); err != nil {
		t.Fatal(err)
	}
	before := logTestPermissions(t, parent)
	files := mustLogFiles(t, root)
	if files.dir != filepath.Join(parent, "logs") || logTestPermissions(t, parent) != before {
		t.Fatal("wrong log directory or changed permissions on the shared parent")
	}
	checkPrivateLog(t, files.dir, true)
	checkPrivateLog(t, filepath.Join(files.dir, "writer.lock"), false)
	rejectSegment(t, files, 0, segmentCreate)
	rejectSegment(t, files, -1, segmentCreate)
	rejectSegment(t, files, 23, segmentRead, segmentAppend)
	file := mustSegment(t, files, 23, segmentCreate)
	checkPrivateLog(t, filepath.Join(files.dir, "diag-23.jsonl"), false)
	if _, err := file.WriteString("one\n"); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	rejectSegment(t, files, 23, segmentCreate, segmentMode(os.O_TRUNC))
	active := mustSegment(t, files, 23, segmentAppend)
	if _, err := active.WriteString("two\npartial"); err != nil {
		t.Fatal(err)
	}
	const end = int64(len("one\ntwo\n"))
	if err := active.Truncate(end); err != nil {
		t.Fatal(err)
	}
	if _, err := active.Seek(0, io.SeekEnd); err != nil {
		t.Fatal(err)
	}
	if _, err := active.WriteString("three\n"); err != nil {
		t.Fatal(err)
	}
	reader := mustSegment(t, files, 23, segmentRead)
	if _, err := reader.WriteString("bad"); err == nil {
		t.Fatal("reader could write")
	}
	if buf, err := io.ReadAll(reader); err != nil || string(buf) != "one\ntwo\nthree\n" {
		t.Fatalf("recovered bytes = %q, %v", buf, err)
	}
}

func TestLogFilesRejectDirectoryTargets(t *testing.T) {
	rejectLogFiles(t, "")
	rejectLogFiles(t, filepath.Join(t.TempDir(), "missing-config"))
	parts := []string{"config", "platform", "v2", "logs"}
	for i, name := range parts {
		for _, kind := range []string{"link", "file"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				base := t.TempDir()
				root := filepath.Join(base, "config")
				path := filepath.Join(base, filepath.Join(parts[:i+1]...))
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				// Even an otherwise valid private directory must not be followed.
				outside := filepath.Join(base, "outside")
				if err := mkdirLogs(outside); err != nil {
					t.Fatal(err)
				}
				if kind == "link" {
					linkLogTestDir(t, outside, path)
				} else if err := os.WriteFile(path, []byte("other"), 0o600); err != nil {
					t.Fatal(err)
				}
				rejectLogFiles(t, root)
				if got, err := os.ReadDir(outside); err != nil || len(got) != 0 {
					t.Fatalf("redirect target changed: %v, %v", got, err)
				}
			})
		}
	}
}

func TestLogFilesRejectWidePermissions(t *testing.T) {
	for _, name := range []string{"logs", "writer.lock", "diag-1.jsonl"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			files := mustLogFiles(t, root)
			path := files.dir
			if name != "logs" {
				path = filepath.Join(path, name)
			}
			if name == "diag-1.jsonl" {
				if err := mustSegment(t, files, 1, segmentCreate).Close(); err != nil {
					t.Fatal(err)
				}
			}
			if err := files.Close(); err != nil {
				t.Fatal(err)
			}
			widenLogAccess(t, path, name == "logs")
			before := logTestPermissions(t, path)
			if name == "diag-1.jsonl" {
				rejectSegment(t, mustLogFiles(t, root), 1, segmentRead, segmentAppend)
			} else {
				rejectLogFiles(t, root)
			}
			if logTestPermissions(t, path) != before {
				t.Fatal("rejection rewrote permissions")
			}
		})
	}
}

func TestLogFilesRejectFileTargets(t *testing.T) {
	for _, name := range []string{"writer.lock", "diag-1.jsonl"} {
		for _, kind := range []string{"directory", "symlink", "hardlink"} {
			t.Run(name+"/"+kind, func(t *testing.T) {
				root := t.TempDir()
				files := mustLogFiles(t, root)
				outside := mustSegment(t, files, 2, segmentCreate)
				if _, err := outside.WriteString("untouched"); err != nil {
					t.Fatal(err)
				}
				if err := outside.Close(); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(files.dir, name)
				if name == "writer.lock" {
					if err := files.Close(); err != nil {
						t.Fatal(err)
					}
					if err := os.Remove(path); err != nil {
						t.Fatal(err)
					}
				}
				switch kind {
				case "directory":
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatal(err)
					}
				case "symlink":
					linkLogTestFile(t, outside.Name(), path)
				case "hardlink":
					if err := os.Link(outside.Name(), path); err != nil {
						t.Fatal(err)
					}
				}
				if name == "writer.lock" {
					rejectLogFiles(t, root)
				} else {
					rejectSegment(t, files, 1, segmentRead, segmentAppend, segmentCreate)
				}
				if buf, err := os.ReadFile(outside.Name()); err != nil || string(buf) != "untouched" {
					t.Fatalf("target changed: %q, %v", buf, err)
				}
			})
		}
	}
}
