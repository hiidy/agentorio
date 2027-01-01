//go:build unix

package proc

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lock")
	held, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(path); !errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v", err)
	}
	// 잠금을 물려받은 명령이 프로세스 그룹을 벗어나 살아남아도 Release하면 풀려야 한다.
	c := sh(dir, `set -m; sleep 5 & test -e /dev/fd/3`)
	c.Lock = held
	if err := (Local{}).Run(t.Context(), c); err != nil {
		t.Fatalf("명령이 잠금을 물려받지 못함: %v", err)
	}
	held.Release()
	again, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	again.Release()
}
