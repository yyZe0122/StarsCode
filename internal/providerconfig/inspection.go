package providerconfig

import (
	"bytes"
	"errors"
	"net/url"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

var ErrCredentialUnavailable = errors.New("credential_unavailable")

// InspectionTarget holds exactly one saved instance on success. Keep both
// branches inside the host, out of receipts and logs.
type InspectionTarget struct {
	HTTP     *Resolved         `json:"-"`
	Official *OfficialInstance `json:"-"`
}

// InspectionTarget resolves only the selected instance from these revision
// inputs. NewModelList validates the final HTTP target and header policy.
func (in Inputs) InspectionTarget(id string) (InspectionTarget, error) {
	if in.Active == "" {
		return InspectionTarget{}, driver.UnknownProvider
	}
	doc, _, err := decodeObject(in.config)
	if err != nil {
		return InspectionTarget{}, ErrInvalid
	}
	file, err := decodeConfig(in.Active, in.config)
	if err != nil {
		return InspectionTarget{}, ErrInvalid
	}
	p, ok := file.Provider[id]
	if !ok {
		return InspectionTarget{}, driver.UnknownProvider
	}
	providers, _ := doc["provider"].(Fields)
	entry, ok := providers[id].(Fields)
	if !ok || !validID(id) {
		return InspectionTarget{}, ErrInvalid
	}
	if p.Driver != "" {
		return InspectionTarget{Official: &OfficialInstance{
			id: id, driver: p.Driver, executable: p.Executable, acpProfile: p.ACPProfile, env: p.Env,
		}}, nil
	}

	protocol, err := resolveProtocol(p.Protocol, p.Type)
	if err != nil {
		return InspectionTarget{}, ErrInvalid
	}
	// httpShape expects canonical protocol names. Honor the loader's aliases
	// while retaining the exact field and header checks on the decoded object.
	if _, ok := entry["protocol"].(string); ok {
		entry["protocol"] = protocol
	}
	base := strings.TrimSpace(p.Options.BaseURL)
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" ||
		u.User != nil || strings.ContainsAny(base, "?#") || !httpShape(entry) {
		return InspectionTarget{}, ErrInvalid
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return InspectionTarget{}, ErrInvalid
	}
	values := configValues{dir: in.dir, env: env}
	key, err := values.resolve(p.Options.APIKey)
	if err != nil {
		return InspectionTarget{}, ErrCredentialUnavailable
	}
	headers, err := values.resolveMap(p.Options.Headers)
	if err != nil {
		return InspectionTarget{}, ErrCredentialUnavailable
	}
	return InspectionTarget{HTTP: &Resolved{
		Protocol: protocol, BaseURL: base, APIKey: key, Headers: headers,
		AnthropicVersion: strings.TrimSpace(p.Options.AnthropicVersion),
	}}, nil
}
