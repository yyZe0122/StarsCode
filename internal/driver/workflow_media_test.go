package driver

import (
	"strings"
	"testing"
)

func TestWorkflowMediaSeedArguments(t *testing.T) {
	const seed = `{"action":"seed","state_seq":"1","outputs":[{"port_id":"picture","type_id":"source","modality":"image"}]}`
	for _, raw := range []string{seed, strings.Replace(seed, "image", "video", 1)} {
		if _, err := ParseWorkflowAction([]byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	for _, field := range []string{"text", "path", "media_id", "sha256", "bytes", "url"} {
		raw := strings.Replace(seed, `"}]}`, `","`+field+`":""}]}`, 1)
		if _, err := ParseWorkflowAction([]byte(raw)); err != InvalidSelection {
			t.Fatalf("accepted seed field %s", field)
		}
	}
}
