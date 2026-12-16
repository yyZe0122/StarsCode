package driver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProfileRef(t *testing.T) {
	ref := ProfileRef{Scope: WorkspaceScope, ProfileID: "a" + strings.Repeat("_0-", 21), Revision: strings.Repeat("a0", 32)}
	raw, err := json.Marshal(ref)
	var got ProfileRef
	if err != nil || json.Unmarshal(raw, &got) != nil || got != ref || !got.Valid() {
		t.Fatalf("reference round trip: %+v, %v", got, err)
	}
	for _, id := range []string{"A", "0x", "../x", "a/b", "主代理", " 設計 / 🪐 ", strings.Repeat("🪐", 64)} {
		if !ValidProfileID(id) || ValidMachineID(id) {
			t.Errorf("expected user-defined but not machine ID %q", id)
		}
	}
	for _, id := range []string{"", " \u3000", "\xff", "x\n", ref.ProfileID + "a", strings.Repeat("🪐", 65)} {
		if ValidProfileID(id) {
			t.Errorf("accepted profile_id %q", id)
		}
	}
	for _, rev := range []string{"", "absent", ref.Revision[1:], strings.ToUpper(ref.Revision), ref.Revision + "0"} {
		if ValidProfileRevision(rev) {
			t.Errorf("accepted revision %q", rev)
		}
	}
	for _, bad := range []string{
		`null`, `{}`, string(raw) + `{}`,
		strings.Replace(string(raw), "workspace", "other", 1),
		strings.Replace(string(raw), "profile_id", "Profile_ID", 1),
		strings.Replace(string(raw), `"scope":`, `"scope":"project","\u0073cope":`, 1),
		strings.Replace(string(raw), `"revision":`, `"prompt":"","revision":`, 1),
	} {
		if err := json.Unmarshal([]byte(bad), &got); err == nil || got != ref {
			t.Errorf("accepted invalid reference or changed receiver: %s", bad)
		}
	}
}
