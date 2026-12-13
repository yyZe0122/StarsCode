package providerapi

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestMediaImageBoundary(t *testing.T) {
	for mime, header := range map[string]string{
		"image/png": "\x89PNG\r\n\x1a\n", "image/jpeg": "\xff\xd8\xff", "image/webp": "RIFF....WEBP",
	} {
		data := make([]byte, MaxImageBytes+1)
		copy(data, header)
		if ValidateImage(mime, data[:MaxImageBytes]) != nil || ValidateImage(mime, data) == nil ||
			ValidateImage(mime, data[:len(header)-1]) == nil || ValidateImage("image/gif", data[:12]) == nil {
			t.Errorf("incorrect signature or length check for %s", mime)
		}
	}
	if ValidateImage("image/png", []byte("\xff\xd8\xff")) == nil {
		t.Fatal("accepted JPEG as PNG")
	}
}

func testImageRef() MediaRef {
	return MediaRef{
		WorkspaceKey: strings.Repeat("a", 64), TreeID: strings.Repeat("b", 32), MediaID: strings.Repeat("c", 32),
		MIME: "image/png", Bytes: MaxImageBytes, SHA256: strings.Repeat("d", 64),
	}
}

func TestMediaMessage(t *testing.T) {
	req := CompletionRequest{Model: "x", Messages: []Message{{Role: RoleUser, Content: "hi"}},
		ReadMedia: func(context.Context, MediaRef) ([]byte, error) { panic("unexpected media read") }}
	if data, err := json.Marshal(req); err != nil || string(data) != `{"model":"x","messages":[{"role":"user","content":"hi"}]}` {
		t.Fatalf("text request = %s, %v", data, err)
	}
	image, video := testImageRef(), testImageRef()
	video.MIME, video.Bytes, video.DurationMS = "video/webm", MaxVideoBytes, MaxVideoDurationMS
	for _, ref := range []MediaRef{image, video} {
		for _, text := range []string{"", " 问题 "} {
			m, err := NewMediaMessage(RoleUser, text, ref)
			if err != nil || m.Content != "" || m.Text() != text {
				t.Fatalf("message = %+v, %v", m, err)
			}
			raw, err := json.Marshal(m)
			var got Message
			if err != nil || json.Unmarshal(raw, &got) != nil || !reflect.DeepEqual(got, m) {
				t.Fatalf("round trip = %s, %v", raw, err)
			}
			if v, ok := got.MediaRef(); !ok || v != ref {
				t.Fatalf("reference = %+v, %v", v, ok)
			}
		}
	}
	if _, err := NewMediaMessage(RoleAssistant, "", video); err == nil {
		t.Fatal("accepted assistant video")
	}
	video.DurationMS++
	if video.Validate() == nil {
		t.Fatal("accepted overlong video")
	}
}

func TestMediaMessageStrictJSON(t *testing.T) {
	m, err := NewMediaMessage(RoleUser, "ask", testImageRef())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{`"content":""`, `"content":"twice"`}, {`"blocks":`, `"blocks":[],"blocks":`},
		{`"blocks":`, `"thinking":"","blocks":`}, {`"blocks":`, `"replay":{"data":"payload"},"blocks":`},
		{`"text":"ask"`, `"text":"data:image/png;base64,payload"`}, {`"text":"ask"`, `"text":" "`},
		{`"text":"ask"`, `"text":"\ud800"`}, {`"type":"text"`, `"type":"text","ref":null`},
		{`"image_ref"`, `"video_ref"`}, {`"image_ref"`, `"image_url"`},
		{`"ref":`, `"text":"","ref":`}, {`"ref":`, `"data":"payload","ref":`},
		{`"bytes":`, `"duration_ms":0,"bytes":`}, {`"bytes":`, `"bytes":1,"bytes":`},
		{`"bytes":`, `"Bytes":`}, {`"bytes":`, `"url":"payload","bytes":`},
		{`"media_id":"c`, `"media_id":"C`}, {`"sha256":"d`, `"sha256":"`},
	} {
		bad := strings.Replace(string(raw), pair[0], pair[1], 1)
		var got Message
		if err := json.Unmarshal([]byte(bad), &got); err == nil || strings.Contains(err.Error(), "payload") {
			t.Errorf("replacement %s gave %v", pair[1], err)
		}
	}
}
