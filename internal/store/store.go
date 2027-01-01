// Package store는 작업 상태와 에이전트에게 전할 메일을 SQLite 파일 하나에 저장한다.
// 메일과 상태는 함께 바뀌어야 하므로 한 트랜잭션으로 묶는다.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite" // database/sql 드라이버 등록
)

// Stage는 작업이 지금 누구 손에 있는지 나타낸다.
type Stage string

const (
	Working  Stage = "working"  // orio와 에이전트가 진행 중
	Waiting  Stage = "waiting"  // 사람의 확인을 기다림
	Approved Stage = "approved" // 결과에 적힌 커밋이 승인됨
	Failed   Stage = "failed"
)

// Phase는 진행 중인 작업이 지금 하는 일이다.
type Phase string

const (
	Implementing Phase = "implement"
	Verifying    Phase = "verify"
	Reviewing    Phase = "review"
)

// ErrNotFound는 저장된 작업이 없다는 뜻이다.
var ErrNotFound = errors.New("저장된 작업이 없습니다")

// Task는 작업 하나의 현재 상태다.
type Task struct {
	ID       string
	Stage    Stage
	Session  string          // 구현 에이전트의 세션 ID
	Attempts int             // 에이전트를 실행한 횟수. 로그 번호로 쓴다
	Rounds   int             // 사람 없이 되돌려 보낸 횟수
	Result   json.RawMessage // 마지막 판정. 첫 판정 전에는 status가 비어 있다
	Phase    Phase           // Working일 때만 뜻이 있다
	Started  time.Time       // 마지막으로 Working이 된 시각
	Seen     bool            // 사람이 지금 결과를 inbox나 review에서 봤음
}

// Message는 구현 에이전트에게 전할 메일이다.
type Message struct {
	ID   int64
	From string // reviewer, verify, human
	Body string
}

// Store는 열린 데이터베이스다.
type Store struct{ db *sql.DB }

// migrations는 데이터베이스를 한 단계씩 새 형식으로 바꾼다. 적용한 개수를 user_version에 적는다.
// 이미 쓰고 있는 파일에도 적용되므로 기존 항목은 고치지 말고 끝에 추가한다.
var migrations = []string{
	// user_version을 쓰기 전에 만든 파일에는 이 테이블이 이미 있다.
	`
CREATE TABLE IF NOT EXISTS tasks (
	id         TEXT PRIMARY KEY,
	stage      TEXT NOT NULL CHECK (stage IN ('working', 'waiting', 'approved', 'failed')),
	session    TEXT NOT NULL,
	attempts   INTEGER NOT NULL DEFAULT 0,
	rounds     INTEGER NOT NULL DEFAULT 0,
	result     TEXT NOT NULL DEFAULT '',
	updated_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
) STRICT;
CREATE TABLE IF NOT EXISTS messages (
	id           INTEGER PRIMARY KEY,
	task         TEXT NOT NULL REFERENCES tasks (id) ON DELETE CASCADE,
	sender       TEXT NOT NULL,
	body         TEXT NOT NULL,
	created_at   TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
	delivered_at TEXT
) STRICT;`,
	`
ALTER TABLE tasks ADD COLUMN phase TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN started_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE tasks ADD COLUMN seen INTEGER NOT NULL DEFAULT 0;`,
}

// Open은 path의 데이터베이스를 열고, 없으면 만든다.
func Open(path string) (*Store, error) {
	q := url.Values{
		"_pragma": {"busy_timeout(5000)", "foreign_keys(1)"},
		"_txlock": {"immediate"}, // 읽고 나서 쓰는 트랜잭션끼리 엇갈리지 않게 한다
	}
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s를 열 수 없습니다: %w", path, err)
	}
	return &Store{db}, nil
}

func migrate(db *sql.DB) error {
	version := func(q interface {
		QueryRow(string, ...any) *sql.Row
	}) (v int, err error) {
		err = q.QueryRow(`PRAGMA user_version`).Scan(&v)
		if err == nil && v > len(migrations) {
			err = errors.New("더 새로운 orio가 만든 파일입니다. orio를 업데이트하세요")
		}
		return v, err
	}
	// 대부분은 이미 최신이므로 쓰기 잠금을 잡지 않고 끝낸다.
	if v, err := version(db); err != nil || v == len(migrations) {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	v, err := version(tx) // 기다리는 동안 다른 orio가 바꿨을 수 있다
	if err != nil {
		return err
	}
	for _, m := range migrations[v:] {
		if _, err := tx.Exec(m); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, len(migrations))); err != nil {
		return err
	}
	return tx.Commit()
}

// Close는 데이터베이스를 닫는다.
func (s *Store) Close() error { return s.db.Close() }

// Begin은 새 작업을 Working으로 등록한다. result는 중단되었을 때 이어 가는 데 필요한 정보다.
func (s *Store) Begin(id, session string, result json.RawMessage) error {
	_, err := s.db.Exec(`INSERT INTO tasks (id, stage, session, result, started_at) VALUES (?, ?, ?, ?, unixepoch())`,
		id, Working, session, string(result))
	return err
}

