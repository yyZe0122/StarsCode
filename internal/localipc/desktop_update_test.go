package localipc

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

func TestDesktopUpdateExitFrame(t *testing.T) {
	exit := DesktopUpdateExitIfIdle{InstanceID: testInstance}
	raw := mustEncode(t, exit)
	want := `{"kind":"desktop_update_exit_if_idle","instance_id":"` + testInstance + `"}`
	if string(raw[frameHeaderSize:]) != want || mustRead(t, bytes.NewReader(raw)) != exit {
		t.Fatalf("unexpected wire frame %s", raw[frameHeaderSize:])
	}
	if _, ok := Methods[FrameDesktopUpdateExitIfIdle]; ok {
		t.Fatal("desktop exit became a generic command")
	}
	for name, id := range malformedInstanceIDs {
		if _, err := EncodeFrame(DesktopUpdateExitIfIdle{InstanceID: id}); err == nil {
			t.Fatalf("encoded %s instance", name)
		}
	}
	for _, body := range []string{
		`{"kind":"desktop_update_exit_if_idle"}`,
		`{"kind":"desktop_update_exit_if_idle","instance_id":null}`,
		`{"kind":"desktop_update_exit_if_idle","instance_id":"wrong"}`,
		want[:len(want)-1] + `,"instance_id":"` + testInstance + `"}`,
		want[:len(want)-1] + `,"kind":"desktop_update_exit_if_idle"}`,
		want[:len(want)-1] + `,"request_id":"no-receipt"}`,
	} {
		if f, err := decodeServerFrame([]byte(body)); err == nil || f != nil {
			t.Fatalf("accepted %s: %#v, %v", body, f, err)
		}
	}
}

func TestDesktopUpdateExitOnlyOnReadyPersistentCore(t *testing.T) {
	raw := mustEncode(t, DesktopUpdateExitIfIdle{InstanceID: testInstance})
	t.Run("before hello", func(t *testing.T) {
		peer, done := startPeer(t, testServer(t, &fakeHost{}, GroupCore), nil)
		writePeer(t, peer, raw)
		if reply, ok := readPeer(t, peer).(Error); !ok || reply.Code != CodeProtocolError {
			t.Fatal("non-hello frame passed the handshake")
		}
		if err := awaitValue(t, done); err == nil || err == ErrDesktopUpdateExitIfIdle {
			t.Fatalf("unexpected pre-handshake result: %v", err)
		}
	})
	for _, tc := range []struct {
		name  string
		mode  Mode
		group string
		frame []byte
		exit  bool
	}{
		{"main", ModePersistent, GroupCore, raw, true},
		{"stale", ModePersistent, GroupCore, mustEncode(t, DesktopUpdateExitIfIdle{InstanceID: testTree}), false},
		{"ephemeral", ModeEphemeral, GroupCore, raw, false},
		{"dedicated", ModePersistent, GroupDiagnostics, raw, false},
		{"no core", ModePersistent, GroupInspection, raw, false},
		{"partial header", ModePersistent, GroupCore, raw[:2], false},
		{"partial body", ModePersistent, GroupCore, raw[:len(raw)-1], false},
		{"EOF", ModePersistent, GroupCore, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &fakeHost{}
			server := testServer(t, h, tc.group)
			server.mode = tc.mode
			peer, done := startPeer(t, server, nil)
			hello := testHello()
			hello.Capabilities = []string{tc.group}
			writePeer(t, peer, mustEncode(t, hello))
			if _, ok := readPeer(t, peer).(HelloAck); !ok {
				t.Fatal("handshake failed")
			}
			if len(tc.frame) < len(raw) {
				if tc.frame != nil {
					writePeer(t, peer, tc.frame)
				}
				_ = peer.Close()
			} else {
				// Leave the client open and pipeline a duplicate. The first
				// frame alone ends the read loop, without awaiting EOF.
				if err := peer.SetDeadline(time.Now().Add(testTimeout)); err != nil {
					t.Fatal(err)
				}
				n, err := peer.Write(append(bytes.Clone(tc.frame), raw...))
				if n != len(tc.frame) || !errors.Is(err, io.ErrClosedPipe) {
					t.Fatalf("server read past the final frame: %d, %v", n, err)
				}
				if _, err := ReadFrame(peer); !errors.Is(err, io.EOF) {
					t.Fatalf("unexpected reply: %v", err)
				}
			}
			if err := awaitValue(t, done); (err == ErrDesktopUpdateExitIfIdle) != tc.exit || err == nil {
				t.Fatalf("Serve returned %v", err)
			}
			if h.calls.Load() != 0 || !server.WritesIdle() {
				t.Fatal("one-way frame dispatched host work")
			}
		})
	}
}

func TestDesktopUpdateExitCannotReplaceEarlierStopOrIgnoreRegistration(t *testing.T) {
	c := &serverConn{done: make(chan struct{})}
	c.stop(io.EOF)
	c.stop(ErrDesktopUpdateExitIfIdle)
	if c.endErr != io.EOF {
		t.Fatal("earlier transport stop was replaced")
	}
	s := testServer(t, &fakeHost{}, GroupCore)
	s.writeMu.Lock()
	if s.WritesIdle() {
		t.Fatal("registration lock reported idle")
	}
	s.writes["pending"] = &receipt{}
	s.writeMu.Unlock()
	if s.WritesIdle() {
		t.Fatal("registered write reported idle")
	}
}
