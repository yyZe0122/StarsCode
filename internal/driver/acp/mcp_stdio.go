package acp

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

// ACP stdio servers are spawned by the Agent. Re-exec only our own binary,
// with a private switch and a per-launch key in the server's environment.
// The relay never loads StarsCode configuration or opens a workspace.
const (
	relaySwitch = "--starscode-acp-task-stdio"
	relayKey    = "STARSCODE_ACP_TASK_KEY"
)

type mcpServer struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Env     []mcpEnv `json:"env"`
}

type mcpEnv struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type mcpServers []mcpServer

func (s mcpServers) MarshalJSON() ([]byte, error) {
	if s == nil {
		return []byte("[]"), nil
	}
	return json.Marshal([]mcpServer(s))
}

func init() {
	if len(os.Args) == 3 && os.Args[1] == relaySwitch {
		if relayStdio(os.Args[2]) {
			os.Exit(0)
		}
		os.Exit(1)
	}
}

func relayStdio(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	key, keyErr := hex.DecodeString(os.Getenv(relayKey))
	if err != nil || n == 0 || keyErr != nil || len(key) != sha256.Size {
		return false
	}
	conn, err := net.DialTimeout("tcp4", "127.0.0.1:"+strconv.Itoa(int(n)), startupWait)
	if err != nil {
		return false
	}
	defer conn.Close()
	if !authenticateRelay(conn, key, "relay", "host") {
		return false
	}
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		conn.Close()
	}()
	_, _ = io.Copy(os.Stdout, conn)
	return true
}

// Both endpoints prove possession of the key against the other endpoint's
// fresh challenge. Neither the key nor a reusable proof crosses the socket.
func authenticateRelay(conn net.Conn, key []byte, own, peer string) bool {
	if conn.SetDeadline(time.Now().Add(2*time.Second)) != nil {
		return false
	}
	var challenge, remote, proof [sha256.Size]byte
	rand.Read(challenge[:])
	if _, err := conn.Write(challenge[:]); err != nil {
		return false
	}
	if _, err := io.ReadFull(conn, remote[:]); err != nil {
		return false
	}
	sign := func(role string, nonce []byte) []byte {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(role))
		mac.Write(nonce)
		return mac.Sum(nil)
	}
	if _, err := conn.Write(sign(own, remote[:])); err != nil {
		return false
	}
	_, err := io.ReadFull(conn, proof[:])
	return err == nil && hmac.Equal(proof[:], sign(peer, challenge[:])) && conn.SetDeadline(time.Time{}) == nil
}

func (t *transport) newTaskBridge(spec driver.TurnSpec) (*taskBridge, mcpServer, error) {
	var server mcpServer
	exe, err := os.Executable()
	if err != nil {
		return nil, server, errors.New("cannot resolve ACP task relay")
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, server, errors.New("cannot bind ACP task relay")
	}
	var key [sha256.Size]byte
	rand.Read(key[:])
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	server = mcpServer{Name: "starscode", Command: exe, Args: []string{relaySwitch, port},
		Env: []mcpEnv{{Name: relayKey, Value: hex.EncodeToString(key[:])}}}
	ctx, cancel := context.WithCancel(t.work)
	t.taskKey.Store(&server.Env[0].Value)
	b := &taskBridge{ctx: ctx, cancel: cancel, done: make(chan struct{}), tools: spec.HostTools, key: &t.taskKey,
		lang: spec.PromptLanguage, wake: make(chan struct{}, 1)}
	go func() {
		defer close(b.done)
		defer listener.Close()
		stop := context.AfterFunc(ctx, func() { listener.Close() })
		defer stop()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			stopConn := context.AfterFunc(ctx, func() { conn.Close() })
			if authenticateRelay(conn, key[:], "host", "relay") {
				listener.Close() // exactly one authenticated connection for the entire invocation
				b.serve(conn)
				conn.Close()
				stopConn()
				return
			}
			stopConn()
			conn.Close()
		}
	}()
	return b, server, nil
}
