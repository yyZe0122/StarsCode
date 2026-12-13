package session

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestScanTreeHeadsBoundariesAndCorruption(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *TreeLog) {
		first := latestTestLine(1, testTreeStamp, "run.started", `"work"`)
		bad := []byte("damaged\n")
		seedLatestTree(t, log, otherTestTreeID, first, bad)
		match := func(_ string, event TreeEvent) (bool, error) { return matchLatestTestRoot(event) }
		unexpected := func(TreeSummary, int64) { t.Fatal("visited an unverified tree") }
		if partial, err := log.ScanTreeHeads(t.Context(), match, unexpected); partial || !errors.Is(err, ErrTreeCorrupt) {
			t.Fatalf("only damaged records: partial=%t err=%v", partial, err)
		}

		const updated = "2026-12-05T00:00:00.9Z"
		last := latestTestLine(3, updated, "driver.event", `null`)
		tail := latestTestLine(4, "9999-01-01T00:00:00Z", "driver.event", `true`)
		seedLatestTree(t, log, testTreeID, first, bad, last)
		if log.Persistent() {
			dir := filepath.Join(log.dir, testTreeID)
			writeTreeTestPath(t, filepath.Join(dir, logName), bytes.Join([][]byte{first, bad, last, tail}, nil))
			before := readTreeTestFiles(t, dir)
			t.Cleanup(func() { assertTreeFilesUnchanged(t, dir, before) })
		} else {
			value, _ := log.memory.Load(testTreeID)
			tree := value.(*memoryTree)
			tree.lines = append(tree.lines, tail)
		}
		visits := 0
		partial, err := log.ScanTreeHeads(t.Context(), match, func(row TreeSummary, head int64) {
			visits++
			if row.TreeID != testTreeID || head != 3 || row.UpdatedAt.Format(time.RFC3339Nano) != updated {
				t.Fatalf("wrong committed boundary: %+v head=%d", row, head)
			}
		})
		if err != nil || !partial || visits != 1 {
			t.Fatalf("mixed records: visits=%d partial=%t err=%v", visits, partial, err)
		}
	})
}

func TestScanTreeHeadsAppendDuringMatch(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *TreeLog) {
		first := latestTestLine(1, testTreeStamp, "run.started", `"work"`)
		seedLatestTree(t, log, testTreeID, first, treeTestLine(2, `true`))
		seedLatestTree(t, log, otherTestTreeID, treeTestLine(1, `null`), []byte("bad tail\n"))
		var next TreeEvent
		for _, want := range []int64{2, 3} {
			visits := 0
			partial, err := log.ScanTreeHeads(t.Context(), func(id string, event TreeEvent) (bool, error) {
				if id != testTreeID {
					return false, nil
				}
				if event.Seq != 1 || event.Type != "run.started" || string(event.Payload) != `"work"` {
					t.Fatalf("wrong first row: %+v", event)
				}
				if want == 2 {
					var err error
					next, err = log.AppendEvent(t.Context(), id, 2, "driver.event", []byte(`null`))
					if err != nil {
						t.Fatal(err)
					}
				}
				return true, nil
			}, func(row TreeSummary, head int64) {
				visits++
				stamp := testTreeStamp
				if want == 3 {
					stamp = next.At
				}
				if row.TreeID != testTreeID || head != want || row.UpdatedAt.Format(time.RFC3339Nano) != stamp {
					t.Fatalf("mixed snapshots: %+v head=%d want=%d at=%s", row, head, want, stamp)
				}
			})
			if err != nil || partial || visits != 1 {
				t.Fatalf("visits=%d partial=%t err=%v", visits, partial, err)
			}
		}
	})
}

func TestScanTreeHeadsReadOnly(t *testing.T) {
	config := t.TempDir()
	log := openTestTreeLog(t, config)
	scan := func() error {
		partial, err := log.ScanTreeHeads(t.Context(), func(string, TreeEvent) (bool, error) {
			t.Fatal("unexpected first row")
			return true, nil
		}, func(TreeSummary, int64) { t.Fatal("unexpected tree") })
		if partial {
			t.Fatal("empty result must not be partial")
		}
		return err
	}
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(config); err != nil || len(entries) != 0 {
		t.Fatalf("empty config changed: %v, %v", entries, err)
	}
	seedTreeWireFilesForID(t, log, ".create-pending", treeTestLine(1, `null`))
	if err := scan(); err != nil {
		t.Fatal(err)
	}
	dir, _ := seedTreeWireFiles(t, log, treeTestLine(1, `null`))
	if err := os.Remove(filepath.Join(dir, ioLockName)); err != nil {
		t.Fatal(err)
	}
	before := readTreeTestFiles(t, dir)
	if err := scan(); !errors.Is(err, ErrTreeCorrupt) {
		t.Fatalf("missing lock: %v", err)
	}
	assertTreeFilesUnchanged(t, dir, before)
}

