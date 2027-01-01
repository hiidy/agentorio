package proc

import (
	"errors"
	"os"
)

// ErrLocked는 다른 orio나 그 orio가 띄운 에이전트가 아직 잠금을 쥐고 있다는 뜻이다.
var ErrLocked = errors.New("이미 진행 중입니다")

// Lock은 작업을 진행하는 동안 쥐는 파일 잠금이다. 프로세스가 갑자기 죽어도 운영체제가 푼다.
// Cmd.Lock으로 넘기면 명령도 함께 쥐므로, orio만 죽고 에이전트가 남은 것도 알 수 있다.
type Lock struct{ file *os.File }

// TryLock은 기다리지 않고 잠근다. 이미 잠겨 있으면 ErrLocked다.
func TryLock(path string) (*Lock, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return &Lock{f}, nil
}

// Release는 잠금을 푼다. 명령이 남긴 프로세스가 파일을 아직 열고 있어도 풀린다.
func (l *Lock) Release() {
	unlockFile(l.file)
	l.file.Close()
}
