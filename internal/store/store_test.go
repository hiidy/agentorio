package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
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
	must(s.Begin("T1", "session"))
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

	must(s.Finish("T1", Waiting, []byte(`{}`)))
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
	must(s.Begin("T1", "new"))
	if mail, _ := s.Pending("T1"); len(mail) != 0 {
		t.Errorf("지운 작업의 메일이 새 작업에 남음: %+v", mail)
	}
}

func TestSendBackIsAtomic(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "orio.db"))
	if err := s.Begin("T1", "s"); err != nil {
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
			if err := s.Begin(id, "s"); err != nil {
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
