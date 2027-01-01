# agentorio

AI 코딩 에이전트에게 작업을 하나씩 맡기고, **에이전트의 말이 아니라 결과로 판정하는** 명령줄 도구입니다. 만든 에이전트와 다른 에이전트가 리뷰하고, 중요하거나 애매한 변경만 사람에게 보여 줍니다.

```text
작업 파일 → 구현(Claude Code) → 변경 확인 → verify → 리뷰(Antigravity) → 관문
                ↑                              │                          │
                └── 실패나 지적을 같은 세션에 전달 (최대 2회) ──────────────┤
                                                                          ├─ 통과
                                                                          └─ 사람 확인
```

> 초기 버전입니다. 이 머신에서만 실행합니다.

## 설치

Go 1.27 이상과 git이 필요합니다. 기본값은 [Claude Code](https://code.claude.com)가 구현하고 Antigravity CLI(`agy`)가 리뷰하는 것입니다. 둘 다 설치하고 로그인해 두세요.

```bash
go install github.com/hiidy/agentorio/cmd/orio@latest
```

## 사용법

**1.** 저장소에 `tasks/T1.md`를 만듭니다. 제목 바로 아래에 통과 여부를 정할 `verify` 명령을 적습니다.

```markdown
# T1: 비밀번호가 틀리면 401 반환
verify: go test ./internal/auth/...
timeout: 20m
review: human

- 비밀번호가 틀리면 401과 함께 이유를 반환한다
- 범위 밖: 회원가입 화면
```

`timeout`과 `review: human`은 생략할 수 있습니다. `review: human`을 적으면 리뷰 결과와 관계없이 사람이 확인합니다.

**2.** 실행합니다.

```bash
orio run T1
```

현재 커밋에서 `task/T1` 브랜치와 별도 worktree를 만들어 작업합니다. 지금 작업 중인 파일은 건드리지 않으며, 커밋하지 않은 변경은 에이전트에게 보이지 않습니다.

작업마다 터미널을 따로 열면 여러 개를 동시에 실행할 수 있습니다.

**3.** 탭 하나에 `orio watch`를 띄워 두고, 내가 필요할 때 `orio review`로 하나씩 결정합니다.

```bash
orio watch     # 진행 상황을 계속 보여 주고 알림을 보낸다
orio review    # 요약, 리뷰, diff를 보고 승인하거나 반려한다
```

작업은 내가 할 일에 따라 나뉩니다.

| 묶음 | 뜻 | 할 일 |
|---|---|---|
| 확인 | 사람이 판단해야 함 | 승인하거나 반려 |
| 막힘 | 실패했거나 중단됨 | 의견을 주거나 버리기 |
| 검수 | 통과했지만 아직 합치지 않음 | 마지막으로 보고 합치기 |
| 진행 중 | 구현, 검증, 리뷰 중 | 없음 |
| 합침 | 현재 브랜치에 들어감 | 정리 |

`review`에서 반려하면 작업은 뒤에서 다시 실행되므로 바로 다음 작업을 볼 수 있습니다. 명령 하나씩 쓸 수도 있습니다.

```bash
orio inbox
orio accept T1
orio reject T1 "만료된 토큰도 401로 처리해 주세요"
```

`accept`는 확인한 바로 그 커밋만 승인합니다. `reject`는 의견을 같은 세션에 전하고 처음부터 다시 판정합니다. 실패한 작업에도 쓸 수 있습니다.

**4.** 승인된 커밋을 출력된 `git merge` 명령으로 합친 뒤 정리합니다. `orio`는 내 브랜치에 직접 합치지 않습니다.

```bash
orio clean T1
```

합치지 않은 작업이 있으면 `clean`이 거부합니다. 버리려면 `--force`를 붙입니다.

## 알림과 휴대폰

`orio watch`는 상태를 [Program Status Protocol](https://www.superlogical.com/rex/docs/build/program-status)로 터미널에 알립니다. [Rex](https://www.superlogical.com/rex)에서는 탭 표시, macOS 알림, Dock 배지가 됩니다. 알림을 켜고 끄는 곳은 Rex의 Settings > Notifications > Program Activity입니다.

- **내가 필요할 때**: 확인하거나 막힌 작업이 생기면 한 번 알립니다. `inbox`나 `review`로 보기 전까지는 더 생겨도 다시 알리지 않습니다.
- **모두 끝났을 때**: 진행 중인 작업이 없어지면 결과를 모아 알립니다.

iPhone의 Rex에서 이 컴퓨터에 연결하면 `orio review`를 그대로 쓸 수 있습니다. 글자 하나와 Enter로 고르며, 한글 자판 그대로 눌러도 됩니다. 연결한 기기는 이 컴퓨터의 터미널을 모두 쓸 수 있으니 본인 기기만 연결하세요. 휴대폰 푸시 알림은 아직 없습니다.

## 좋은 작업의 크기

- 완료 조건을 **한 문장**으로 말할 수 있다
- 통과 여부를 **명령 하나**로 확인할 수 있다
- 그 작업만 **되돌려도** 나머지가 깨지지 않는다

## 판정

| 종료 코드 | status | 뜻 |
|---|---|---|
| 0 | `passed` | verify와 리뷰를 통과했거나 사람이 승인함 |
| 1 | | 판정할 수 없는 오류 (설정, git 등) |
| 2 | | 잘못된 사용법 |
| 3 | `agent_failed` | 에이전트가 오류로 끝남 |
| 4 | `no_change` | 끝났다고 하지만 바뀐 파일이 없음 |
| 5 | `verify_failed` | verify 명령이 실패함 |
| 6 | `timed_out` | 제한 시간을 넘김 |
| 7 | `violation` | 보호된 경로, 브랜치, 커밋 기록을 바꿈 |
| 8 | `needs_human` | verify는 통과했지만 사람이 확인해야 함 |

`orio run T1 --json`은 같은 결과를 JSON으로 출력합니다. 로그는 `.agentorio/logs/<ID>/<실행 번호>/`에, 작업 상태와 메일은 `.agentorio/orio.db`(SQLite)에 남습니다.

`orio`가 강제로 종료되면 에이전트까지 모두 끝난 뒤 그 작업이 `agent_failed`(중단됨)로 바뀝니다. `orio reject`로 이어 가거나 `orio clean --force`로 버리세요.

## 자동 통과 기준

위에서부터 처음 맞는 규칙을 따릅니다. **안전하다고 확인된 것만 통과**하고 나머지는 사람에게 갑니다.

| 조건 | 결과 |
|---|---|
| 작업 파일에 `review: human`이 있음 | 사람 |
| 인증, 결제, DB 스키마, 의존성, CI, 에이전트 지침 등 중요한 경로 | 사람 |
| 바이너리 파일, 기존 테스트의 수정이나 삭제 | 사람 |
| 리뷰 실패, 답변 형식이 다름, 변경이 60KB보다 큼 | 사람 |
| 리뷰어가 테스트가 약해졌다고 봄 | 사람 |
| 리뷰어가 고칠 문제를 찾음 | 에이전트에게 (2회를 넘으면 사람) |
| 되돌리기 어려움, 공개 API 변경, 테스트 없는 동작, 임의 결정 | 사람 |
| 문서, 테스트 추가, 버그 수정이고 확신도가 8 이상 | **통과** |
| 그 밖의 모든 경우 | 사람 |

## 설정

저장소 루트의 `agentorio.json`으로 바꿉니다. 모든 항목은 생략할 수 있습니다.

```json
{
  "worker": ["claude", "-p", "--permission-mode", "acceptEdits", "--allowedTools", "Bash(go test:*)", "--session-id", "{session}"],
  "resume": ["claude", "-p", "--permission-mode", "acceptEdits", "--allowedTools", "Bash(go test:*)", "--resume", "{session}"],
  "reviewer": ["agy", "--sandbox", "--model", "gemini-4-neon-high", "--output-format", "json", "--json-schema", "{schema}", "-p", "{prompt}"],
  "timeout": "30m",
  "protected": ["LICENSE"],
  "risky": ["core/", "*.proto"]
}
```

- `worker`: 구현을 맡길 명령입니다. 프롬프트는 표준 입력으로 전달합니다. `{session}`은 작업마다 만든 세션 ID로 바뀝니다.
- `resume`: 지적을 전할 때 쓰는 명령입니다. `worker`만 바꾸고 이것을 생략하면 작업 내용과 지적을 함께 주고 `worker`를 다시 실행합니다.
- `reviewer`: 리뷰를 맡길 명령입니다. `{prompt}`와 `{schema}`(답변 형식 파일)가 채워집니다. `agy`의 JSON 출력 형식을 따라야 합니다. `[]`로 두면 모두 사람이 확인합니다. 구현과 다른 회사의 모델을 쓰도록 `--model`을 지정하는 것을 권합니다.
- `timeout`: 구현, verify, 리뷰 각각의 제한 시간입니다. 작업 파일의 `timeout`이 우선합니다.
- `protected`: 에이전트가 바꾸면 실패로 처리할 경로입니다. `tasks/`와 `agentorio.json`은 항상 보호합니다.
- `risky`: 바뀌면 사람이 확인할 경로입니다. 기본 목록([`config.go`](internal/config/config.go))에 더해집니다. `core/`는 어느 깊이의 디렉터리든, `*.proto`는 파일 이름에 맞습니다.

## 한계

- **샌드박스가 아닙니다.** 에이전트와 verify 명령은 내 계정 권한으로 실행됩니다. 리뷰어의 `--sandbox`는 리뷰어에게만 적용됩니다. worktree는 파일 충돌만 막습니다.
- 판정은 `verify`가 확인하는 만큼만 믿을 수 있습니다. 테스트가 0개여도 명령이 성공하면 통과합니다.
- 자동 통과는 리뷰어의 판단에도 기댑니다. 리뷰어가 놓친 문제는 통과할 수 있으니 처음에는 통과한 변경도 가끔 직접 확인하세요.
- 리뷰를 위해 변경 내용이 리뷰어의 모델 제공사로 전송됩니다.
- 테스트 파일은 이름으로 구분합니다. Rust처럼 코드 안에 있는 테스트의 삭제는 리뷰어만 확인합니다.
- Windows에서는 에이전트가 띄운 자식 프로세스까지 종료하지 못하고, 중단된 작업을 스스로 알아내지 못합니다.

## 다음 단계

1. 목표를 작업 파일로 자동 분해
2. 여러 작업을 한 번에 실행하고 통합 브랜치에서 다시 검증
3. 휴대폰 푸시 알림
4. 다른 머신에서 테스트와 벤치마크 실행

---

Factorio 및 Wube Software와 관련 없는 개인 프로젝트입니다.
