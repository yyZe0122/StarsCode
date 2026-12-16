package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

func TestTreeCommitPreflightHelper(t *testing.T) {
	config := os.Getenv("STARSCODE_TEST_TREE_PREFLIGHT")
	if config == "" {
		return
	}
	log := openTestTreeLog(t, config)
	dir := filepath.Join(log.dir, testTreeID)
	err := log.withTreeCommitLock(t.Context(), dir, nil, func() error {
		// Hold the same attribute handle as isSingleLinkRegularFile across
		// the parent's append, even allowing FILE_SHARE_DELETE.
		name, err := windowsPath(filepath.Join(dir, treeCommitName))
		if err != nil {
			return err
		}
		h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, treeInputShare, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(h)
		fmt.Fprintln(os.Stdout, "locked")
		_, err = io.Copy(io.Discard, os.Stdin)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func treeLockHandle(t *testing.T, dir string) *os.File {
	t.Helper()
	file, err := openIOLock(filepath.Join(dir, ioLockName), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	return file
}

func probeTreeByte(t *testing.T, file *os.File, offset uint32, exclusive bool, want error) {
	t.Helper()
	err := tryLockByte(file, offset, exclusive)
	if !errors.Is(err, want) {
		t.Errorf("byte %d exclusive=%t: got %v, want %v", offset, exclusive, err, want)
	}
	if err == nil {
		if err := unlockFileByte(file, offset); err != nil {
			t.Error(err)
		}
	}
}

func TestTreeCommitWaitsForPreflightProcess(t *testing.T) {
	config := t.TempDir()
	log := openTestTreeLog(t, config)
	appendTestTree(t, log, testTreeID, 0, "null")
	dir := filepath.Join(log.dir, testTreeID)
	probe := treeLockHandle(t, dir)
	release := startLockProcess(t, "TestTreeCommitPreflightHelper", "STARSCODE_TEST_TREE_PREFLIGHT="+config)
	probeTreeByte(t, probe, 1, true, ErrBusy)
	assertTreePayloads(t, openTestTreeLog(t, config), testTreeID, 0, "null")

	synctest.Test(t, func(t *testing.T) {
		calls, synced := 0, false
		log.replaceCommit = func(from, to string) error {
			calls++
			probeTreeByte(t, probe, 0, false, ErrBusy)
			probeTreeByte(t, probe, 1, false, ErrBusy)
			return replaceTreeCommit(from, to)
		}
		log.syncDirectory = func(path string) error {
			if path == dir {
				synced = true
				probeTreeByte(t, probe, 0, false, ErrBusy)
				probeTreeByte(t, probe, 1, true, nil)
			}
			return syncDir(path)
		}
		done := make(chan testTreeAppendResult, 1)
		go func() {
			seq, err := log.Append(t.Context(), testTreeID, 1, "example", []byte("true"))
			done <- testTreeAppendResult{seq, err}
		}()
		synctest.Wait()
		if len(done) != 0 || calls != 0 {
			t.Fatalf("append passed preflight holder: finished=%d replacements=%d", len(done), calls)
		}
		probeTreeByte(t, probe, 0, false, ErrBusy)
		staged, err := filepath.Glob(filepath.Join(dir, ".commit-*"))
		if err != nil || len(staged) != 1 {
			t.Fatalf("writer did not reach publication: %v, %v", staged, err)
		}
		head, err := decodeTreeHead(readTestFile(t, staged[0]))
		if err != nil || head.Seq != 2 || head.End != int64(len(readTestFile(t, filepath.Join(dir, logName)))) {
			t.Fatalf("staged head = %+v, %v", head, err)
		}
		release()
		if result := <-done; result.seq != 2 || result.err != nil || calls != 1 || !synced {
			t.Fatalf("append = %+v, replacements=%d synced=%t", result, calls, synced)
		}
	})
	probeTreeByte(t, probe, 0, true, nil)
	probeTreeByte(t, probe, 1, true, nil)
	assertTreePayloads(t, openTestTreeLog(t, config), testTreeID, 0, "null", "true")
}

func TestTreeCommitPreflightEntries(t *testing.T) {
	log := openTestTreeLog(t, t.TempDir())
	appendTestTree(t, log, testTreeID, 0, "null")
	dir := filepath.Join(log.dir, testTreeID)
	before := readTreeTestFiles(t, dir)
	holder := treeLockHandle(t, dir)
	if err := tryLockByte(holder, 1, true); err != nil {
		t.Fatal(err)
	}
	probeTreeByte(t, treeLockHandle(t, dir), 0, true, nil)
	log.lockTimeout = 100 * time.Millisecond
	for _, tc := range []struct {
		name string
		call func(context.Context) error
		want error
	}{
		{"history", func(ctx context.Context) error {
			_, err := log.FirstEvent(ctx, testTreeID)
			return err
		}, context.DeadlineExceeded},
		{"scan", func(ctx context.Context) error {
			partial, err := log.ScanTreeHeads(ctx, func(string, TreeEvent) (bool, error) { return true, nil }, func(TreeSummary, int64) {})
			if partial {
				return errors.New("lock wait reported as corruption")
			}
			return err
		}, context.DeadlineExceeded},
		{"artifact", func(ctx context.Context) error {
			ref := TreeArtifactRef{TreeID: testTreeID, NodeID: "draft", PortID: "doc", AttemptNo: 1, SHA256: treeInputDigest(nil)}
			return log.WriteTreeArtifact(ctx, ref, "")
		}, errTreeArtifact},
		{"delete", func(ctx context.Context) error {
			moved, err := log.StageTreeDelete(ctx, "work", testTreeID, 1, nil, nil)
			if moved {
				return errors.New("tree moved during marker replacement")
			}
			return err
		}, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				for _, caller := range []time.Duration{40 * time.Millisecond, time.Second} {
					ctx, cancel := context.WithTimeout(t.Context(), caller)
					start := time.Now()
					err := tc.call(ctx)
					cancel()
					if !errors.Is(err, tc.want) || time.Since(start) != min(log.lockTimeout, caller) {
						t.Fatalf("caller deadline %v: got %v after %v", caller, err, time.Since(start))
					}
				}
			})
		})
	}
	if err := unlockFileByte(holder, 1); err != nil {
		t.Fatal(err)
	}
	assertTreeFilesUnchanged(t, dir, before)
	assertTreePayloads(t, log, testTreeID, 0, "null")
}

func TestTreeArtifactRejectsJunctionBeforeMarkerLock(t *testing.T) {
	external := openTestTreeLog(t, t.TempDir())
	appendTestTree(t, external, testTreeID, 0, "null")
	dir := filepath.Join(external.dir, testTreeID)
	before := readTreeTestFiles(t, dir)
	holder := treeLockHandle(t, dir)
	if err := tryLockByte(holder, 1, true); err != nil {
		t.Fatal(err)
	}
	log := openTestTreeLog(t, t.TempDir())
	if err := os.MkdirAll(filepath.Dir(log.dir), 0o700); err != nil {
		t.Fatal(err)
	}
	linkTreeInputDir(t, external.dir, log.dir)
	synctest.Test(t, func(t *testing.T) {
		ref := TreeArtifactRef{TreeID: testTreeID, NodeID: "draft", PortID: "doc", AttemptNo: 1, SHA256: treeInputDigest(nil)}
		start := time.Now()
		err := log.WriteTreeArtifact(t.Context(), ref, "")
		if !errors.Is(err, errTreeArtifact) || time.Since(start) != 0 {
			t.Fatalf("expected rejection before waiting on the external lock, got %v after %v", err, time.Since(start))
		}
	})
	if err := unlockFileByte(holder, 1); err != nil {
		t.Fatal(err)
	}
	assertTreeFilesUnchanged(t, dir, before)
}

func TestTreeCommitReaderLockOrder(t *testing.T) {
	log := openTestTreeLog(t, t.TempDir())
	appendTestTree(t, log, testTreeID, 0, "null")
	dir := filepath.Join(log.dir, testTreeID)
	holder, probe := treeLockHandle(t, dir), treeLockHandle(t, dir)
	for _, offset := range []uint32{0, 1} {
		if err := tryLockByte(holder, offset, true); err != nil {
			t.Fatal(err)
		}
		if offset == 1 {
			// An unsafe marker must not even be inspected before locking.
			if err := os.Link(filepath.Join(dir, treeCommitName), filepath.Join(t.TempDir(), "link")); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			done := make(chan error, 1)
			go func() {
				_, err := log.FirstEvent(ctx, testTreeID)
				done <- err
			}()
			synctest.Wait()
			// A preflight never holds byte 0. A reader waiting on byte 0
			// must already have dropped byte 1 so a writer can publish.
			probeTreeByte(t, probe, 1-offset, true, nil)
			cause := errors.New("stop reader")
			cancel(cause)
			if err := <-done; !errors.Is(err, cause) {
				t.Fatalf("waiting on byte %d: %v", offset, err)
			}
		})
		if err := unlockFileByte(holder, offset); err != nil {
			t.Fatal(err)
		}
		probeTreeByte(t, probe, offset, true, nil)
	}
	requireLinkedHistoryRejected(t, log)
}

