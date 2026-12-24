package driver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDrawingArgumentsAndRegistration(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"prompt":"  "}`, `{"prompt":null}`, `{"prompt":"a","prompt":"b"}`,
		`{"prompt":"a","use_attachment":1}`, `{"prompt":"a","use_attachment":null}`,
		`{"prompt":"a","model":"x/y"}`, `{"prompt":"a","media_id":"id"}`, `{"prompt":"a","path":"x"}`,
		`{"prompt":"a","url":"https://example.invalid"}`, `{"prompt":"\ud800"}`,
		`{"prompt":"use data:image/webp;base64,SGVsbG8="}`, `{"prompt":"\u0064ata:IMAGE\/png;base64\u002cYQ=="}`,
		`{"prompt":"DATA:audio/wav;base64,YQ=="}`, `{"prompt":"data:video/mp4;base64,YQ=="}`,
		`{"prompt":"` + strings.Repeat("图", 2731) + `"}`, "{\"prompt\":\"\xff\"}",
	} {
		if _, err := ParseImageArguments([]byte(raw)); err == nil {
			t.Fatal("invalid drawing arguments accepted")
		}
	}
	a, err := ParseImageArguments([]byte(`{"use_attachment":true,"prompt":"` + strings.Repeat("图", 2730) + `ab"}`))
	if err != nil || !a.UseAttachment || len(a.Prompt) != 8192 {
		t.Fatal("valid drawing input rejected", err)
	}
	var tools HostTools
	if json.Unmarshal([]byte(`{"task":false,"list_models":false,"generate_image":true}`), &tools) != nil ||
		tools.Allows("task") || !tools.Allows("generate_image") || tools.Ready(TurnOptions{}) {
		t.Fatal("invalid drawing-only registration")
	}
	spec := TurnSpec{HostTools: tools}
	caps := Capabilities{Registration: RegisterDrawing, CanBeChild: true}
	if spec.CheckHostTools(caps) != nil || !strings.Contains(spec.InvocationPrompt(""), "generate_image") {
		t.Fatal("missing drawing tool without task permission")
	}
	spec.Child = true
	if spec.CheckHostTools(caps) == nil {
		t.Fatal("drawing tool authorized on a child")
	}
	if json.Unmarshal([]byte(`{"task":true,"list_models":true}`), &tools) != nil || tools.GenerateImageRegistered {
		t.Fatal("old registration gained drawing")
	}
	if json.Unmarshal([]byte(`{"task":false,"list_models":true,"generate_image":true}`), &tools) == nil {
		t.Fatal("drawing granted model enumeration")
	}
}
