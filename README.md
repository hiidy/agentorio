# agentorio

AI 코딩 에이전트에게 작업을 하나씩 맡기고, **에이전트의 말이 아니라 결과로 판정하는** 명령줄 도구입니다.

```text
작업 파일 → worktree에서 에이전트 실행 → 변경 확인 → verify 실행 → 통과 / 실패
```

> 초기 버전입니다. 지금은 작업을 한 번에 하나씩, 이 머신에서만 실행합니다.

## 설치

Go 1.27 이상과 git이 필요합니다. 기본 에이전트는 [Claude Code](https://code.claude.com)입니다.

```bash
go install github.com/hiidy/agentorio/cmd/orio@latest
```

## 사용법

**1.** 저장소에 `tasks/T1.md`를 만듭니다. 제목 바로 아래에 통과 여부를 정할 `verify` 명령을 적습니다.

```markdown
# T1: 비밀번호가 틀리면 401 반환
verify: go test ./internal/auth/...
timeout: 20m

- 비밀번호가 틀리면 401과 함께 이유를 반환한다
- 범위 밖: 회원가입 화면
```

**2.** 실행합니다.

```bash
orio run T1
```

현재 커밋에서 `task/T1` 브랜치와 별도 worktree를 만들어 작업합니다. 지금 작업 중인 파일은 건드리지 않으며, 커밋하지 않은 변경은 에이전트에게 보이지 않습니다.

**3.** 통과하면 출력된 `git diff`로 확인하고 `git merge`로 합친 뒤 정리합니다.

```bash
orio clean T1
```

합치지 않은 작업이 있으면 `clean`이 거부합니다. 버리려면 `--force`를 붙입니다.

## 좋은 작업의 크기

- 완료 조건을 **한 문장**으로 말할 수 있다
- 통과 여부를 **명령 하나**로 확인할 수 있다
- 그 작업만 **되돌려도** 나머지가 깨지지 않는다

## 판정

| 종료 코드 | status | 뜻 |
|---|---|---|
| 0 | `passed` | 변경이 있고 verify가 통과함 |
| 1 | | 판정할 수 없는 오류 (설정, git 등) |
| 2 | | 잘못된 사용법 |
| 3 | `agent_failed` | 에이전트가 오류로 끝남 |
| 4 | `no_change` | 끝났다고 하지만 바뀐 파일이 없음 |
| 5 | `verify_failed` | verify 명령이 실패함 |
| 6 | `timed_out` | 제한 시간을 넘김 |
| 7 | `violation` | 보호된 경로, 브랜치, 커밋 기록을 바꿈 |

`orio run T1 --json`은 같은 결과를 JSON으로 출력합니다. 로그는 `.agentorio/logs/`에 남습니다.

## 설정

저장소 루트의 `agentorio.json`으로 바꿉니다. 모든 항목은 생략할 수 있습니다.

```json
{
  "worker": ["claude", "-p", "--permission-mode", "acceptEdits", "--allowedTools", "Bash(go test:*)"],
  "timeout": "30m",
  "protected": [".github/", "go.mod"]
}
```

- `worker`: 실행할 에이전트 명령입니다. 프롬프트는 표준 입력으로 전달합니다. 기본값은 `claude -p --permission-mode acceptEdits`입니다.
- `timeout`: 에이전트와 verify 각각의 제한 시간입니다. 작업 파일의 `timeout`이 우선합니다.
- `protected`: 에이전트가 바꾸면 실패로 처리할 경로입니다. `tasks/`와 `agentorio.json`은 항상 보호합니다.

## 한계

- **샌드박스가 아닙니다.** 에이전트와 verify 명령은 내 계정 권한으로 실행됩니다. worktree는 파일 충돌만 막습니다.
- 판정은 `verify`가 확인하는 만큼만 믿을 수 있습니다. 테스트가 0개여도 명령이 성공하면 통과합니다.
- 테스트를 지우거나 약하게 만든 변경은 아직 잡지 못합니다.
- Windows에서는 에이전트가 띄운 자식 프로세스까지 종료하지 못합니다.

## 다음 단계

1. 다른 에이전트의 적대적 리뷰와 재시도, 통합 브랜치
2. 다른 머신에서 테스트와 벤치마크 실행
3. 목표를 작업 파일로 자동 분해

---

Factorio 및 Wube Software와 관련 없는 개인 프로젝트입니다.
