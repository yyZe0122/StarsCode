package core

import (
	"strings"
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

func TestInputPrivacyFormats(t *testing.T) {
	var c Core
	for name, text := range map[string]string{
		"authorization": "curl -H 'aUtHoRiZaTiOn: Bearer synthetic'",
		"proxy":         "Proxy-Authorization:\tBasic synthetic",
		"api key":       `{"X-API-Key":"synthetic"}`,
		"google":        "X-Goog-Api-Key : synthetic",
		"token":         "X-Auth-Token:synthetic",
		"private token": "PRIVATE-TOKEN: synthetic-private-token",
		"access token":  "X-Access-Token: synthetic-access-token",
		"API token":     "X-API-Token: synthetic-api-token",
		"joined key":    "X-ApiKey: synthetic-api-key",
		"cookie":        "Cookie: session=synthetic",
		"set cookie":    "Set-Cookie: id=synthetic",
		"private key":   "前缀-----BEGIN PRIVATE KEY-----\nsynthetic",
		"RSA":           "-----BEGIN RSA PRIVATE KEY-----",
		"OpenSSH":       "-----BEGIN OPENSSH PRIVATE KEY-----",
		"PGP":           "-----BEGIN PGP PRIVATE KEY BLOCK-----",
		"image":         "![图片](data:image/svg+xml;charset=utf-8,%3Csvg%3E)",
		"video":         `src="DATA:VIDEO/MP4;BASE64,AAAA"`,
		"audio":         "data:audio/ogg;base64,AAAA",
		"past limit":    strings.Repeat("a", 1<<20) + "\nAuthorization: Basic synthetic",
	} {
		if !c.shouldWithholdInput(text) {
			t.Errorf("missed %s", name)
		}
	}
	for i, text := range []string{
		"", "第 1 步，解释 1234567890 和 C 的区别。", "Authorization Cookie X-Api-Key Bearer Basic",
		"Content-Type: image/png\nDNT: 1", "Authorization:\t\n普通内容", "reauthorization: pending",
		"-----BEGIN PUBLIC KEY-----", "data:text/plain,hello", "image/png video/mp4",
		"PRIVATE-TOKEN X-Access-Token X-API-Token X-ApiKey", "X-Access-Token:  ", "max-token: 1024",
	} {
		if c.shouldWithholdInput(text) {
			t.Errorf("withheld ordinary input %d", i)
		}
	}
}

func TestInputPrivacySavedAndRunningCredentials(t *testing.T) {
	const key = "STARSCODE_PRIVACY_KEY"
	const header = "STARSCODE_PRIVACY_HEADER"
	t.Setenv(key, "")
	t.Setenv(header, "Bearer synthetic-process")
	t.Setenv("STARSCODE_PRIVACY_UNUSED", "synthetic-unused")
	dir := configHome(t)
	writeSelectionConfig(t, dir, `{"model":"p/m","provider":{"p":{"options":{
		"baseURL":"https://example.invalid","apiKey":"{env:STARSCODE_PRIVACY_KEY}",
		"headers":{"Authorization":"{env:STARSCODE_PRIVACY_HEADER}"}
	}}}}`)
	c := startTestCore(t, dir, newTestListener(), nil, memoryFactory)
	api := providerconfig.CredentialTarget{ProviderID: "p", Field: "apiKey"}
	auth := providerconfig.CredentialTarget{ProviderID: "p", Field: "headers", Header: "Authorization"}
	revision := currentView(t, c).SavedRevision
	set := func(target providerconfig.CredentialTarget, key, value string) bool {
		t.Helper()
		r, err := c.CredentialSet(localipc.CredentialSetParams{ExpectedRevision: revision, Target: target, Key: key, Value: value})
		if err != nil {
			t.Fatal(err)
		}
		revision = r.ConfigWrite.SavedRevision
		return r.ConfigWrite.RestartRequired
	}
	if set(api, key, "synthetic-first") || !c.shouldWithholdInput(strings.Repeat("中", 350000)+"synthetic-first") ||
		c.shouldWithholdInput("synthetic-process") || c.snapshot != nil || c.runtimeRevision != "" {
		t.Fatal("a saved key must be protected before the first load without pinning the snapshot")
	}
	snapshot, err := c.acquireSnapshot(nil)
	if err != nil {
		t.Fatal(err)
	}
	running := revision
	if set(auth, header, "Bearer synthetic-local") || !c.shouldWithholdInput("synthetic-local") ||
		!c.shouldWithholdInput("synthetic-process") || c.shouldWithholdInput("synthetic-unused") {
		t.Fatal("expected only the saved and running credentials despite the process override")
	}
	if set(api, key, "synthetic-next") || !c.shouldWithholdInput("synthetic-next") || !c.shouldWithholdInput("synthetic-first") {
		t.Fatal("replacement must protect both the saved and running keys")
	}
	_, err = c.CredentialSet(localipc.CredentialSetParams{ExpectedRevision: revision, Target: api, Key: key, Value: "synthetic-rejected\r"})
	requireCode(t, err, "credential_invalid")
	_, err = c.CredentialDelete(localipc.CredentialDeleteParams{ExpectedRevision: revision, Target: auth, Key: key})
	requireCode(t, err, "credential_invalid")
	if !c.shouldWithholdInput("synthetic-next") || c.shouldWithholdInput("synthetic-rejected\r") {
		t.Fatal("failed writes changed the saved keys")
	}
	set(api, key, "synthetic-final")
	if c.shouldWithholdInput("synthetic-next") || !c.shouldWithholdInput("synthetic-final") {
		t.Fatal("saved key was not replaced")
	}
	_, err = c.CredentialDelete(localipc.CredentialDeleteParams{ExpectedRevision: revision, Target: api, Key: key})
	if err != nil {
		t.Fatal(err)
	}
	if c.shouldWithholdInput("synthetic-final") || !c.shouldWithholdInput("synthetic-first") || !c.shouldWithholdInput("synthetic-local") {
		t.Fatal("deletion must retire only the saved value of the matching key")
	}
	if c.snapshot != nil || c.runtimeRevision != "" || c.inUse[snapshot].revision != running ||
		snapshot.ContainsCredential("synthetic-local synthetic-next synthetic-final") {
		t.Fatal("credential writes changed the in-use snapshot or left a stale candidate")
	}
	c.releaseSnapshot(snapshot)
	if c.shouldWithholdInput("synthetic-first synthetic-process") || !c.shouldWithholdInput("synthetic-local") {
		t.Fatal("released credentials were retained or a saved credential was lost")
	}
	other := startTestCore(t, configHome(t), newTestListener(), nil, memoryFactory)
	if other.shouldWithholdInput("synthetic-first synthetic-local synthetic-process") {
		t.Fatal("credentials crossed Core generations")
	}
}
