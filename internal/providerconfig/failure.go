package providerconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/yyZe0122/starscode/v2/pkg/providerapi"
)

var ErrInstanceDisabled = providerapi.WithFailure(ErrInvalid, providerapi.NewFailure("instance_disabled"))

func configProblem(file, code string, offset int64) *providerapi.Failure {
	f := providerapi.NewFailure(code)
	f.File, f.Offset = filepath.Base(file), offset
	if !f.Valid() {
		return providerapi.NewFailure("config_invalid")
	}
	return f
}

// Byte positions are 1-based, in the original file, never a re-encoding.
// For field-level errors point to the exact declaration key. Missing keys
// have no byte offset and are not attributed to another field.
func fieldPosition(data []byte, path ...string) int64 {
	var base int64
	for i, want := range path {
		d := json.NewDecoder(bytes.NewReader(data))
		if t, err := d.Token(); err != nil || t != json.Delim('{') {
			return 0
		}
		found := false
		for d.More() {
			name, err := d.Token()
			if err != nil {
				return 0
			}
			if name == want && i == len(path)-1 {
				return base + d.InputOffset()
			}
			var raw json.RawMessage
			if d.Decode(&raw) != nil {
				return 0
			}
			if name == want {
				base += d.InputOffset() - int64(len(raw))
				data = raw
				found = true
				break
			}
		}
		if !found {
			return 0
		}
	}
	return 0
}

type fieldProblem struct {
	error
	path []string
}

func (e fieldProblem) Unwrap() error { return e.error }

// Keep JSON keys verbatim. A display path can quote or normalize a key and
// cannot be parsed back into the declaration that failed validation.
func atField(err error, path ...string) error {
	if field, ok := errors.AsType[fieldProblem](err); ok {
		path = append(path, field.path...)
	}
	return fieldProblem{err, path}
}

func fieldFallback(err error, path ...string) error {
	if _, ok := errors.AsType[fieldProblem](err); ok {
		return err
	}
	return atField(err, path...)
}

func (in Inputs) invalid(path ...string) error {
	return providerapi.WithFailure(ErrInvalid, configProblem(in.Active, "invalid_fields", fieldPosition(in.config, path...)))
}

// Local validation keeps its human-readable cause. Core only projects the
// structured failure and never serializes the cause or its field path.
type locatedProblem struct {
	error
	failure *providerapi.Failure
}

func (e locatedProblem) Unwrap() error                           { return e.error }
func (e locatedProblem) StructuredFailure() *providerapi.Failure { return e.failure }

func (in Inputs) locate(err error) error {
	if err == nil || providerapi.FailureOf(err) != nil {
		return err
	}
	return locatedProblem{err, in.invalidFields(err)}
}

func (in Inputs) invalidFields(err error) *providerapi.Failure {
	var pos int64
	if field, ok := errors.AsType[fieldProblem](err); ok {
		pos = fieldPosition(in.config, field.path...)
	} else if problem, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && problem.Struct == "File" {
		pos = problem.Offset
	} else if doc, _, decodeErr := decodeObject(in.config); decodeErr == nil {
		for key := range doc {
			switch key {
			case "$schema", "provider", "model", "models", "roles", "chat", "mcp":
				continue
			}
			pos = fieldPosition(in.config, key)
			break
		}
	}
	return configProblem(in.Active, "invalid_fields", pos)
}

func (in Inputs) parseProblem(err error, pos int64) *providerapi.Failure {
	code := "invalid_json"
	if errors.Is(err, errDuplicate) {
		code = "duplicate_key"
	}
	return configProblem(in.Active, code, pos)
}

func (in Inputs) credentialProblem(id, key string) *providerapi.Failure {
	return configProblem(in.Active, "credential_missing", fieldPosition(in.config, "provider", id, "options", key))
}
