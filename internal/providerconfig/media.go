package providerconfig

import "github.com/yyZe0122/starscode/v2/internal/driver"

type MediaCapabilities struct {
	ImageInput  bool
	ImageOutput bool
	VideoInput  bool
}

// A dedicated image recipient is always an explicit Native model. Check the
// declaration before resolving credentials, including during offline edits.
func (f File) validImageTarget(ref string) bool {
	id, key, ok := driver.SplitModelRef(ref)
	p, found := f.Provider[id]
	if !ok || !found || p.Driver != "" {
		return false
	}
	model, exists := lookupModel(p.Models, id, key)
	protocol, err := resolveProtocol(p.Protocol, p.Type)
	return exists && err == nil && protocol == ProtocolOpenAIResponses && model.ImageOutput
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
