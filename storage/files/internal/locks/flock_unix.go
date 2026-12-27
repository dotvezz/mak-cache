//go:build unix

package locks

import (
	"errors"
	"os"
	"syscall"
)

func flock(absPath string, exclusive bool) (*os.File, error) {
	f, err := os.OpenFile(absPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}

	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}

	for {
		err = syscall.Flock(int(f.Fd()), how)
		if err != nil && !errors.Is(err, syscall.EINTR) {
			f.Close()
		}
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}

	return f, err
}
