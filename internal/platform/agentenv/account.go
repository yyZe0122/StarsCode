package agentenv

import (
	"regexp"
	"strings"
)

// Account contains only display values. Neither the raw address nor any
// workspace, user ID or credential is part of a driver result.
type Account struct {
	State, AuthType, Plan, MaskedEmail string
}

func (Account) String() string     { return "Account{redacted}" }
func (a Account) GoString() string { return a.String() }

var emailDomain = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)

func MaskEmail(email string) string {
	user, domain, ok := strings.Cut(email, "@")
	if !ok || user == "" || strings.Contains(user, "*") || !emailDomain.MatchString(domain) {
		return ""
	}
	first := ""
	if len(user) > 1 && strings.ContainsAny(user[:1], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") {
		first = user[:1]
	}
	return first + "***@" + domain
}
