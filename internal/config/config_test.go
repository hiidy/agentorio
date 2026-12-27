package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, src string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, File), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLoad(t *testing.T) {
	c, err := Load(t.TempDir())
	if err != nil || c.Worker[0] != "claude" || c.Timeout != 30*time.Minute {
		t.Errorf("기본값: %+v, %v", c, err)
	}

	c, err = Load(write(t, `{"worker":["codex","exec","-"],"timeout":"5m","protected":["ci/"]}`))
	if err != nil || !slices.Equal(c.Worker, []string{"codex", "exec", "-"}) || c.Timeout != 5*time.Minute || !slices.Equal(c.Protected, []string{"ci/"}) {
		t.Errorf("got %+v, %v", c, err)
	}
	if c.Resume != nil {
		t.Errorf("worker를 바꿨는데 Claude의 resume이 남음: %v", c.Resume)
	}

	c, err = Load(write(t, `{"reviewer":[],"risky":["core/"]}`))
	if err != nil || len(c.Reviewer) != 0 || !slices.Contains(c.Risky, "core/") || !slices.Contains(c.Risky, "go.mod") {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestLoadErrors(t *testing.T) {
	for src, want := range map[string]string{
		`{"wroker":["x"]}`: "wroker",
		`{"worker":[]}`:    "worker가 비어",
		`{"worker":["claude","--session-id","{session}"]}`: "resume",
		`{"reviewer":["agy"]}`:                             "{prompt}",
		`{"risky":["[x"]}`:                                 "risky",
		`{"timeout":"30"}`:                                 "timeout",
		`{"timeout":"-1m"}`:                                "timeout",
	} {
		if _, err := Load(write(t, src)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, %q가 들어 있어야 함", src, err, want)
		}
	}
}
