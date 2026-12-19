package core

import (
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// The local-command version identifies the host contract. An agent's
// self-reported name and version are neither required nor binding evidence.
type acpProfileRecord struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

var v2LocalACP = acpProfileRecord{Name: v2LocalCommand, Version: "1"}

func (p acpProfileRecord) localCommand() bool { return p == v2LocalACP }

func (p *acpProfileRecord) UnmarshalJSON(raw []byte) error {
	return decodeRecordFields(raw, map[string]any{"name": &p.Name, "version": &p.Version}, nil)
}

// encoding/json replaces malformed Unicode escapes, which could otherwise
// cause distinct session IDs to decode to the same reference.
func losslessBackendRef(raw []byte, ref string) bool {
	if !utf8.Valid(raw) {
		return false
	}
	if !strings.ContainsRune(ref, utf8.RuneError) {
		return true
	}
	for i := 1; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		code, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if !utf16.IsSurrogate(rune(code)) {
			continue
		}
		if code >= 0xdc00 || i+6 >= len(raw)-1 || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}
