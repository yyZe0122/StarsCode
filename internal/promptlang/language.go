// Package promptlang selects StarsCode's built-in prompt text for one call.
package promptlang

import (
	"encoding/json"
	"errors"
)

type Language string

const (
	ZH Language = "zh"
	EN Language = "en"
)

// The zero value denotes an omitted language, including terminal calls.
func (lang Language) Text(zh, en string) string {
	if lang == ZH {
		return zh
	}
	return en
}

// An explicit wire value must be one of the two resolved window languages.
func (lang *Language) UnmarshalJSON(raw []byte) error {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	if Language(value) != ZH && Language(value) != EN {
		return errors.New("invalid prompt language")
	}
	*lang = Language(value)
	return nil
}
