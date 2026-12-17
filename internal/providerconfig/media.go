package providerconfig

import (
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

type MediaCapabilities struct {
	ImageInput           bool
	MaxImagesPerTurn     int
	MaxImageBytes        int
	MaxImageRequestBytes int
	ImageOutput          bool
	VideoInput           bool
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

// DriverMedia applies the host ceilings even to independent official drivers.
func DriverMedia(caps driver.Capabilities) MediaCapabilities {
	return MediaCapabilities{
		ImageInput:           caps.ImageInput && caps.MaxImagesPerTurn > 0 && caps.MaxImageBytes > 0,
		MaxImagesPerTurn:     min(caps.MaxImagesPerTurn, providerapi.MaxImagesPerTurn),
		MaxImageBytes:        min(caps.MaxImageBytes, providerapi.MaxInputImageBytes),
		MaxImageRequestBytes: caps.MaxImageRequestBytes,
	}
}

// ProtocolImageLimits defines local ceilings for inline requests. The final
// encoder must also check the complete request including history and tools.
func ProtocolImageLimits(protocol string) (imageBytes, requestBytes int) {
	switch protocol {
	case ProtocolOpenAIChat, ProtocolOpenAIResponses:
		return providerapi.MaxInputImageBytes, 50 << 20
	case ProtocolAnthropicMessages:
		return 5 << 20, 32 << 20
	case ProtocolGeminiGenerate:
		return providerapi.MaxInputImageBytes, 20 << 20
	}
	return 0, 0
}

// MediaCapabilities intersects the bound driver, protocol and model.
// A selected profile can further restrict these capabilities.
func (r *Resolved) MediaCapabilities(caps driver.Capabilities) MediaCapabilities {
	var m MediaCapabilities
	imageBytes, requestBytes := ProtocolImageLimits(r.Protocol)
	if caps.ImageInput && r.ImageInput && imageBytes > 0 {
		// Native has host defaults. An independent official driver must
		// explicitly declare its limits when opting into image input.
		if caps.MaxImagesPerTurn == 0 {
			caps.MaxImagesPerTurn = providerapi.MaxImagesPerTurn
		}
		if caps.MaxImageBytes == 0 {
			caps.MaxImageBytes = providerapi.MaxInputImageBytes
		}
		m = DriverMedia(caps)
		m.MaxImageBytes = min(m.MaxImageBytes, imageBytes)
		if m.MaxImageRequestBytes == 0 || requestBytes < m.MaxImageRequestBytes {
			m.MaxImageRequestBytes = requestBytes
		}
	}
	m.ImageOutput = caps.ImageOutput && r.ImageOutput && r.Protocol == ProtocolOpenAIResponses
	m.VideoInput = caps.VideoInput && r.VideoInput && r.Protocol == ProtocolGeminiGenerate
	return m
}
