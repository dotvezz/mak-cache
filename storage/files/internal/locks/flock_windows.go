//go:build windows

package locks

import (
	"os"

	"golang.org/x/sys/windows"
)

func flock(absPath string, exclusive bool) (*os.File, error) {
	f, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}

	var flags uint32
	if exclusive {
		flags = windows.LOCKFILE_EXCLUSIVE_LOCK
	}

	var ol windows.Overlapped
	err = windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ol)
	if err != nil {
		f.Close()
		return nil, err
	}

	return f, nil
}
