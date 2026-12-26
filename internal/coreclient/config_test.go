package coreclient_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

type configReceiptHost struct{ receiptHost }

func (h *configReceiptHost) ConfigGet(localipc.ConfigGetParams) (localipc.ConfigGetResult, error) {
	return localipc.ConfigGetResult{}, localipc.CommandError("config_invalid")
}
func (h *configReceiptHost) configReceipt() (localipc.ConfigWriteResult, error) {
	return localipc.ConfigWriteResult{ConfigWrite: localipc.ConfigWriteReceipt{SavedRevision: strings.Repeat("c", 64)}}, h.execute()
}
func (h *configReceiptHost) ConfigInit(localipc.ConfigInitParams) (localipc.ConfigWriteResult, error) {
	return h.configReceipt()
}
func (h *configReceiptHost) ConfigApply(localipc.ConfigApplyParams) (localipc.ConfigWriteResult, error) {
	return h.configReceipt()
}
func (h *configReceiptHost) CredentialSet(localipc.CredentialSetParams) (localipc.ConfigWriteResult, error) {
	return h.configReceipt()
}
func (h *configReceiptHost) CredentialDelete(localipc.CredentialDeleteParams) (localipc.ConfigWriteResult, error) {
	return h.configReceipt()
}

func TestConfigWritesRecoverOnlyWithinOneGeneration(t *testing.T) {
	for _, method := range []string{localipc.ConfigInit, localipc.ConfigApply, localipc.CredentialSet, localipc.CredentialDelete} {
		for _, id := range []string{instance, nextInstance} {
			t.Run(method+"/"+id, func(t *testing.T) {
				ctx := testContext(t)
				host := &configReceiptHost{}
				caps := []string{localipc.GroupProfiles}
				server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, ipcTestStore(t))
				if err != nil {
					t.Fatal(err)
				}
				capture := &capturedWrites{}
				options := providerconfig.Fields{"apiKey": "{env:TEST_KEY}", "baseURL": "https://example.invalid"}
				models := map[string]providerconfig.Fields{"m": {"name": "original"}}
				provider := providerconfig.NewProvider{ID: "http", Fields: providerconfig.Fields{"options": options, "models": models}}
				apply := localipc.ConfigApplyParams{ExpectedRevision: "r", Ops: []providerconfig.Operation{{Op: "put_provider", ProviderID: "http", Fields: provider.Fields}}}
				target := providerconfig.CredentialTarget{ProviderID: "http", Field: "apiKey"}
				client, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), coreclient.Handshake{OptionalCapabilities: caps},
					func(ctx context.Context) (net.Conn, error) {
						options["apiKey"] = "{env:OTHER}"
						models["m"]["name"] = "changed"
						apply.Ops[0].ProviderID = "other"
						retry := server
						if id != instance {
							var err error
							retry, err = localipc.NewServer(id, localipc.ModePersistent, caps, host, ipcTestStore(t))
							if err != nil {
								return nil, err
							}
						}
						return receiptPipe(t, ctx, retry, capture, false), nil
					})
				if err != nil {
					t.Fatal(err)
				}
				defer client.Close()
				var result localipc.ConfigWriteResult
				var next *coreclient.Client
				switch method {
				case localipc.ConfigInit:
					result, next, err = client.ConfigInit(ctx, localipc.ConfigInitParams{ExpectedRevision: "r", Provider: provider, Main: "http/m"})
				case localipc.ConfigApply:
					result, next, err = client.ConfigApply(ctx, apply)
				case localipc.CredentialSet:
					result, next, err = client.CredentialSet(ctx, localipc.CredentialSetParams{ExpectedRevision: "r", Target: target, Key: "TEST_KEY", Value: "synthetic-sentinel"})
				case localipc.CredentialDelete:
					result, next, err = client.CredentialDelete(ctx, localipc.CredentialDeleteParams{ExpectedRevision: "r", Target: target, Key: "TEST_KEY"})
				}
				if next != nil {
					defer next.Close()
				}
				if host.executions.Load() != 1 || len(capture.hellos) != 2 {
					t.Fatal("unexpected write count or recovery")
				}
				if id != instance {
					var failure localipc.Error
					if next != nil || !errors.As(err, &failure) || failure.Code != "instance_changed" || len(capture.requests) != 1 {
						t.Fatal("request replayed across generations or wrong error")
					}
					return
				}
				if err != nil || next == nil || next == client || result.ConfigWrite.SavedRevision == "" || len(capture.requests) != 2 || !bytes.Equal(capture.requests[0], capture.requests[1]) {
					t.Fatalf("write recovery: %v", err)
				}
			})
		}
	}
}

