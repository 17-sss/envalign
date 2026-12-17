# Envalign 릴리스 관리

## 단일 버전 기준

제품 버전의 단일 기준은 루트 [VERSION](../VERSION) 파일의 평문 SemVer(`X.Y.Z`)다. 최초 등록 버전은 `0.0.0`이다.
Git 태그와 GitHub Release 이름은 Go 모듈 호환을 위해 `v` 접두사를 붙인 `vX.Y.Z`(예: `v0.1.0`) 형식을 사용한다.
GitHub Release 생성은 외부 배포(npm·Homebrew 등)를 포함하지 않는다.

## PR 절차

1. 최신 `main`에서 `<conventional-type>/<kebab-case-name>` 브랜치를 만든다.
2. 제품 영향에 따라 아래 라벨 중 정확히 하나를 지정한다.
3. 기본 `CI`와 `Check Release Versions` 결과를 확인한 뒤 PR을 검토하고 병합한다. 체크포인트 PR은 아래 `ci:skip` 정책에 따라 `CI`를 생략할 수 있다.
4. `Publish Envalign Release`가 `VERSION`을 올린 커밋을 `main`에 추가하고, 그 커밋에 `vX.Y.Z` 태그와 GitHub Release를 생성한다.

| 라벨 | 의미 | `0.2.3` 기준 |
| --- | --- | --- |
| `release:major` | 호환되지 않는 CLI·설정·출력 계약 변경 | `v1.0.0` |
| `release:minor` | 호환되는 기능 추가 | `v0.3.0` |
| `release:patch` | 호환되는 버그 수정 | `v0.2.4` |
| `release:none` | 문서·개발 도구·CI 등 제품 영향 없음 | 버전·태그·Release 없음 |

`VERSION`은 PR에서 직접 수정하지 않는다. `VERSION`을 처음 등록하는 초기 PR은 `release:none`으로 처리한다.
단순 경로 대신 실제 CLI 사용자가 받는 명령·옵션·파일 처리 계약으로 라벨을 판단한다.

체크는 PR 코드 갱신(`synchronize`)·라벨 변경(`labeled`, `unlabeled`)·재오픈(`reopened`)에서 실행된다.
라벨 변경 시 30초간 안정화를 기다리며 이전 head·라벨에 대한 이벤트는 건너뛰고 최신 이벤트가 검증한다.
PR 생성 직후 라벨을 붙여 체크를 시작한다. 여러 `release:*` 라벨, 알 수 없는 `release:*` 라벨,
`major`·`minor`·`patch` 단독 라벨, 수동 `VERSION` 변경은 실패한다.

## 병합 자동화와 복구

자동화는 `main` push SHA와 정확히 일치하는 병합 PR만 처리한다. 직접 push는 릴리스를 만들지 않는다.
`main`의 최신 `VERSION`에서 다음 버전을 계산하며, PR별 버전 커밋 제목은 `chore(release): PR #N 버전 갱신`이다.
여러 병합은 공통 concurrency queue(`queue: max`, `cancel-in-progress: false`)로 직렬 처리하고,
push 경합은 최신 `main` 기준으로 최대 3회 재시도한다.
`main` 보호 규칙을 사용하는 경우 Actions의 버전 커밋 push를 허용해야 한다.

실패하면 해당 Actions 실행을 재실행하거나 `Publish Envalign Release`를 `main`에서 수동 실행(`workflow_dispatch`)하고
병합 PR 번호(`pr_number`)를 입력한다. 동일 PR의 기존 버전 커밋을 재사용하므로 재실행으로 버전이 다시 오르지 않는다.
태그만 생성된 경우 빠진 Release를 생성한다. 같은 태그가 다른 SHA를 가리키면 충돌로 중단한다.
버전 커밋은 `main` 이력의 단일 부모 커밋이며 `VERSION`만 한 단계 올렸는지 검증한다.
이전 릴리스를 복구할 때 더 높은 안정 버전의 Release가 있으면 `Latest` 표시를 되돌리지 않는다.

병합 이후 `release:*` 라벨을 바꾸거나 버전 커밋 제목을 다른 커밋에 재사용하지 않는다.

## 검사와 라벨 관리

릴리스 스크립트와 테스트는 Node.js 22 이상 내장 모듈과 Git·GitHub CLI(`gh`)만 사용한다.

```sh
node --test tests/release.test.mjs
node scripts/release-labels.mjs
node scripts/release-labels.mjs --apply
```

`scripts/release-labels.mjs`의 기본 동작은 미리보기다. `--apply` 또는 `Sync Release Labels` 워크플로가
`[managed:envalign-release:v1]` 마커로 `release:major`, `release:minor`, `release:patch`, `release:none`, `ci:skip` 5개 라벨을 동기화한다.
관리 마커가 없는 동일 이름 라벨이 이미 있으면 덮어쓰지 않고 중단하며, 다른 라벨은 삭제하지 않는다.

워크플로 권한은 최소 권한으로 분리한다.

* `Check Release Versions`: `contents: read`, `pull-requests: read`
* `Publish Envalign Release`: `contents: write`, `pull-requests: read`
* `Sync Release Labels`: `contents: read`, `issues: write`

## CI 실행 범위와 PR 생략

`ci:skip` 라벨을 붙이면 PR의 기본 `CI` 검사를 생략하고, 진행 중인 같은 PR의 `CI`를 취소한다.
라벨을 제거하면 현재 PR head의 `CI`를 다시 실행한다. 다른 라벨 변경은 진행 중인 `CI`를 취소하거나 재실행하지 않는다.
`Check Release Versions`는 `ci:skip`의 영향을 받지 않으므로 `release:*` 라벨과 `VERSION` 계약은 계속 검증한다.
`release:none`은 버전 발행만 생략하며, `ci:skip`은 `release:*` 라벨을 대신하지 않는다.
`main` push에서는 `ci:skip` 여부와 관계없이 기본 `CI`를 실행한다.

기본 `CI`는 `node --test tests/release.test.mjs`, `go vet ./...`, `go test -race ./...`, `go build ./cmd/envalign`를 실행한다.
