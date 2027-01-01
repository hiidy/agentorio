// Package repo는 git 명령으로 작업별 worktree와 커밋을 다룬다.
package repo

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// StateDir은 worktree와 로그를 두는 디렉터리다.
const StateDir = ".agentorio"

// Repo는 사용자가 작업 중인 git 저장소다.
type Repo struct{ Root string }

// Change는 파일 하나의 변경량이다. 바이너리 파일의 줄 수는 0이다.
type Change struct {
	Path           string
	Added, Deleted int
	Binary         bool
}

// Open은 dir이 속한 저장소를 연다.
func Open(dir string) (Repo, error) {
	root, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return Repo{}, fmt.Errorf("git 저장소 안에서 실행하세요: %w", err)
	}
	return Repo{Root: root}, nil
}

// Branch는 작업이 쓰는 브랜치 이름이다.
func Branch(id string) string { return "task/" + id }

// Worktree는 작업이 쓰는 worktree 경로다.
func (r Repo) Worktree(id string) string {
	return filepath.Join(r.Root, StateDir, "worktrees", id)
}

// LogDir은 작업의 로그 경로다.
func (r Repo) LogDir(id string) string {
	return filepath.Join(r.Root, StateDir, "logs", id)
}

// DB는 작업 상태와 메일을 두는 SQLite 파일이다.
func (r Repo) DB() string { return filepath.Join(r.Root, StateDir, "orio.db") }

// LockFile은 작업을 진행하는 orio가 잠그는 파일이다.
func (r Repo) LockFile(id string) string { return filepath.Join(r.Root, StateDir, "locks", id) }

// InitState는 상태 디렉터리를 만든다.
func (r Repo) InitState() error {
	state := filepath.Join(r.Root, StateDir)
	if err := os.MkdirAll(filepath.Join(state, "locks"), 0o755); err != nil {
		return err
	}
	// 사용자의 .gitignore를 고치지 않고 상태 디렉터리가 스스로를 무시하게 한다.
	return os.WriteFile(filepath.Join(state, ".gitignore"), []byte("*\n"), 0o644)
}

// CheckIdentity는 에이전트를 돌리기 전에 커밋을 만들 수 있는지 확인한다.
func (r Repo) CheckIdentity() error {
	if _, err := git(r.Root, "var", "GIT_AUTHOR_IDENT"); err != nil {
		return fmt.Errorf("커밋 작성자가 없습니다. git config user.name과 user.email을 설정하세요: %w", err)
	}
	return nil
}

// Create는 현재 HEAD에서 작업 브랜치와 worktree를 만들고 기준 커밋을 돌려준다.
func (r Repo) Create(id string) (base string, err error) {
	base, err = Head(r.Root)
	if err != nil {
		return "", fmt.Errorf("기준으로 삼을 커밋이 없습니다. 먼저 커밋을 하나 만드세요: %w", err)
	}
	if r.Exists(id) {
		return "", fmt.Errorf("%s의 이전 결과가 남아 있습니다. 확인한 뒤 'orio clean %s'로 지우세요", id, id)
	}
	if err := r.InitState(); err != nil {
		return "", err
	}
	_, err = git(r.Root, "worktree", "add", "-q", "-b", Branch(id), r.Worktree(id), base)
	return base, err
}

// Snapshot은 commit을 읽는 데 쓰는 일회용 worktree를 만든다. 다 쓰면 remove를 부른다.
func (r Repo) Snapshot(id, commit string) (dir string, remove func() error, err error) {
	dir = r.Worktree(id) + ".review" // 작업 ID에는 점을 쓸 수 없어 겹치지 않는다
	remove = func() error {
		_, err := git(r.Root, "worktree", "remove", "--force", dir)
		return err
	}
	if isDir(dir) { // 지난번에 중단되어 남은 것
		if err := remove(); err != nil {
			return "", nil, err
		}
	}
	_, err = git(r.Root, "worktree", "add", "-q", "--detach", dir, commit)
	return dir, remove, err
}

