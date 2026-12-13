package providerconfig

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

var ErrConflict = errors.New("config_conflict")

// publish installs just one file. A second read before the rename also catches
// a completed external edit while we were preparing the candidate.
func (in Inputs) publish(name string, data []byte, init bool) (Inputs, error) {
	path := filepath.Join(in.dir, name)
	if err := checkTarget(in.dir, true); err != nil {
		return in, err
	}
	tmp, err := privateTemp(in.dir)
	if err != nil {
		return in, err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return in, err
	}
	current, err := ReadInputs(in.dir)
	if err != nil {
		return in, err
	}
	if init && current.Active != "" {
		return in, ErrExists
	}
	if current.Active != in.Active || (in.env == nil) != (current.env == nil) ||
		!bytes.Equal(in.config, current.config) || !bytes.Equal(in.env, current.env) {
		return in, ErrConflict
	}
	if init {
		// Atomic no-replace publication; the private temporary name is removed
		// on return. No access to any official account directories is needed.
		err = os.Link(tmp.Name(), path)
		if errors.Is(err, os.ErrExist) {
			return in, ErrExists
		}
	} else {
		if err = checkTarget(path, false); err != nil {
			return in, err
		}
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return in, err
	}
	if name == EnvFilename {
		in.env = data
	} else {
		in.Active, in.config = name, data
	}
	return in, nil
}
