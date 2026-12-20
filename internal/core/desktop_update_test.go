package core

import (
	"context"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func updatePipe(t *testing.T, l *testListener) net.Conn {
	t.Helper()
	server, peer := net.Pipe()
	l.incoming <- server
	connectWire(t, peer)
	return peer
}

func requestUpdateExit(t *testing.T, peer net.Conn, id string) {
	t.Helper()
	if err := localipc.WriteFrame(peer, localipc.DesktopUpdateExitIfIdle{InstanceID: id}); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
}

func requireNormalIdle(t *testing.T, c *Core, l *testListener) {
	t.Helper()
	synctest.Wait()
	time.Sleep(wantIdle - time.Millisecond)
	requireIdlePending(t, c, l)
	time.Sleep(time.Millisecond)
	requireIdleEnded(t, c, l)
}

func TestDesktopUpdateExitFinalFrameAndPairRequired(t *testing.T) {
	for _, mode := range []string{"paired", "mismatch", "EOF", "stale", "untrusted transport"} {
		t.Run(mode, func(t *testing.T) {
			config := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				l := newTestListener()
				c := startTestCore(t, config, l, nil, memoryFactory)
				checks := 0
				if mode != "untrusted transport" {
					c.pairedDesktop = func(net.Conn) bool {
						checks++
						return mode != "mismatch"
					}
				}
				peer := updatePipe(t, l)
				synctest.Wait() // let startup maintenance finish
				switch mode {
				case "EOF":
					_ = peer.Close()
				case "stale":
					requestUpdateExit(t, peer, session.NewID())
				default:
					requestUpdateExit(t, peer, c.instance)
				}
				if mode == "paired" {
					requireIdleEnded(t, c, l)
				} else {
					requireNormalIdle(t, c, l)
				}
				if (mode == "paired" || mode == "mismatch") != (checks == 1) || checks > 1 {
					t.Fatalf("unexpected pairing checks: %d", checks)
				}
				unlock, err := session.LockCore(t.Context(), config)
				if err != nil {
					t.Fatal(err)
				}
				_ = unlock()
			})
		})
	}
}

func TestDesktopUpdateExitNeverReservesTheNextIdlePeriod(t *testing.T) {
	for _, mode := range []string{"handshake", "other client", "during pairing", "activity", "maintenance", "competing close"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newTestListener()
				c := startTestCore(t, t.TempDir(), l, memorySQLite(t), memoryFactory)
				proceed := make(chan struct{})
				release := sync.OnceFunc(func() { close(proceed) })
				defer release()
				checks := 0
				c.pairedDesktop = func(net.Conn) bool {
					checks++
					<-proceed
					return true
				}
				peer := updatePipe(t, l)
				alreadyBusy := mode == "handshake" || mode == "other client"
				other := func() net.Conn {
					server, remote := net.Pipe()
					l.incoming <- server
					if mode != "handshake" {
						connectWire(t, remote)
					}
					synctest.Wait()
					return remote
				}
				var concurrent net.Conn
				if alreadyBusy {
					concurrent = other()
				}
				requestUpdateExit(t, peer, c.instance)
				if alreadyBusy != (checks == 0) {
					t.Fatalf("unexpected checks before release: %d", checks)
				}
				switch mode {
				case "handshake", "other client":
					_ = concurrent.Close()
				case "during pairing":
					_ = other().Close()
				case "activity":
					if !c.beginActivity() {
						t.Fatal("activity denied during pairing")
					}
					c.endActivity()
				case "maintenance":
					c.cleanExpiredRoots(time.Now())
				case "competing close":
					go c.Close()
				}
				synctest.Wait()
				release()
				if mode == "competing close" {
					requireIdleEnded(t, c, l)
					return
				}
				requireNormalIdle(t, c, l)
			})
		})
	}
}

