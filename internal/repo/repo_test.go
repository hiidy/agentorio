package repo

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func newRepo(t *testing.T) Repo {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, who := range []string{"AUTHOR", "COMMITTER"} {
		t.Setenv("GIT_"+who+"_NAME", "test")
		t.Setenv("GIT_"+who+"_EMAIL", "test@example.com")
	}
	dir := t.TempDir()
	if _, err := git(dir, "init", "-q", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "a.txt", "one\n")
	if err := CommitAll(dir, "init"); err != nil {
		t.Fatal(err)
	}
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func wantErr(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, %q가 들어 있어야 함", err, want)
	}
}

func TestCreateIsolatesTask(t *testing.T) {
	r := newRepo(t)
	base, err := r.Create("T1")
	if err != nil {
		t.Fatal(err)
	}
	wt := r.Worktree("T1")
	write(t, wt, "a.txt", "two\nthree\n")
	write(t, wt, "한글 이름.txt", "x\n")
	if err := CommitAll(wt, "T1"); err != nil {
		t.Fatal(err)
	}
	head, _ := Head(wt)
	got, err := Changes(wt, base, head)
	want := []Change{{"a.txt", 2, 1}, {"한글 이름.txt", 1, 0}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Changes = %+v, %v, want %+v", got, err, want)
	}
	if dirty, err := Dirty(r.Root); err != nil || dirty {
		t.Errorf("원래 저장소가 바뀌었음: %v, %v", dirty, err)
	}
	_, err = r.Create("T1")
	wantErr(t, err, "이전 결과가 남아")
}

func TestRemoveKeepsWork(t *testing.T) {
	r := newRepo(t)
	if _, err := r.Create("T1"); err != nil {
		t.Fatal(err)
	}
	wt := r.Worktree("T1")
	write(t, wt, "b.txt", "b\n")
	wantErr(t, r.Remove("T1", false), "커밋하지 않은")
	if err := CommitAll(wt, "T1"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, r.Remove("T1", false), "합쳐지지 않았")
	if _, err := git(r.Root, "merge", "-q", Branch("T1")); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove("T1", false); err != nil {
		t.Error(err)
	}
	wantErr(t, r.Remove("T1", false), "없습니다")
}

func TestRemoveForce(t *testing.T) {
	r := newRepo(t)
	if _, err := r.Create("T1"); err != nil {
		t.Fatal(err)
	}
	write(t, r.Worktree("T1"), "b.txt", "b\n")
	if err := r.Remove("T1", true); err != nil {
		t.Fatal(err)
	}
	if r.exists("T1") {
		t.Error("worktree나 브랜치가 남음")
	}
}
