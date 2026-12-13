package providerconfig

import "testing"

func TestProfileCredentialsOnlyFromSavedBindings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PROFILE_API_KEY", "synthetic-process-key")
	t.Setenv("PROFILE_AUTH", "Bearer synthetic-process-token")
	t.Setenv("PROFILE_UNUSED", "unused-process")
	managedFile(t, dir, Filename, `{"provider":{"other":{"options":{"apiKey":"inactive-base"}}}}`)
	managedFile(t, dir, LocalFilename, `{
		"model":"p/main",
		"provider":{
			"p":{"options":{"baseURL":"https://p.invalid","apiKey":"{file:missing}",
				"headers":{"Authorization":"{env:PROFILE_AUTH}","DNT":"1","X-Mode":"fast","Cookie":"id=synthetic-cookie; lang=zh"}}},
			"q":{"options":{"apiKey":"{env:PROFILE_API_KEY}","headers":{"X-Custom":"{file:token}"}}}
		},
		"chat":{"web":{"search":"tavily","tavily_key":"synthetic-web"}},
		"mcp":{"servers":{
			"local":{"command":"unused","env":{"TOKEN":"synthetic-stdio","DEBUG":"true"}},
			"remote":{"url":"https://user:synthetic%40pass%2f@remote.invalid","headers":{"X-Auth":"Token synthetic-remote"}}
		}}
	}`)
	managedFile(t, dir, EnvFilename, "export PROFILE_API_KEY='synthetic-local-key'\nPROFILE_AUTH=\"Bearer synthetic-local-token\"\nUNUSED=unused-local\n")
	managedFile(t, dir, "token", "synthetic-file\n")
	match, err := managedInputs(t, dir).ProfileCredentialMatcher()
	if err != nil {
		t.Fatal(err)
	}
	for i, value := range []string{
		"synthetic-local-key", "synthetic-process-key", "synthetic-local-token", "synthetic-process-token",
		"synthetic-cookie", "synthetic-file", "synthetic-web", "synthetic-stdio", "synthetic-remote",
		"synthetic@pass/", "synthetic%40pass%2f",
	} {
		if !match("前缀" + value + "后缀") {
			t.Errorf("missed saved credential %d", i)
		}
	}
	if match("第 1 步 fast true zh Bearer PROFILE_AUTH unused-local unused-process inactive-base {file:token}") {
		t.Fatal("matched a preference, an unbound value or a reference")
	}
}
