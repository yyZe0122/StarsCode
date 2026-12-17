package providerconfig

import (
	"testing"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

func TestMediaCapabilities(t *testing.T) {
	all := driver.Capabilities{ImageInput: true, ImageOutput: true, VideoInput: true}
	for _, tc := range []struct {
		protocol string
		want     MediaCapabilities
	}{
		{ProtocolOpenAIChat, MediaCapabilities{ImageInput: true, MaxImagesPerTurn: 64, MaxImageBytes: 10 << 20, MaxImageRequestBytes: 50 << 20}},
		{ProtocolOpenAIResponses, MediaCapabilities{ImageInput: true, MaxImagesPerTurn: 64, MaxImageBytes: 10 << 20, MaxImageRequestBytes: 50 << 20, ImageOutput: true}},
		{ProtocolGeminiGenerate, MediaCapabilities{ImageInput: true, MaxImagesPerTurn: 64, MaxImageBytes: 10 << 20, MaxImageRequestBytes: 20 << 20, VideoInput: true}},
		{ProtocolAnthropicMessages, MediaCapabilities{ImageInput: true, MaxImagesPerTurn: 64, MaxImageBytes: 5 << 20, MaxImageRequestBytes: 32 << 20}},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			dir := managedHome(t)
			managedFile(t, dir, Filename, `{"model":"p/m","provider":{"p":{"protocol":"`+tc.protocol+`","options":{"baseURL":"https://example.invalid"}}}}`)
			in := managedInputs(t, dir)
			resolve := func() *Resolved {
				t.Helper()
				s, err := in.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				r, err := s.Resolve(s.Main)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			if got := resolve().MediaCapabilities(all); got != (MediaCapabilities{}) {
				t.Fatalf("empty catalog enabled media: %+v", got)
			}
			op := Operation{Op: "put_model", ProviderID: "p", ModelKey: "m",
				Fields: Fields{"imageInput": true, "imageOutput": true, "videoInput": true}}
			var err error
			in, err = in.Apply([]Operation{op})
			if err != nil {
				t.Fatal(err)
			}
			r := resolve()
			if !r.ImageInput || !r.ImageOutput || !r.VideoInput || r.MediaCapabilities(all) != tc.want {
				t.Fatalf("model flags lost or incorrect capabilities: %+v", r.MediaCapabilities(all))
			}
			if got := r.MediaCapabilities(driver.Capabilities{}); got != (MediaCapabilities{}) {
				t.Fatalf("driver without media enabled: %+v", got)
			}
		})
	}
}

func TestMediaImageDirectionsAreIndependent(t *testing.T) {
	r := Resolved{Protocol: ProtocolOpenAIResponses, ImageOutput: true}
	caps := driver.Capabilities{ImageInput: true, ImageOutput: true}
	if got := r.MediaCapabilities(caps); got != (MediaCapabilities{ImageOutput: true}) {
		t.Fatalf("output-only model: %+v", got)
	}
	r.ImageInput, caps.ImageOutput = true, false
	if got := r.MediaCapabilities(caps); got != (MediaCapabilities{ImageInput: true, MaxImagesPerTurn: 64, MaxImageBytes: 10 << 20, MaxImageRequestBytes: 50 << 20}) {
		t.Fatalf("input-only driver: %+v", got)
	}
}

func TestDrawingModelBinding(t *testing.T) {
	dir := managedHome(t)
	managedFile(t, dir, Filename, `{"model":"chat/m","provider":{
		"chat":{"protocol":"openai-chat","options":{"baseURL":"https://example.invalid"},"models":{"m":{"imageOutput":true}}},
		"art":{"protocol":"openai-responses","options":{"baseURL":"https://example.invalid"},"models":{"plain":{},"nested/draw":{"imageOutput":true}}},
		"official":{"driver":"codex","executable":"codex"}}}`)
	in := managedInputs(t, dir)
	for _, ref := range []string{"chat/m", "art/plain", "art/missing", "official/m", "art/nested/draw"} {
		edited, err := in.Apply([]Operation{{Op: "set_binding", Slot: RoleImage, Ref: &ref}})
		if ref != "art/nested/draw" {
			if err == nil {
				t.Fatal("invalid image binding accepted", ref)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		s, err := edited.Snapshot()
		if err != nil || s.Roles[RoleImage] != ref {
			t.Fatal("missing image slot", err)
		}
		if _, err := edited.Apply([]Operation{{Op: "put_model", ProviderID: "art", ModelKey: "nested/draw", Fields: Fields{"imageOutput": false}}}); err == nil {
			t.Fatal("bound model lost drawing capability")
		}
	}
}