func testCredential() localipc.CredentialSetParams {
	return localipc.CredentialSetParams{
		ExpectedRevision: "r", Target: providerconfig.CredentialTarget{ProviderID: "http", Field: "apiKey"},
		Key: "TEST_KEY", Value: "synthetic-sentinel",
	}
}

type lostConfigWrite struct{ net.Conn }

func (c lostConfigWrite) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if bytes.Contains(p, []byte(testCredential().Value)) {
		return n, errors.New(testCredential().Value)
	}
	return n, err
}

func TestConfigOnceTransportErrorAfterWriteIsUnresolved(t *testing.T) {
	ctx := testContext(t)
	conn, peer := pipePair(t, ctx)
	done := async(func() (localipc.ConfigWriteResult, error) {
		h := coreclient.Handshake{Capabilities: []string{localipc.GroupCore, localipc.GroupProfiles}, NegotiateHandoff: true}
		c, err := coreclient.Open(ctx, lostConfigWrite{conn}, h, nil)
		if err != nil {
			return localipc.ConfigWriteResult{}, err
		}
		defer c.Close()
		return c.CredentialSetOnce(ctx, testCredential())
	})
	handoffProbe(t, peer, "", true)
	req := readRequest(t, peer, localipc.CredentialSet)
	if wait(t, ctx, done).err != (localipc.Error{RequestID: req.RequestID, Code: "run_unresolved"}) {
		t.Fatal("an untyped transport error after delivery must keep the original write locked")
	}
}

