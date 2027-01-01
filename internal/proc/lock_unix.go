//go:build unix

package proc

import (
	"errors"
	"os"
	"syscall"
)

// CanLock이 false면 중단된 작업과 진행 중인 작업을 구분할 수 없다.
const CanLock = true

func lockFile(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return ErrLocked
	}
	return err
}

func unlockFile(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
