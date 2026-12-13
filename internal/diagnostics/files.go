package diagnostics

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
)

var errLogFiles = errors.New("diagnostics: storage unavailable")

// logFiles holds writer.lock from before recovery until the writer has closed
// its last segment. The lock file stays in place across restarts.
type logFiles struct {
	dir  string
	lock *os.File
}

// openLogFiles takes the persistent endpoint's existing canonical config dir.
func openLogFiles(configDir string) (*logFiles, error) {
	if !filepath.IsAbs(configDir) || checkLogDir(configDir, false) != nil {
		return nil, errLogFiles
	}
	dir := configDir
	for _, name := range []string{"platform", "v2", "logs"} {
		dir = filepath.Join(dir, name)
		private := name == "logs"
		err := checkLogDir(dir, private)
		if errors.Is(err, os.ErrNotExist) {
			if private {
				err = mkdirLogs(dir)
			} else {
				// The two shared parents can also be created by other stores.
				err = os.Mkdir(dir, 0o700)
			}
			if err == nil || errors.Is(err, os.ErrExist) {
				err = checkLogDir(dir, private)
			}
		}
		if err != nil {
			return nil, errLogFiles
		}
	}
	lock, err := openLogFile(filepath.Join(dir, "writer.lock"), os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, errLogFiles
	}
	if err := lockWriter(lock); err != nil {
		_ = lock.Close()
		return nil, errLogFiles
	}
	return &logFiles{dir: dir, lock: lock}, nil
}

func (f *logFiles) Close() error {
	if f.lock == nil {
		return nil
	}
	err := unlockWriter(f.lock)
	closeErr := f.lock.Close()
	f.lock = nil
	if err != nil || closeErr != nil {
		return errLogFiles
	}
	return nil
}

type segmentMode int

const (
	segmentRead segmentMode = iota
	segmentAppend
	segmentCreate
)

// Readers start at zero. The single writer starts at EOF and can truncate
// an incomplete tail during recovery. After Truncate, seek to the new end.
func (f *logFiles) openSegment(first int64, mode segmentMode) (*os.File, error) {
	if f.lock == nil || first < 1 {
		return nil, errLogFiles
	}
	var flags int
	switch mode {
	case segmentRead:
		flags = os.O_RDONLY
	case segmentAppend:
		flags = os.O_RDWR
	case segmentCreate:
		flags = os.O_RDWR | os.O_CREATE | os.O_EXCL
	default:
		return nil, errLogFiles
	}
	path := filepath.Join(f.dir, "diag-"+strconv.FormatInt(first, 10)+".jsonl")
	file, err := openLogFile(path, flags)
	if err != nil {
		return nil, errLogFiles
	}
	if mode == segmentAppend {
		if _, err := file.Seek(0, io.SeekEnd); err != nil {
			_ = file.Close()
			return nil, errLogFiles
		}
	}
	return file, nil
}