const columns = `SELECT id, stage, session, attempts, rounds, result, phase, started_at, seen FROM tasks`

func scan(row interface{ Scan(...any) error }) (Task, error) {
	var t Task
	var result string
	var started int64
	err := row.Scan(&t.ID, &t.Stage, &t.Session, &t.Attempts, &t.Rounds, &result, &t.Phase, &started, &t.Seen)
	t.Started = time.Unix(started, 0)
	if result != "" {
		t.Result = json.RawMessage(result)
	}
	return t, err
}

// Get은 작업 하나를 읽는다. 없으면 ErrNotFound다.
func (s *Store) Get(id string) (Task, error) {
	t, err := scan(s.db.QueryRow(columns+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, fmt.Errorf("%s: %w", id, ErrNotFound)
	}
	return t, err
}

// List는 사람을 기다리는 작업부터 모두 돌려준다.
func (s *Store) List() ([]Task, error) {
	rows, err := s.db.Query(columns+` ORDER BY stage <> ?, updated_at, id`, Waiting)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tasks []Task
	for rows.Next() {
		t, err := scan(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	return tasks, rows.Err()
}

// Attempt는 실행 횟수를 하나 늘리고 그 번호를 돌려준다.
func (s *Store) Attempt(id string) (n int, err error) {
	err = s.db.QueryRow(`UPDATE tasks SET attempts = attempts + 1 WHERE id = ? RETURNING attempts`, id).Scan(&n)
	return n, err
}

// SetPhase는 진행 중인 작업이 지금 하는 일을 적는다.
func (s *Store) SetPhase(id string, p Phase) error {
	return moved(s.db.Exec(`UPDATE tasks SET phase = ? WHERE id = ? AND stage = ?`, p, id, Working))
}

// MarkSeen은 사람이 끝난 작업의 결과를 봤다고 적는다. 다시 판정되면 지워진다.
func (s *Store) MarkSeen(id string) error {
	_, err := s.db.Exec(`UPDATE tasks SET seen = 1 WHERE id = ? AND stage <> ? AND seen = 0`, id, Working)
	return err
}

// Finish는 진행 중인 작업의 판정을 저장하고 다음 단계로 넘긴다.
func (s *Store) Finish(id string, stage Stage, result json.RawMessage) error {
	return moved(s.db.Exec(`UPDATE tasks SET stage = ?, result = ?, seen = 0, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND stage = ?`, stage, string(result), id, Working))
}

// Approve는 사람을 기다리던 작업을 승인한다.
func (s *Store) Approve(id string, result json.RawMessage) error {
	return moved(s.db.Exec(`UPDATE tasks SET stage = ?, result = ?, seen = 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND stage = ?`, Approved, string(result), id, Waiting))
}

// SendBack은 진행 중인 작업에 메일을 남기고 되돌린 횟수를 늘린다.
func (s *Store) SendBack(id string, m Message) error {
	return s.send(id, m, `UPDATE tasks SET rounds = rounds + 1, updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND stage = 'working'`)
}

// Reopen은 끝난 작업에 사람의 메일을 남기고 다시 진행시킨다. 되돌린 횟수는 0부터 센다.
func (s *Store) Reopen(id string, m Message) error {
	return s.send(id, m, `UPDATE tasks SET stage = 'working', rounds = 0, phase = '', started_at = unixepoch(), updated_at = CURRENT_TIMESTAMP
		WHERE id = ? AND stage <> 'working'`)
}

func (s *Store) send(id string, m Message, update string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := moved(tx.Exec(update, id)); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO messages (task, sender, body) VALUES (?, ?, ?)`, id, m.From, m.Body); err != nil {
		return err
	}
	return tx.Commit()
}

// Pending은 아직 전하지 않은 메일을 오래된 것부터 돌려준다.
func (s *Store) Pending(id string) ([]Message, error) {
	rows, err := s.db.Query(`SELECT id, sender, body FROM messages
		WHERE task = ? AND delivered_at IS NULL ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ms []Message
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.From, &m.Body); err != nil {
			return nil, err
		}
		ms = append(ms, m)
	}
	return ms, rows.Err()
}

// Delivered는 메일을 받은 에이전트가 끝까지 실행된 뒤에 부른다.
func (s *Store) Delivered(ms []Message) error {
	for _, m := range ms {
		if _, err := s.db.Exec(`UPDATE messages SET delivered_at = CURRENT_TIMESTAMP WHERE id = ?`, m.ID); err != nil {
			return err
		}
	}
	return nil
}

// Delete는 작업과 그 메일을 지운다. 없으면 ErrNotFound다.
func (s *Store) Delete(id string) error {
	res, err := s.db.Exec(`DELETE FROM tasks WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return fmt.Errorf("%s: %w", id, ErrNotFound)
}

// ErrStage는 작업이 그 명령을 받을 단계가 아니라는 뜻이다.
var ErrStage = errors.New("지금 단계에서는 할 수 없습니다. 'orio inbox'로 상태를 확인하세요")

func moved(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrStage
	}
	return nil
}
