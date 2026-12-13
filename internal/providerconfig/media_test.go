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
		{ProtocolOpenAIChat, MediaCapabilities{ImageInput: true}},
		{ProtocolOpenAIResponses, MediaCapabilities{ImageInput: true, ImageOutput: true}},
		{ProtocolGeminiGenerate, MediaCapabilities{VideoInput: true}},
		{ProtocolAnthropicMessages, MediaCapabilities{}},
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
	if got := r.MediaCapabilities(caps); got != (MediaCapabilities{ImageInput: true}) {
		t.Fatalf("input-only driver: %+v", got)
	}
}