func TestTreeCommitFailureBeforePublication(t *testing.T) {
	for _, mode := range []string{"cancel", "cancel-busy", "deadline", "timeout", "replace"} {
		t.Run(mode, func(t *testing.T) {
			config := t.TempDir()
			log := openTestTreeLog(t, config)
			appendTestTree(t, log, testTreeID, 0, "null")
			dir := filepath.Join(log.dir, testTreeID)
			before := readTreeTestFiles(t, dir)
			old := log.fileIndex(testTreeID).head
			calls := 0
			log.replaceCommit = func(from, to string) error {
				if filepath.Dir(to) == dir {
					calls++
				}
				return replaceTreeCommit(from, to)
			}
			if mode == "replace" {
				// An unrelated handle denies delete sharing. The OS must
				// reject the real move even though both locks are available.
				path := filepath.Join(dir, treeCommitName)
				marker, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				seq, err := log.Append(t.Context(), testTreeID, 1, "example", []byte("true"))
				if closeErr := marker.Close(); closeErr != nil {
					t.Fatal(closeErr)
				}
				var move *os.LinkError
				if seq != 0 || !errors.As(err, &move) || move.New != path || errors.Is(err, ErrTreeCommitUnknown) || calls != 1 {
					t.Fatalf("real replacement failure: seq=%d err=%v calls=%d", seq, err, calls)
				}
			} else {
				holder := treeLockHandle(t, dir)
				if err := tryLockByte(holder, 1, false); err != nil {
					t.Fatal(err)
				}
				synctest.Test(t, func(t *testing.T) {
					log.lockTimeout = 100 * time.Millisecond
					caller := time.Second
					if mode == "deadline" {
						caller = 40 * time.Millisecond
					}
					ctx, stop := context.WithTimeout(t.Context(), caller)
					defer stop()
					ctx, cancel := context.WithCancelCause(ctx)
					defer cancel(nil)
					done := make(chan testTreeAppendResult, 1)
					start := time.Now()
					go func() {
						seq, err := log.Append(ctx, testTreeID, 1, "example", []byte("true"))
						done <- testTreeAppendResult{seq, err}
					}()
					synctest.Wait()
					want, elapsed := context.DeadlineExceeded, min(log.lockTimeout, caller)
					if mode == "cancel" || mode == "cancel-busy" {
						appendTestTree(t, log, otherTestTreeID, 0, "null")
						appendTestTree(t, log, otherTestTreeID, 1, "true")
						want, elapsed = errors.New("stop writer"), 0
						if mode == "cancel-busy" {
							want = fmt.Errorf("stop writer: %w", ErrBusy)
						}
						cancel(want)
					}
					result := <-done
					if result.seq != 0 || !errors.Is(result.err, want) || time.Since(start) != elapsed || calls != 0 {
						t.Fatalf("writer = %+v after %v, calls=%d", result, time.Since(start), calls)
					}
				})
				if err := unlockFileByte(holder, 1); err != nil {
					t.Fatal(err)
				}
			}
			dirty := readTreeTestFiles(t, dir)
			if log.fileIndex(testTreeID).head != old || len(dirty) != 3 ||
				!bytes.Equal(before[treeCommitName], dirty[treeCommitName]) || !bytes.HasPrefix(dirty[logName], before[logName]) {
				t.Fatal("failed publication changed the committed prefix, marker, index or files")
			}
			if tail, err := decodeTreeEvent(dirty[logName][old.End:], 2); err != nil || string(tail.Payload) != "true" {
				t.Fatalf("expected a valid uncommitted line: %v", err)
			}
			reopened := openTestTreeLog(t, config)
			assertTreePayloads(t, reopened, testTreeID, 0, "null")
			assertTreeFilesUnchanged(t, dir, dirty)
			appendTestTree(t, reopened, testTreeID, 1, "false")
			if seq, err := log.Append(t.Context(), testTreeID, 1, "example", []byte("true")); seq != 0 || !errors.Is(err, ErrTreeSeqConflict) {
				t.Fatalf("duplicate retry = %d, %v", seq, err)
			}
			assertTreePayloads(t, log, testTreeID, 0, "null", "false")
		})
	}
}