func TestDesktopUpdateExitWaitsForDisconnectedWriteBeforeHostEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newTestListener()
		c := startTestCore(t, t.TempDir(), l, memorySQLite(t), memoryFactory)
		gate := gatedHost{CoreHost: c, entered: make(chan struct{}), proceed: make(chan struct{})}
		release := sync.OnceFunc(func() { close(gate.proceed) })
		defer release()
		server, err := localipc.NewServer(c.instance, localipc.ModePersistent, []string{localipc.GroupCore}, gate, c.log.Database())
		if err != nil {
			t.Fatal(err)
		}
		c.server = server
		c.pairedDesktop = func(net.Conn) bool { t.Error("paired despite registered write"); return true }
		peer := updatePipe(t, l)
		writer := connectTest(t, l)
		if err := writer.Send("pending", "start_turn", localipc.StartTurnParams{Input: " "}); err != nil {
			t.Fatal(err)
		}
		<-gate.entered
		_ = writer.Close()
		synctest.Wait()
		requestUpdateExit(t, peer, c.instance)
		time.Sleep(wantIdle + time.Second)
		requireIdlePending(t, c, l)
		release()
		requireNormalIdle(t, c, l)
		if err := c.server.WaitWrites(context.Background()); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDesktopUpdateExitPreservesTurnAndApproval(t *testing.T) {
	config, dir := t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, config, "http://127.0.0.1", schedulerChat(2, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		c, l, d := startInteractionFixture(t, config, memorySQLite(t))
		c.idleFor = wantIdle
		c.pairedDesktop = func(net.Conn) bool { t.Error("paired during turn"); return true }
		_, root := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: dir})
		requestUpdateExit(t, updatePipe(t, l), c.instance)
		done := make(chan interactionOutcome, 1)
		go func() { done <- makeInteraction(root.ctx, root.opts, localipc.ApprovalKind) }()
		synctest.Wait()
		p := wantPending(t, c, root.opts.Tasks.Parent, localipc.ApprovalKind)
		requestUpdateExit(t, updatePipe(t, l), c.instance)
		time.Sleep(wantIdle + time.Second)
		requireIdlePending(t, c, l)
		if err := answerFixture(c, p, "deny"); err != nil {
			t.Fatal(err)
		}
		if got := <-done; got.value != "deny" || got.err != nil {
			t.Fatalf("approval changed: %+v", got)
		}
		root.finish <- struct{}{}
		requireNormalIdle(t, c, l)
	})
}

type updateMaintenanceLog struct {
	treeLog
	block func()
}

func (l updateMaintenanceLog) Database() *session.SQLiteStore {
	l.block()
	return l.treeLog.Database()
}

func TestDesktopUpdateExitDoesNotRaceMaintenanceOrCheckpoint(t *testing.T) {
	for _, mode := range []string{"cleanup", "previous idle checkpoint"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newTestListener()
				c := startTestCore(t, t.TempDir(), l, memorySQLite(t), memoryFactory)
				c.pairedDesktop = func(net.Conn) bool { t.Error("paired during maintenance"); return true }
				entered, proceed := make(chan struct{}), make(chan struct{})
				release := sync.OnceFunc(func() { close(proceed) })
				defer release()
				c.log = updateMaintenanceLog{c.log, func() {
					select {
					case <-entered:
						// A later idle checkpoint is independent of the first one.
					default:
						close(entered)
						<-proceed
					}
				}}
				if mode == "cleanup" {
					go c.cleanExpiredRoots(time.Now())
				} else {
					_ = connectTest(t, l).Close()
				}
				<-entered
				requestUpdateExit(t, updatePipe(t, l), c.instance)
				requireIdlePending(t, c, l)
				time.Sleep(time.Second)
				release()
				synctest.Wait()
				// Maintenance neither reserves an exit nor restarts the timer.
				time.Sleep(wantIdle - time.Second - time.Millisecond)
				requireIdlePending(t, c, l)
				time.Sleep(time.Millisecond)
				requireIdleEnded(t, c, l)
			})
		})
	}
}
