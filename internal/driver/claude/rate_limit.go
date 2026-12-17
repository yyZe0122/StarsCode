package claude

import (
	"encoding/json"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/promptlang"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
)

// A notification is retained in history. Report only a rejected request,
// never account state, window details or a provider-supplied reason.
func rateLimitNotice(raw json.RawMessage, lang promptlang.Language) *driver.Notification {
	var info providerconfig.Fields
	if info.UnmarshalJSON(raw) != nil || info["status"] != "rejected" {
		return nil
	}
	return &driver.Notification{Level: "error", Message: lang.Text("Claude Code 请求受到限流", "Claude Code request rate limited")}
}
