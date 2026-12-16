package providerconfig

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
)

type ruleIndex map[string]map[string]string

func parseRuleIndex(text string) (ruleIndex, error) {
	if !driver.ValidJSONUnicode([]byte(text)) {
		return nil, errors.New("invalid Unicode in rules index")
	}
	index := make(ruleIndex)
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if err := decodeRuleIndex(d, index); err != nil {
		offset := d.InputOffset()
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) && syntax.Offset > 0 {
			offset = min(syntax.Offset-1, int64(len(text)))
		}
		return nil, fmt.Errorf("line %d: %w", 1+strings.Count(text[:offset], "\n"), err)
	}
	// Locate the first trailing byte before Token advances or reports a scanner-relative offset.
	end := d.InputOffset()
	if _, err := d.Token(); err != io.EOF {
		tail := strings.TrimLeft(text[end:], " \t\r\n")
		line := 1 + strings.Count(text[:len(text)-len(tail)], "\n")
		if err != nil {
			return nil, fmt.Errorf("line %d: unexpected data after rules index: %w", line, err)
		}
		return nil, fmt.Errorf("line %d: unexpected data after rules index", line)
	}
	return index, nil
}

func decodeRuleIndex(d *json.Decoder, index ruleIndex) error {
	if err := expectIndexObject(d); err != nil {
		return err
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		name := token.(string)
		if name != "provider" && name != "model" && name != "role" || index[name] != nil {
			return errors.New("unknown or repeated index field")
		}
		index[name] = make(map[string]string)
		if err := decodeRuleAliases(d, index[name]); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	_, err := d.Token()
	return err
}

func decodeRuleAliases(d *json.Decoder, aliases map[string]string) error {
	if err := expectIndexObject(d); err != nil {
		return err
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		key := token.(string)
		if aliases[key] != "" {
			return errors.New("repeated selection key")
		}
		value, err := d.Token()
		if err != nil {
			return err
		}
		alias, ok := value.(string)
		if !ok || !driver.ValidRuleAlias(alias) {
			return errors.New("invalid rule directory alias")
		}
		aliases[key] = alias
	}
	_, err := d.Token()
	return err
}

func expectIndexObject(d *json.Decoder) error {
	token, err := d.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("expected an object")
	}
	return nil
}
