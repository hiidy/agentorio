# agentorio 작업 규칙

- 바꾼 뒤에는 `make check`를 통과시키세요.
- 외부 패키지는 `modernc.org/sqlite`(cgo 없는 SQLite)만 씁니다. 다른 패키지를 추가하지 마세요.
- 에이전트의 보고를 판정에 쓰지 마세요. 변경과 verify는 git과 종료 코드로만 판정합니다. 리뷰어의 답변은 자동 통과를 막거나 허용하는 조건 중 하나일 뿐이고, verify 실패를 뒤집을 수 없습니다.
- 애매하면 통과가 아니라 실패나 사람 확인으로 처리하세요.
- 메일과 작업 상태를 함께 바꿀 때는 한 트랜잭션으로 묶으세요. DB는 `orio`만 읽고 씁니다.
- DB 형식을 바꿀 때는 `store.go`의 `migrations` 끝에 추가하고, 기존 항목은 고치지 마세요.
- 오류 메시지에는 원인과 고치는 방법을 함께 적으세요.
- `run.Status`를 추가하면 `cmd/orio`의 종료 코드, 사용법, 테스트도 함께 바꾸세요.

| 위치 | 하는 일 |
|---|---|
| `cmd/orio` | 명령줄, 출력, 종료 코드, `watch`와 `review` 화면 |
| `internal/run` | 실행 순서, 판정, 되돌려 보내기, 중단된 작업 복구 |
| `internal/gate` | 자동 통과, 수정, 사람 확인 중 선택 |
| `internal/review` | 리뷰 요청과 답변 해석 |
| `internal/store` | 작업 상태와 메일 (SQLite) |
| `internal/task` | 작업 파일 해석 |
| `internal/config` | `agentorio.json` 해석 |
| `internal/repo` | git worktree, 커밋, 변경 목록 |
| `internal/proc` | 프로세스 실행과 종료, 작업 잠금 |
