package providerconfig

import (
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestSnapshotContainsCredential(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STARSCODE_MATCH_MISSING", "")
	t.Setenv("STARSCODE_MATCH_INDIRECT", "{file:unresolved}")
	t.Setenv("STARSCODE_MATCH_DEBUG", "1")
	managedFile(t, dir, "partial.key", "synthetic-partial\n")
	managedFile(t, dir, Filename, `{
		"model":"primary/main",
		"provider":{
			"primary":{"options":{"baseURL":"https://primary.invalid","apiKey":"Q8","responseFormat":"json_object",
				"headers":{"Authorization":"Bearer synthetic-bearer","X-Auth":"Token\tsynthetic-token",
					"X-Custom":"synthetic-custom","cOoKiE":"id=synthetic-one; sid=\"synthetic-two==\"; lang=zh; empty=",
					"Accept-Language":"zh-CN","X-Mode":"fast","X-Empty":""}}},
			"secondary":{"options":{"baseURL":"https://secondary.invalid","apiKey":"synthetic-secondary"}},
			"partial":{"options":{"baseURL":"https://partial.invalid","apiKey":"{file:partial.key}",
				"headers":{"Authorization":"{file:missing}"}}},
			"missing":{"options":{"baseURL":"https://missing.invalid","apiKey":"{env:STARSCODE_MATCH_MISSING}"}},
			"indirect":{"options":{"baseURL":"https://indirect.invalid","apiKey":"{env:STARSCODE_MATCH_INDIRECT}"}},
			"work":{"driver":"codex","executable":"codex","env":{"LANG":"C","LC_ALL":"en_US.UTF-8"}}
		},
		"chat":{"web":{"search":"Tavily","tavily_key":"synthetic-web"}},
		"mcp":{"servers":{
			"remote":{"url":"https://remote.invalid","headers":{"authorization":"Basic synthetic-basic","X-Custom":"synthetic-remote"}},
			"auto":{"url":" https://reader:synthetic%40pass%3A%2F+%2521@auto.invalid/mcp "},
			"http":{"type":"http","url":"http://writer:synthetic-http@http.invalid/mcp"},
			"sse":{"type":"sse","url":"https://viewer@sse.invalid/events"},
			"local":{"command":"unused","url":"https://unused:ignored-password@unused.invalid",
				"env":{"SERVICE_API_KEY":"synthetic-stdio","EXTRA":"{file:extra.key}","PGPASSWORD":"synthetic-postgres",
				"HTTP_AUTHORIZATION":"Bearer synthetic-env-auth","MODE":"normal","DEBUG":"{env:STARSCODE_MATCH_DEBUG}",
				"LANG":"C","LC_ALL":"zh_CN.UTF-8","LOCALE":"zh-Hans"}}
		}}
	}`)
	managedFile(t, dir, "extra.key", "synthetic-extra")
	snapshot, err := managedInputs(t, dir).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := snapshot.Resolve("partial/model"); !errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "synthetic-") {
		t.Fatal("optional provider lost its safe resolution error")
	}
	for name, value := range map[string]string{
		"short key": "Q8", "other instance": "synthetic-secondary", "before header error": "synthetic-partial",
		"bearer": "synthetic-bearer", "token": "synthetic-token", "custom header": "synthetic-custom",
		"first cookie": "synthetic-one", "quoted cookie": "synthetic-two==", "web": "synthetic-web",
		"MCP auth": "synthetic-basic", "MCP header": "synthetic-remote", "MCP key": "synthetic-stdio",
		"MCP environment auth": "synthetic-env-auth", "MCP reference": "synthetic-extra",
		"MCP URL password": "synthetic-http", "MCP escaped password": "synthetic@pass:/+%21",
		"MCP raw password":      "synthetic%40pass%3A%2F+%2521",
		"MCP pasted URL":        "https://reader:synthetic%40pass%3A%2F+%2521@auto.invalid/mcp",
		"MCP password variable": "synthetic-postgres",
	} {
		if !snapshot.ContainsCredential("前缀" + value + "后缀") {
			t.Errorf("missed %s", name)
		}
	}
	for i, text := range []string{
		"", "用中文解释这 1 个 C 程序，normal 和 fast 模式有什么区别？", "zh-CN en_US.UTF-8 zh_CN.UTF-8 zh-Hans",
		"primary/main secondary remote codex json_object https://primary.invalid Authorization Cookie id sid Token Bearer",
		"reader writer auto.invalid http.invalid https://remote.invalid https://viewer@sse.invalid/events ignored-password",
		"q8 SYNTHETIC-TOKEN synthetic-two", "{env:STARSCODE_MATCH_MISSING} {file:partial.key} {file:missing} {file:unresolved}",
	} {
		if snapshot.ContainsCredential(text) {
			t.Errorf("false positive for ordinary text %d", i)
		}
	}
	if raw, err := json.Marshal(snapshot); err != nil || strings.Contains(string(raw), "synthetic-") || strings.Contains(string(raw), "Q8") {
		t.Fatal("snapshot JSON exposed credentials")
	}
}

