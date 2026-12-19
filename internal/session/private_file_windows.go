package session

import (
	"golang.org/x/sys/windows"
	"os"
)

func replacePrivateFile(from, to string) error {
	source, err := windowsPath(from)
	if err != nil {
		return err
	}
	target, err := windowsPath(to)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
	}
	return nil
}
