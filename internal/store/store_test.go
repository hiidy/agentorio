package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestLifecycle(t *testing.T) {
	// 빈칸, 한글, 물음표가 든 경로에서도 바로 그 파일을 열어야 한다.
	dir := filepath.Join(t.TempDir(), "내 프로젝트?")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "orio.db")
	s := open(t, path)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(s.Begin("T1", "session", nil))
	must(s.SendBack("T1", Message{From: "reviewer", Body: "고쳐"}))
	if err := s.Approve("T1", nil); !errors.Is(err, ErrStage) {
		t.Errorf("진행 중인 작업을 승인함: %v", err)
	}

	// 다시 열어도 메일과 횟수가 남아 있어야 한다.
	s = open(t, path)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	mail, err := s.Pending("T1")
	if err != nil || len(mail) != 1 || mail[0].Body != "고쳐" {
		t.Fatalf("Pending = %+v, %v", mail, err)
	}
	must(s.Delivered(mail))
	if mail, _ := s.Pending("T1"); len(mail) != 0 {
		t.Errorf("전한 메일이 남음: %+v", mail)
	}
	if got, _ := s.Get("T1"); got.Rounds != 1 || got.Session != "session" {
		t.Errorf("Get = %+v", got)
	}

	must(s.SetPhase("T1", Reviewing))
	if got, _ := s.Get("T1"); got.Phase != Reviewing || time.Since(got.Started) > time.Minute {
		t.Errorf("Get = %+v", got)
	}
	must(s.Finish("T1", Waiting, []byte(`{}`)))
	if got, _ := s.Get("T1"); got.Seen {
		t.Error("보지 않은 결과를 본 것으로 적음")
	}
	must(s.MarkSeen("T1"))
	if got, _ := s.Get("T1"); !got.Seen {
		t.Error("본 것을 적지 않음")
	}
	if err := s.SetPhase("T1", Verifying); !errors.Is(err, ErrStage) {
		t.Errorf("끝난 작업의 phase를 바꿈: %v", err)
	}
	must(s.Approve("T1", []byte(`{"a":1}`)))
	if err := s.Approve("T1", nil); !errors.Is(err, ErrStage) {
		t.Errorf("두 번 승인함: %v", err)
	}
	must(s.Reopen("T1", Message{From: "human", Body: "다시"}))
	if got, _ := s.Get("T1"); got.Rounds != 0 || got.Stage != Working {
		t.Errorf("Reopen 뒤 = %+v", got)
	}
	must(s.Delete("T1"))
	if err := s.Delete("T1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
	must(s.Begin("T1", "new", nil))
	if mail, _ := s.Pending("T1"); len(mail) != 0 {
		t.Errorf("지운 작업의 메일이 새 작업에 남음: %+v", mail)
	}
}

// user_version을 쓰기 전에 만든 파일도 기록을 잃지 않고 열려야 한다.
func TestOpenUpgradesOldFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orio.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(migrations[0] + `INSERT INTO tasks (id, stage, session, result) VALUES ('T1', 'waiting', 's', '{}')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	var wg sync.WaitGroup // 여러 orio가 동시에 열어도 한 번만 바꿔야 한다
	for range 4 {
		wg.Go(func() {
			if s, err := Open(path); err != nil {
				t.Error(err)
			} else {
				s.Close()
			}
		})
	}
	wg.Wait()
	s := open(t, path)
	if got, err := s.Get("T1"); err != nil || got.Stage != Waiting || got.Seen {
		t.Errorf("%+v, %v", got, err)
	}

	if _, err := s.db.Exec(`PRAGMA user_version = 99`); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "업데이트") {
		t.Errorf("모르는 형식을 엶: %v", err)
	}
}

func TestSendBackIsAtomic(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "orio.db"))
	if err := s.Begin("T1", "s", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER broken BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'disk'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.SendBack("T1", Message{From: "verify", Body: "x"}); err == nil {
		t.Fatal("오류가 나야 함")
	}
	if got, _ := s.Get("T1"); got.Rounds != 0 {
		t.Errorf("메일은 실패했는데 횟수만 늘어남: %+v", got)
	}
}

// 여러 orio가 같은 파일을 동시에 써도 기다렸다가 모두 성공해야 한다.
func TestConcurrentProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "orio.db")
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			s, err := Open(path)
			if err != nil {
				t.Error(err)
				return
			}
			defer s.Close()
			id := fmt.Sprint("T", i)
			if err := s.Begin(id, "s", nil); err != nil {
				t.Error(err)
			}
			for range 10 {
				if err := s.SendBack(id, Message{From: "verify", Body: "x"}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	tasks, err := open(t, path).List()
	if err != nil || len(tasks) != 8 {
		t.Fatalf("%d개, %v", len(tasks), err)
	}
	for _, task := range tasks {
		if task.Rounds != 10 {
			t.Errorf("%+v", task)
		}
	}
}