func TestSnapshotShortCredentialSources(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	t.Setenv("STARSCODE_MATCH_TOKEN", "1")
	for _, tc := range []struct {
		name, options, servers string
		want                   bool
	}{
		{"provider preference", `,"headers":{"DnT":"1"}`, "", false},
		{"MCP preference", "", `"remote":{"url":"https://remote.invalid","headers":{"DNT":"1"}}`, false},
		{"MCP switch", "", `"local":{"command":"unused","env":{"NO_COLOR":"{env:NO_COLOR}"}}`, false},
		{"API key", `,"apiKey":"1"`, "", true},
		{"custom header", `,"headers":{"X-Custom":"1"}`, "", true},
		{"MCP token", "", `"local":{"command":"unused","env":{"SERVICE_TOKEN":"1"}}`, true},
		{"MCP token reference", "", `"local":{"command":"unused","env":{"EXTRA":"{env:STARSCODE_MATCH_TOKEN}"}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			managedFile(t, dir, Filename, `{"model":"p/m","provider":{"p":{"options":{"baseURL":"https://example.invalid"`+tc.options+`}}},
				"mcp":{"servers":{`+tc.servers+`}}}`)
			snapshot, err := LoadSnapshot(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := snapshot.ContainsCredential("请解释第 1 步的结果"); got != tc.want {
				t.Errorf("ContainsCredential = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestSnapshotCredentialIsolation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("STARSCODE_MATCH_UNUSED", "unused-process")
	t.Setenv("STARSCODE_MATCH_KEY", "original-process")
	managedFile(t, dir, EnvFilename, "STARSCODE_MATCH_KEY=local-key\nUNUSED=unused-local\n")
	managedFile(t, dir, "header", "original-file")
	managedFile(t, dir, Filename, `{"model":"p/m","provider":{"p":{"options":{
		"baseURL":"https://example.invalid","apiKey":"{env:STARSCODE_MATCH_KEY}","headers":{"X-Custom":"{file:header}"}
	}}}}`)
	first, err := LoadSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("STARSCODE_MATCH_KEY", "")
	managedFile(t, dir, "header", "replacement-file")
	second, err := LoadSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"original-process", "original-file"} {
		if !first.ContainsCredential(value) || second.ContainsCredential(value) {
			t.Fatal("original credential crossed snapshots")
		}
	}
	for _, value := range []string{"local-key", "replacement-file"} {
		if first.ContainsCredential(value) || !second.ContainsCredential(value) {
			t.Fatal("replacement credential crossed snapshots")
		}
	}
	body := strings.Repeat("普通中文", 100000) + "unused-process unused-local"
	if first.ContainsCredential(body) || !first.ContainsCredential(body+"original-file") {
		t.Fatal("unexpected match before or after the large text boundary")
	}
}

func TestSnapshotSkipsInactiveCredentials(t *testing.T) {
	dir := t.TempDir()
	for _, web := range []string{
		`{"enabled":false,"search":"tavily","tavily_key":"inactive-web"}`,
		`{"search":"ddg","tavily_key":"inactive-web"}`,
	} {
		managedFile(t, dir, Filename, `{"model":"p/m","provider":{"p":{"options":{"baseURL":"https://example.invalid"}}},
			"chat":{"web":`+web+`},"mcp":{"enabled":false,"servers":{
				"remote":{"url":"https://reader:inactive-url@remote.invalid"},
				"local":{"command":"unused","env":{"TOKEN":"inactive-mcp","PGPASSWORD":"inactive-pg","SECRET":"{file:missing}"}}}}}`)
		snapshot, err := LoadSnapshot(dir)
		if err != nil || snapshot.ContainsCredential("inactive-web inactive-mcp {file:missing}") {
			t.Fatal("inactive credentials were resolved or matched")
		}
		if snapshot.ContainsCredential("inactive-url inactive-pg") {
			t.Fatal("disabled MCP passwords matched")
		}
	}
}

func TestSavedCredentialsUseHeaderAndEnvRules(t *testing.T) {
	var saved SavedCredentials
	auth := CredentialTarget{Field: "headers", Header: "X-Auth"}
	cookie := CredentialTarget{Field: "headers", Header: "cOoKiE"}
	saved.Update(auth, "AUTH", new("Token\tsynthetic-shared"))
	saved.Update(cookie, "Cookies", new(`id=synthetic-shared; sid="synthetic-cookie=="; lang=zh`))
	saved.Update(CredentialTarget{Field: "headers", Header: "DNT"}, "PREF", new("1"))
	if !saved.ContainsCredential("前缀synthetic-cookie==后缀") || saved.ContainsCredential("中文 zh 1 id sid Token") {
		t.Fatal("saved headers lost cookie or preference rules")
	}
	if data, err := json.Marshal(saved); err != nil || string(data) != "{}" {
		t.Fatal("saved credentials must stay private")
	}
	saved.Update(cookie, "COOKIES", new("id=synthetic-new"))
	if saved.ContainsCredential("synthetic-cookie==") != (runtime.GOOS != "windows") {
		t.Fatal("replacement used the wrong environment key comparison")
	}
	saved.Update(cookie, "Cookies", nil)
	if saved.ContainsCredential("synthetic-cookie==") || !saved.ContainsCredential("synthetic-shared") ||
		saved.ContainsCredential("synthetic-new") != (runtime.GOOS != "windows") {
		t.Fatal("deletion changed a different key or retained a cookie")
	}
}
