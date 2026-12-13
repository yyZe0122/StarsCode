package core

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func saveProfileCredentialAndClose(t *testing.T, config string, target providerconfig.CredentialTarget, key, value string) {
	t.Helper()
	first := startTestCore(t, config, newTestListener(), nil, memoryFactory)
	_, err := first.CredentialSet(localipc.CredentialSetParams{
		ExpectedRevision: currentView(t, first).SavedRevision, Target: target, Key: key, Value: value,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestProfileProjectCredentialsAfterRestart(t *testing.T) {
	const key, secret = "DEEPSEEK1_API_KEY", "synthetic-local=#value"
	t.Setenv(key, "")
	config := configHome(t)
	example, err := os.ReadFile("../../configs/agent.json.example")
	if err != nil {
		t.Fatal(err)
	}
	writeSelectionConfig(t, config, string(example))
	saveProfileCredentialAndClose(t, config, providerconfig.CredentialTarget{ProviderID: "deepseek1", Field: "apiKey"}, key, secret)
	line, err := os.ReadFile(filepath.Join(config, providerconfig.EnvFilename))
	if err != nil {
		t.Fatal(err)
	}

	c, client := openProfileClient(t, config)
	if c.shouldWithholdInput(secret) {
		t.Fatal("project checks must not change ordinary input privacy after restart")
	}
	for name, prompt := range map[string]string{"line": string(line), "value": secret} {
		t.Run(name, func(t *testing.T) {
			ctx, dir := t.Context(), t.TempDir()
			const path = ".starscode/profiles/profile-review.json"
			p := profileCreate(dir, driver.ProjectScope, "review")
			p.Profile.InitialPrompt = prompt
			check := func(op string, err error) {
				t.Helper()
				if e, ok := err.(localipc.Error); !ok || e.Code != "profile_invalid" || e.Detail != "" {
					t.Errorf("%s: expected profile_invalid without details", op)
				}
			}
			_, _, err := client.ProfileSave(ctx, p)
			check("save", err)
			if _, err := os.Stat(filepath.Join(dir, path)); !errors.Is(err, os.ErrNotExist) {
				t.Error("save published the project file")
			}

			// A checkout can supply the same declaration without going through Save.
			raw, err := p.Profile.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			writeCoreRule(t, dir, path, string(raw))
			for _, scope := range []driver.Scope{"", p.Scope} {
				_, err := client.ProfileGet(ctx, localipc.ProfileGetParams{Workspace: dir, Scope: scope, ProfileID: p.ProfileID})
				check("get", err)
				_, err = client.ProfilesList(ctx, localipc.ProfilesListParams{Workspace: dir, Scope: scope})
				check("list", err)
			}
			store, err := c.profileStore(ctx, dir, "", false)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := p.Profile.Ref(p.Scope)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Resolve(ref); !errors.Is(err, agentprofile.ErrInvalid) {
				t.Error("Resolve accepted a checked-in credential")
			}
		})
	}
	p := profileCreate(t.TempDir(), driver.ProjectScope, "ordinary")
	p.Profile.InitialPrompt = "说明 " + key + " 的用途，使用 C 语言。"
	saveProfile(t, client, p)
	got, err := client.ProfileGet(t.Context(), localipc.ProfileGetParams{Workspace: p.Workspace, ProfileID: p.ProfileID})
	if err != nil || got.Profile.InitialPrompt != p.Profile.InitialPrompt {
		t.Fatal("ordinary project prompt did not round-trip")
	}
	if c.snapshot != nil || c.runtimeRevision != "" || len(c.workspaces) != 0 {
		t.Fatal("profile checks initialized the runtime")
	}
}

func TestProfileProjectSavedHeaderRefresh(t *testing.T) {
	const key = "STARSCODE_PROFILE_AUTH"
	t.Setenv(key, "Bearer synthetic-override")
	config := configHome(t)
	writeSelectionConfig(t, config, `{"model":"p/m","provider":{"p":{"options":{
		"baseURL":"https://example.invalid","apiKey":"{file:missing}",
		"headers":{"Authorization":"{env:STARSCODE_PROFILE_AUTH}","DNT":"1"}
	}}}}`)
	target := providerconfig.CredentialTarget{ProviderID: "p", Field: "headers", Header: "Authorization"}
	saveProfileCredentialAndClose(t, config, target, key, "Bearer synthetic-saved")

	c := startTestCore(t, config, newTestListener(), nil, memoryFactory)
	p := profileCreate(t.TempDir(), driver.ProjectScope, "review")
	p.Profile.DisplayName = "第 1 项 synthetic-saved"
	_, err := c.ProfileSave(t.Context(), p)
	requireCode(t, err, "profile_invalid")
	// An external edit between requests replaces the local header. The
	// still-missing main API key must not prevent ordinary project writes.
	writeCoreRule(t, config, providerconfig.EnvFilename, key+"=Bearer synthetic-new\n")
	if _, err := c.ProfileSave(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	p = profileCreate(p.Workspace, driver.ProjectScope, "other")
	p.Profile.InitialPrompt = "synthetic-new"
	_, err = c.ProfileSave(t.Context(), p)
	requireCode(t, err, "profile_invalid")
	if c.snapshot != nil || c.runtimeRevision != "" || len(c.workspaces) != 0 {
		t.Fatal("profile checks initialized the runtime")
	}
}
