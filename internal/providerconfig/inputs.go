package providerconfig

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/injectscan"
	"github.com/yyZe0122/starscode/v2/internal/modelcatalog"
	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

const maxConfigBytes = 1 << 20

var (
	ErrUnsafe     = errors.New("config_unsafe")
	ErrInvalid    = errors.New("config_invalid")
	ErrInUse      = errors.New("config_in_use")
	ErrExists     = errors.New("config_exists")
	ErrCredential = errors.New("credential_invalid")
	ErrShared     = errors.New("credential_in_use")
	errDuplicate  = errors.New("duplicate_key")
)

// Inputs owns the exact, unexpanded bytes used for a revision. A nil slice
// means the file was absent, distinct from a present zero-length file.
type Inputs struct {
	dir            string
	Active         string
	config, env    []byte
	observeCatalog modelcatalog.LoadObserver
	observeScan    injectscan.Observer
}

// OpenActive never follows a redirected leaf or falls back on access errors.
// A nil file means both candidates were absent.
func OpenActive(dir string) (*os.File, error) {
	for _, name := range []string{LocalFilename, Filename} {
		file, err := openLeaf(filepath.Join(dir, name))
		if err != nil || file != nil {
			return file, err
		}
	}
	return nil, nil
}

func openLeaf(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || redirected(info) {
		return nil, fmt.Errorf("%w: expected a regular file at %s", ErrUnsafe, path)
	}
	return os.Open(path)
}

func ReadInputs(dir string) (Inputs, error) {
	return ReadInputsWithObservers(dir, nil, nil)
}

// ReadInputsWithObservers binds callbacks to validation and snapshot construction.
// Reading revision inputs alone neither loads a catalog nor scans commands.
func ReadInputsWithObservers(dir string, catalog modelcatalog.LoadObserver, scan injectscan.Observer) (Inputs, error) {
	in := Inputs{dir: dir, observeCatalog: catalog, observeScan: scan}
	file, err := OpenActive(dir)
	if err != nil {
		return in, err
	}
	if file != nil {
		in.Active = filepath.Base(file.Name())
		in.config, err = io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
		file.Close()
		if err != nil {
			return in, err
		}
		if len(in.config) > maxConfigBytes {
			return in, providerapi.WithFailure(ErrInvalid, configProblem(in.Active, "invalid_fields", maxConfigBytes+1))
		}
	}
	file, err = openLeaf(filepath.Join(dir, EnvFilename))
	if err == nil && file != nil {
		in.env, err = io.ReadAll(file)
		file.Close()
	}
	return in, err
}

