# agentorio 작업 규칙

- 바꾼 뒤에는 `make check`를 통과시키세요.
- 표준 라이브러리만 씁니다. 외부 패키지를 추가하지 마세요.
- 에이전트의 보고를 판정에 쓰지 마세요. 판정은 git과 종료 코드로만 합니다.
- 애매하면 통과가 아니라 실패로 처리하세요.
- 오류 메시지에는 원인과 고치는 방법을 함께 적으세요.
- `run.Status`를 추가하면 `cmd/orio`의 종료 코드, 사용법, 테스트도 함께 바꾸세요.

| 위치 | 하는 일 |
|---|---|
| `cmd/orio` | 명령줄, 출력, 종료 코드 |
| `internal/run` | 실행 순서와 판정 |
| `internal/task` | 작업 파일 해석 |
| `internal/config` | `agentorio.json` 해석 |
| `internal/repo` | git worktree, 커밋, 변경 목록 |
| `internal/proc` | 프로세스 실행과 종료 |