func TestConfigOnceLostReplyOnlyQueriesOriginalWrite(t *testing.T) {
	for _, method := range []string{localipc.ConfigInit, localipc.ConfigApply, localipc.CredentialSet} {
		t.Run(method, func(t *testing.T) {
			ctx := testContext(t)
			host := &configReceiptHost{}
			caps := []string{localipc.GroupCore, localipc.GroupProfiles}
			store := ipcTestStore(t)
			server, err := localipc.NewServer(instance, localipc.ModePersistent, caps, host, store)
			if err != nil {
				t.Fatal(err)
			}
			capture := &capturedWrites{}
			dial := func(ctx context.Context) (net.Conn, error) {
				return receiptPipe(t, ctx, server, capture, false), nil
			}
			client, err := coreclient.Open(ctx, receiptPipe(t, ctx, server, capture, true), coreclient.Handshake{Capabilities: caps}, dial)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			fields := providerconfig.Fields{"options": providerconfig.Fields{"apiKey": "{env:TEST_KEY}", "baseURL": "https://example.invalid"}}
			switch method {
			case localipc.ConfigInit:
				_, err = client.ConfigInitOnce(ctx, localipc.ConfigInitParams{ExpectedRevision: "r", Main: "http/m",
					Provider: providerconfig.NewProvider{ID: "http", Fields: fields}})
			case localipc.ConfigApply:
				_, err = client.ConfigApplyOnce(ctx, localipc.ConfigApplyParams{ExpectedRevision: "r",
					Ops: []providerconfig.Operation{{Op: "put_provider", ProviderID: "http", Fields: fields}}})
			case localipc.CredentialSet:
				_, err = client.CredentialSetOnce(ctx, testCredential())
			}
			if len(capture.requests) != 1 || len(capture.hellos) != 1 || host.executions.Load() != 1 {
				t.Fatal("expected exactly one connection, write and execution")
			}
			frame, decodeErr := localipc.ReadFrame(bytes.NewReader(capture.requests[0]))
			write := frame.(localipc.Request)
			problem, ok := errors.AsType[localipc.Error](err)
			if decodeErr != nil || write.Method != method || !ok || problem != (localipc.Error{Code: "run_unresolved", RequestID: write.RequestID}) {
				t.Fatal("lost acknowledgement did not preserve only the original request ID and stable code")
			}

			// A replacement Core can answer from the same store. Its instance
			// belongs on the query envelope only.
			server, err = localipc.NewServer(nextInstance, localipc.ModePersistent, caps, host, store)
			if err != nil {
				t.Fatal(err)
			}
			next, err := client.Reconnect(ctx, dial)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			key := localipc.GetCommandReceiptParams{OriginInstance: instance, RequestID: problem.RequestID, Method: method}
			result, resolved, err := next.CheckConfigWrite(ctx, key)
			if err != nil || !resolved || result.ConfigWrite.SavedRevision != strings.Repeat("c", 64) ||
				host.executions.Load() != 1 || len(capture.requests) != 2 || len(capture.hellos) != 2 {
				t.Fatal("original write was not recovered by one read-only query")
			}
			frame, decodeErr = localipc.ReadFrame(bytes.NewReader(capture.requests[1]))
			query := frame.(localipc.Request)
			if decodeErr != nil || query.InstanceID != nextInstance || query.Method != localipc.GetCommandReceipt ||
				query.RequestID == key.RequestID || query.Params != key || bytes.Contains(capture.requests[1], []byte(testCredential().Value)) {
				t.Fatal("receipt check changed the original key or replayed private data")
			}
		})
	}
}

func TestConfigOnceCancellationAndLiveReplies(t *testing.T) {
	ctx := testContext(t)
	client, peer := openHandoffPeer(t, ctx, "", nil)
	p := testCredential()
	expired, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := client.CredentialSetOnce(expired, p); err != context.Canceled {
		t.Fatal("pre-send cancellation treated as an unknown write")
	}
	if _, err := client.ConfigApplyOnce(ctx, localipc.ConfigApplyParams{Ops: []providerconfig.Operation{
		{Fields: providerconfig.Fields{"invalid": make(chan int)}},
	}}); err != providerconfig.ErrInvalid {
		t.Fatal("failed freeze did not reject the edit locally")
	}
	invalid := p
	invalid.ExpectedRevision = ""
	_, err := client.CredentialSetOnce(ctx, invalid)
	checkCode(t, err, "config_invalid")
	want := localipc.ConfigWriteResult{ConfigWrite: localipc.ConfigWriteReceipt{SavedRevision: strings.Repeat("a", 64)}}
	for _, tc := range []string{"cancel", "config_conflict", "storage_error", "private_token", "wrong result", "invalid revision", "saved"} {
		call, cancel := context.WithCancel(ctx)
		done := async(func() (localipc.ConfigWriteResult, error) { return client.CredentialSetOnce(call, p) })
		req := readRequest(t, peer, localipc.CredentialSet)
		if req.Params != p {
			t.Fatal("credential request changed")
		}
		code := "run_unresolved"
		switch tc {
		case "cancel":
			cancel()
		case "wrong result":
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.Empty{}})
		case "invalid revision":
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.ConfigWriteResult{
				ConfigWrite: localipc.ConfigWriteReceipt{SavedRevision: p.Value}}})
		case "saved":
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: want})
		default:
			if tc == "config_conflict" {
				code = tc
			}
			sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: tc, Detail: p.Value})
		}
		got := wait(t, ctx, done)
		cancel()
		if tc == "cancel" {
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: want})
		}
		if tc == "saved" {
			if got.err != nil || got.value != want {
				t.Fatal("lost valid live receipt")
			}
		} else if got.value != (localipc.ConfigWriteResult{}) || got.err != (localipc.Error{RequestID: req.RequestID, Code: code}) {
			t.Fatalf("%s: wrong outcome or leaked a private diagnostic", tc)
		}
	}
	statusReceipt(t, ctx, client, peer)
}