func (in Inputs) Revision(key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(in.Active + "\x00"))
	for _, b := range [][]byte{in.config, in.env} {
		if b == nil {
			mac.Write([]byte{0})
			continue
		}
		mac.Write([]byte{1})
		mac.Write(binary.BigEndian.AppendUint64(nil, uint64(len(b))))
		mac.Write(b)
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func (in Inputs) Snapshot() (*Snapshot, error) {
	return in.snapshot(false)
}

// SelectionSnapshot allows local admission to verify the actual recipient
// even if the configured default or an auxiliary provider is unavailable.
func (in Inputs) SelectionSnapshot() (*Snapshot, error) {
	return in.snapshot(true)
}

// ResumeSnapshot validates the selected recipient at use time.
func (in Inputs) ResumeSnapshot() (*Snapshot, error) {
	return in.snapshot(true)
}

// ReferencesCurrent checks the inputs outside the disk revision. A changed
// process override or referenced file must not reuse an old resolved secret.
func (in Inputs) ReferencesCurrent(s *Snapshot) bool {
	if len(s.references) == 0 {
		return true
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return false
	}
	values := configValues{dir: in.dir, env: env}
	for key, old := range s.references {
		value, err := values.lookup(key)
		// An optional provider can remain unavailable across turns. Only a
		// change in its resolved value or failure changes the candidate.
		if value != old.value || (err == nil) != (old.err == nil) || err != nil && err.Error() != old.err.Error() {
			return false
		}
	}
	return true
}

func (in Inputs) snapshot(forSelection bool) (*Snapshot, error) {
	doc, pos, err := decodeObject(in.config)
	if err != nil {
		return nil, providerapi.WithFailure(ErrInvalid, in.parseProblem(err, pos))
	}
	path := filepath.Join(in.dir, in.Active)
	file, err := decodeConfigFields(path, in.config, doc)
	if err != nil {
		return nil, providerapi.WithFailure(err, in.invalidFields(err))
	}
	env, err := parseEnv(bytes.NewReader(in.env), EnvFilename)
	if err != nil {
		return nil, providerapi.WithFailure(err, configProblem(EnvFilename, "invalid_env", 0))
	}
	s, err := in.buildSnapshot(path, file, env, forSelection)
	if err != nil && providerapi.FailureOf(err) == nil {
		return nil, providerapi.WithFailure(err, in.invalidFields(err))
	}
	return s, err
}

// Fields is a sparse edit. Numbers stay as json.Number until the final
// candidate is type checked, including values outside float64 precision.
type Fields map[string]any

// DisallowUnknownFields still accepts case-folded aliases. Check the original
// keys against the wire tags before handing a File to any consumer. Map keys
// (instance IDs, model IDs, headers, etc.) retain their own spelling rules.
func exactConfigKeys(obj Fields, typ reflect.Type) error {
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	for key, value := range obj {
		var child reflect.Type
		switch typ.Kind() {
		case reflect.Map:
			child = typ.Elem()
		case reflect.Struct:
			for i := range typ.NumField() {
				field := typ.Field(i)
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				if name != "" && name == key {
					child = field.Type
					break
				}
			}
			if child == nil {
				return atField(fmt.Errorf("json: unknown field %q", key), key)
			}
		default:
			// The typed decoder diagnoses shape errors.
			return nil
		}
		if nested, ok := value.(Fields); ok {
			if err := exactConfigKeys(nested, child); err != nil {
				return atField(err, key)
			}
		}
	}
	return nil
}

func (f *Fields) UnmarshalJSON(data []byte) error {
	object, _, err := decodeObject(data)
	if err != nil {
		return ErrInvalid
	}
	*f = object
	return nil
}

func decodeObject(data []byte) (Fields, int64, error) {
	if len(data) > maxConfigBytes {
		return nil, maxConfigBytes + 1, ErrInvalid
	}
	if !json.Valid(data) {
		var raw json.RawMessage
		if syntax, ok := errors.AsType[*json.SyntaxError](json.Unmarshal(data, &raw)); ok {
			return nil, max(1, syntax.Offset), syntax
		}
	}
	if !driver.ValidJSONUnicode(data) {
		return nil, 1, ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	value, err := readValue(dec)
	if err == nil {
		err = requireEOF(dec)
	}
	if err != nil {
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return nil, syntax.Offset, err
		}
		return nil, max(1, dec.InputOffset()), err
	}
	obj, ok := value.(Fields)
	if !ok {
		return nil, 1, ErrInvalid
	}
	return obj, 0, nil
}

// The standard decoder otherwise silently keeps the last occurrence of a
// duplicate key, making a targeted edit ambiguous.
func readValue(d *json.Decoder) (any, error) {
	tok, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch tok {
	case json.Delim('{'):
		obj := Fields{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			name := key.(string)
			if _, exists := obj[name]; exists {
				return nil, errDuplicate
			}
			obj[name], err = readValue(d)
			if err != nil {
				return nil, err
			}
		}
		_, err = d.Token()
		return obj, err
	case json.Delim('['):
		items := []any{}
		for d.More() {
			item, err := readValue(d)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		_, err = d.Token()
		return items, err
	default:
		return tok, nil
	}
}
