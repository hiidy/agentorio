//go:build unix

package proc

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func sh(dir, script string) Cmd {
	return Cmd{Dir: dir, Args: []string{"sh", "-c", script}, Log: filepath.Join(dir, "log")}
}

func TestRunCapturesOutput(t *testing.T) {
	dir := t.TempDir()
	c := sh(dir, "cat; echo err >&2; exit 3")
	c.Stdin = filepath.Join(dir, "in")
	if err := os.WriteFile(c.Stdin, []byte("in\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Local{}.Run(t.Context(), c)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Errorf("err = %v, 종료 코드 3이어야 함", err)
	}
	if got, _ := os.ReadFile(c.Log); string(got) != "in\nerr\n" {
		t.Errorf("log = %q", got)
	}
}

func TestRunKillsChildren(t *testing.T) {
	tests := map[string]struct {
		script  string
		timeout time.Duration
		want    error
	}{
		"제한 시간 초과": {"sleep 60 & echo $! > pid; wait", 500 * time.Millisecond, context.DeadlineExceeded},
		"정상 종료":    {"sleep 60 & echo $! > pid", 10 * time.Second, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), tt.timeout)
			defer cancel()
			start := time.Now()
			if err := (Local{}).Run(ctx, sh(dir, tt.script)); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
			if d := time.Since(start); d > 8*time.Second {
				t.Errorf("%v나 걸림", d)
			}
			data, err := os.ReadFile(filepath.Join(dir, "pid"))
			if err != nil {
				t.Fatal(err)
			}
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatal(err)
			}
			// 종료된 프로세스가 회수될 때까지 잠깐 걸릴 수 있다.
			for range 100 {
				if syscall.Kill(pid, 0) != nil {
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Errorf("자식 프로세스 %d가 남음", pid)
		})
	}
}