func TestCheckConfigWriteRequiresMatchingTerminalReceipt(t *testing.T) {
	ctx := testContext(t)
	client, peer := openHandoffPeer(t, ctx, "", nil)
	key := localipc.GetCommandReceiptParams{OriginInstance: nextInstance, RequestID: runID, Method: localipc.ConfigApply}
	type outcome struct {
		result   localipc.ConfigWriteResult
		resolved bool
	}
	for _, tc := range []string{"pending", "unknown", "absent", "permission lost", "wrong id", "wrong result", "bad revision",
		"storage_error", "run_unresolved", "protocol_error", "instance_changed", "invalid_result", "receipt_too_large",
		"request_id_conflict", "not_found", "unsupported_command", "cancelled", "private_token", "credential_invalid", "config_conflict"} {
		done := async(func() (outcome, error) {
			v, resolved, err := client.CheckConfigWrite(ctx, key)
			return outcome{v, resolved}, err
		})
		req := readRequest(t, peer, localipc.GetCommandReceipt)
		if req.Params != key || req.RequestID == runID {
			t.Fatal("wrong original write identity")
		}
		r := localipc.CommandReceipt{State: "done"}
		switch tc {
		case "absent", "permission lost":
			code := "not_found"
			if tc == "permission lost" {
				code = "unsupported_command"
			}
			sendFrame(t, peer, localipc.Error{RequestID: req.RequestID, Code: code, Detail: testCredential().Value})
		case "pending", "unknown":
			r.State = tc
		default:
			var base localipc.Frame = localipc.Error{RequestID: runID, Code: tc}
			switch tc {
			case "wrong id":
				base = localipc.Error{RequestID: req.RequestID, Code: "config_conflict"}
			case "wrong result":
				base = localipc.Result{RequestID: runID, Value: localipc.Empty{}}
			case "bad revision":
				base = localipc.Result{RequestID: runID, Value: localipc.ConfigWriteResult{
					ConfigWrite: localipc.ConfigWriteReceipt{SavedRevision: strings.Repeat("Z", 64)}}}
			}
			b, err := localipc.EncodeFrame(base)
			if err != nil {
				t.Fatal(err)
			}
			r.Reply = string(b[4:])
		}
		if tc != "absent" && tc != "permission lost" {
			sendFrame(t, peer, localipc.Result{RequestID: req.RequestID, Value: localipc.GetCommandReceiptResult{CommandReceipt: r}})
		}
		got := wait(t, ctx, done)
		code := "run_unresolved"
		if tc == "config_conflict" {
			code = tc
		}
		if got.value.resolved != (tc == "config_conflict") || got.value.result != (localipc.ConfigWriteResult{}) ||
			got.err != (localipc.Error{RequestID: runID, Code: code}) {
			t.Fatalf("%s: unexpected resolution or private error", tc)
		}
	}
	other, denied := openPeer(t, ctx)
	if _, resolved, _ := other.CheckConfigWrite(ctx, key); resolved {
		t.Fatal("checked a write without profiles")
	}
	if _, err := other.CredentialSetOnce(ctx, testCredential()); checkCode(t, err, "unsupported_command").Detail != "" {
		t.Fatal("leaked permission diagnostic")
	}
	statusReceipt(t, ctx, other, denied)
	key.Method = "start_turn"
	if _, resolved, _ := client.CheckConfigWrite(ctx, key); resolved {
		t.Fatal("settled another method as a config write")
	}
	statusReceipt(t, ctx, client, peer)
}