// Remove는 worktree와 브랜치를 지운다. force가 아니면 잃을 작업이 있을 때 거부한다.
func (r Repo) Remove(id string, force bool) error {
	if !r.Exists(id) {
		return fmt.Errorf("%s의 worktree나 브랜치가 없습니다", id)
	}
	wt, branch := r.Worktree(id), Branch(id)
	hasTree := isDir(wt)
	hasBranch := r.hasBranch(id)
	if !force {
		if hasTree {
			if dirty, err := Dirty(wt); err != nil {
				return err
			} else if dirty {
				return fmt.Errorf("%s에 커밋하지 않은 변경이 있습니다. 버리려면 --force를 붙이세요", id)
			}
		}
		if hasBranch {
			if _, err := git(r.Root, "merge-base", "--is-ancestor", branch, "HEAD"); err != nil {
				return fmt.Errorf("%s가 현재 브랜치에 합쳐지지 않았습니다. 버리려면 --force를 붙이세요", branch)
			}
		}
	}
	if hasTree {
		if _, err := git(r.Root, "worktree", "remove", "--force", wt); err != nil {
			return err
		}
	}
	if hasBranch {
		if _, err := git(r.Root, "branch", "-q", "-D", branch); err != nil {
			return err
		}
	}
	return nil
}

// Exists는 작업의 worktree나 브랜치가 남아 있는지 알려 준다.
func (r Repo) Exists(id string) bool { return r.hasBranch(id) || isDir(r.Worktree(id)) }

func (r Repo) hasBranch(id string) bool {
	_, err := git(r.Root, "show-ref", "--verify", "--quiet", "refs/heads/"+Branch(id))
	return err == nil
}

// Head는 dir의 현재 커밋이다.
func Head(dir string) (string, error) { return git(dir, "rev-parse", "--verify", "HEAD") }

// CurrentBranch는 dir의 현재 브랜치다. detached HEAD면 빈 문자열이다.
func CurrentBranch(dir string) (string, error) { return git(dir, "branch", "--show-current") }

// Dirty는 커밋하지 않은 변경이 있는지 알려 준다.
func Dirty(dir string) (bool, error) {
	out, err := git(dir, "status", "--porcelain")
	return out != "", err
}

// CommitAll은 dir의 모든 변경을 커밋한다.
func CommitAll(dir, message string) error {
	if _, err := git(dir, "add", "-A"); err != nil {
		return err
	}
	_, err := git(dir, "commit", "-q", "-m", message)
	return err
}

// Restore는 dir을 현재 커밋 그대로 되돌린다. .gitignore에 적힌 파일은 남긴다.
func Restore(dir string) error {
	if _, err := git(dir, "reset", "-q", "--hard"); err != nil {
		return err
	}
	_, err := git(dir, "clean", "-qfd")
	return err
}

// Descends는 head가 base에서 이어진 커밋인지 알려 준다.
func Descends(dir, base, head string) bool {
	_, err := git(dir, "merge-base", "--is-ancestor", base, head)
	return err == nil
}

// Changes는 base와 head 사이에 바뀐 파일을 돌려준다.
func Changes(dir, base, head string) ([]Change, error) {
	// 이름 변경을 끄면 원래 경로도 삭제로 잡혀 보호 경로 검사를 피할 수 없다.
	out, err := git(dir, "diff", "--numstat", "--no-renames", "-z", base, head)
	if err != nil {
		return nil, err
	}
	var changes []Change
	for rec := range strings.SplitSeq(out, "\x00") {
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\t", 3)
		if len(f) != 3 {
			return nil, fmt.Errorf("git diff 출력을 읽을 수 없습니다: %q", rec)
		}
		added, _ := strconv.Atoi(f[0]) // 바이너리는 "-"라서 0이 된다
		deleted, _ := strconv.Atoi(f[1])
		changes = append(changes, Change{Path: f[2], Added: added, Deleted: deleted, Binary: f[0] == "-"})
	}
	return changes, nil
}

// Diff는 base와 head 사이의 변경 내용이다. 사용자 git 설정의 영향을 받지 않는다.
func Diff(dir, base, head string) (string, error) {
	return git(dir, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", base, head)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = errors.New(msg)
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}
