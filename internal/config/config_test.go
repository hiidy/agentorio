package config

import (
	"os"
	"path/filepath"
	"reflect"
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
	want := Config{Worker: []string{"codex", "exec", "-"}, Timeout: 5 * time.Minute, Protected: []string{"ci/"}}
	if err != nil || !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v, %v\nwant %+v", c, err, want)
	}
}

func TestLoadErrors(t *testing.T) {
	for src, want := range map[string]string{
		`{"wroker":["x"]}`:  "wroker",
		`{"worker":[]}`:     "worker가 비어",
		`{"timeout":"30"}`:  "timeout",
		`{"timeout":"-1m"}`: "timeout",
	} {
		if _, err := Load(write(t, src)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, %q가 들어 있어야 함", src, err, want)
		}
	}
}