func requireLinkedHistoryRejected(t *testing.T, log *TreeLog) {
	t.Helper()
	if _, err := log.FirstEvent(t.Context(), testTreeID); !errors.Is(err, ErrTreeCorrupt) {
		t.Errorf("linked first event: %v", err)
	}
	if _, err := log.ReadPage(t.Context(), testTreeID, 1, 1, 1); !errors.Is(err, ErrTreeCorrupt) {
		t.Errorf("linked history page: %v", err)
	}
	replay, err := log.OpenReplay(t.Context(), testTreeID, 0)
	if replay != nil {
		replay.Close()
	}
	if !errors.Is(err, ErrTreeCorrupt) {
		t.Errorf("linked replay: %v", err)
	}
}

func TestScanTreeHeadsRejectsStorageLinks(t *testing.T) {
	parts := []string{"config", "platform", "v2", "trees", testTreeID}
	for i, name := range append(parts, ioLockName, treeCommitName, logName) {
		t.Run(name, func(t *testing.T) {
			base := t.TempDir()
			log := openTestTreeLog(t, filepath.Join(base, "config"))
			dir, _ := seedTreeWireFiles(t, log, treeTestLine(1, `null`))
			path := filepath.Join(dir, name)
			if i < len(parts) {
				path = filepath.Join(base, filepath.Join(parts[:i+1]...))
			}
			target := filepath.Join(base, "outside")
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if i < len(parts) {
				linkTreeInputDir(t, target, path)
			} else {
				linkTreeInputFile(t, target, path)
			}
			requireLinkedHistoryRejected(t, log)
			partial, err := log.ScanTreeHeads(t.Context(), func(string, TreeEvent) (bool, error) {
				t.Fatal("read through a storage link")
				return true, nil
			}, func(TreeSummary, int64) { t.Fatal("visited linked tree") })
			if err == nil || partial {
				t.Fatalf("linked %s: partial=%t err=%v", name, partial, err)
			}
		})
	}
}

func TestScanTreeHeadsRejectsHardLinks(t *testing.T) {
	for _, name := range []string{ioLockName, treeCommitName, logName} {
		t.Run(name, func(t *testing.T) {
			log := openTestTreeLog(t, t.TempDir())
			dir, _ := seedTreeWireFiles(t, log, treeTestLine(1, `"outside"`))
			outside := t.TempDir()
			path, target := filepath.Join(dir, name), filepath.Join(outside, name)
			if err := os.Rename(path, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(target, path); err != nil {
				t.Fatal(err)
			}
			before := readTreeTestFiles(t, dir)
			requireLinkedHistoryRejected(t, log)
			match := func(id string, _ TreeEvent) (bool, error) {
				if id != otherTestTreeID {
					t.Error("read the first row of a hard-linked tree")
				}
				return true, nil
			}
			unexpected := func(TreeSummary, int64) { t.Error("visited a hard-linked tree") }
			if partial, err := log.ScanTreeHeads(t.Context(), match, unexpected); partial || !errors.Is(err, ErrTreeCorrupt) {
				t.Errorf("only linked tree: partial=%t err=%v", partial, err)
			}

			// Even a linked marker or log must be rejected before taking io.lock.
			healthy, _ := seedTreeWireFilesForID(t, log, otherTestTreeID, treeTestLine(1, `true`))
			healthyBefore := readTreeTestFiles(t, healthy)
			lock, err := lockIO(t.Context(), filepath.Join(dir, ioLockName), true)
			if err != nil {
				t.Fatal(err)
			}
			log.lockTimeout = 30 * time.Millisecond
			visits := 0
			partial, err := log.ScanTreeHeads(t.Context(), match, func(row TreeSummary, head int64) {
				visits++
				if row.TreeID != otherTestTreeID || head != 1 {
					t.Errorf("unexpected tree: %+v head=%d", row, head)
				}
			})
			if err := unlockFile(lock); err != nil {
				t.Fatal(err)
			}
			if err != nil || !partial || visits != 1 {
				t.Errorf("mixed trees: visits=%d partial=%t err=%v", visits, partial, err)
			}
			assertTreeFilesUnchanged(t, dir, before)
			assertTreeFilesUnchanged(t, outside, map[string][]byte{name: before[name]})
			assertTreeFilesUnchanged(t, healthy, healthyBefore)
		})
	}
}

func TestScanTreeHeadsPropagatesLockFailure(t *testing.T) {
	testTreeBackends(t, func(t *testing.T, log *TreeLog) {
		seedLatestTree(t, log, testTreeID, treeTestLine(1, `null`))
		seedLatestTree(t, log, otherTestTreeID, treeTestLine(1, `null`))
		if log.Persistent() {
			lock, err := lockIO(t.Context(), filepath.Join(log.dir, testTreeID, ioLockName), true)
			if err != nil {
				t.Fatal(err)
			}
			defer unlockFile(lock)
		} else {
			value, _ := log.memory.Load(testTreeID)
			tree := value.(*memoryTree)
			tree.sem <- struct{}{}
			defer func() { <-tree.sem }()
		}
		log.lockTimeout = 30 * time.Millisecond
		match := func(string, TreeEvent) (bool, error) { return true, nil }
		partial, err := log.ScanTreeHeads(t.Context(), match, func(TreeSummary, int64) {})
		if partial || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("locked tree: partial=%t err=%v", partial, err)
		}
	})
}
