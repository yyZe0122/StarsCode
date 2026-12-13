package providerconfig

import "github.com/yyZe0122/starscode/v2/internal/driver"

type MediaCapabilities struct {
	ImageInput  bool
	ImageOutput bool
	VideoInput  bool
}

// MediaCapabilities intersects the bound driver, protocol and model.
// A selected profile can further restrict these capabilities.
func (r *Resolved) MediaCapabilities(caps driver.Capabilities) MediaCapabilities {
	return MediaCapabilities{
		ImageInput:  caps.ImageInput && r.ImageInput && (r.Protocol == ProtocolOpenAIChat || r.Protocol == ProtocolOpenAIResponses),
		ImageOutput: caps.ImageOutput && r.ImageOutput && r.Protocol == ProtocolOpenAIResponses,
		VideoInput:  caps.VideoInput && r.VideoInput && r.Protocol == ProtocolGeminiGenerate,
	}
}
