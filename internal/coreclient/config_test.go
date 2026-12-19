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
