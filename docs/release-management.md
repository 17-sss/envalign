# Envalign 릴리스 관리

## 단일 버전 기준

제품 버전의 기준은 루트 [VERSION](../VERSION) 파일의 평문 SemVer(`X.Y.Z`)다. 최초 등록 버전은 `0.0.0`이다.
npm 배포 메타데이터인 루트 [package.json](../package.json)의 `version`은 `main` 병합 자동화가 `VERSION`과 항상 같은 값으로 동기화한다.
Git 태그와 GitHub Release 이름은 Go 모듈 호환을 위해 `v` 접두사를 붙인 `vX.Y.Z`(예: `v0.3.0`) 형식을 사용한다.

## PR 절차

1. 최신 `main`에서 `<conventional-type>/<kebab-case-name>` 브랜치를 만든다.
2. 제품 영향에 따라 아래 라벨 중 정확히 하나를 지정한다.
3. 기본 `CI`와 `Check Release Versions` 결과를 확인한 뒤 PR을 검토하고 병합한다. 체크포인트 PR은 아래 `ci:skip` 정책에 따라 `CI`를 생략할 수 있다.
4. `Publish Envalign Release`가 `VERSION`과 `package.json`의 버전을 올린 커밋을 `main`에 추가하고, 그 커밋에 `vX.Y.Z` 태그·GitHub Release·6개 플랫폼 바이너리 아카이브(`darwin`/`linux`/`windows` × `amd64`/`arm64`)·`SHA256SUMS`를 업로드한다.

| 라벨 | 의미 | `0.2.3` 기준 |
| --- | --- | --- |
| `release:major` | 호환되지 않는 CLI·설정·출력 계약 변경 | `v1.0.0` |
| `release:minor` | 호환되는 기능 추가 | `v0.3.0` |
| `release:patch` | 호환되는 버그 수정 | `v0.2.4` |
| `release:none` | 문서·개발 도구·CI 등 제품 영향 없음 | 버전·태그·Release 없음 |

`VERSION`과 `package.json`의 `version`은 PR에서 직접 수정하지 않는다. `VERSION`을 처음 등록하는 초기 PR은 `release:none`으로 처리한다.
단순 경로 대신 실제 CLI 사용자가 받는 명령·옵션·파일 처리 계약으로 라벨을 판단한다.

체크는 PR 생성(`opened`)·코드 갱신(`synchronize`)·라벨 변경(`labeled`, `unlabeled`)·재오픈(`reopened`)에서 실행된다.
PR 생성·라벨 변경 시 30초간 안정화를 기다리며 이전 head·라벨에 대한 이벤트는 건너뛰고 최신 이벤트가 검증한다.
PR 생성 직후 라벨을 붙여 체크를 시작한다. 여러 `release:*` 라벨, 알 수 없는 `release:*` 라벨,
`major`·`minor`·`patch` 단독 라벨, 수동 `VERSION`/`package.json` 버전 변경은 실패한다.

## 병합 자동화와 복구

자동화는 `main` push SHA와 정확히 일치하는 병합 PR만 처리한다. 직접 push는 릴리스를 만들지 않는다.
`main`의 최신 `VERSION`에서 다음 버전을 계산하며, PR별 버전 커밋 제목은 `chore(release): PR #N 버전 갱신`이다.
여러 병합은 공통 concurrency queue(`queue: max`, `cancel-in-progress: false`)로 직렬 처리하고,
push 경합은 최신 `main` 기준으로 최대 3회 재시도한다.
`main` 보호 규칙을 사용하는 경우 Actions의 버전 커밋 push를 허용해야 한다.

실패하면 해당 Actions 실행을 재실행하거나 `Publish Envalign Release`를 `main`에서 수동 실행(`workflow_dispatch`)하고
병합 PR 번호(`pr_number`)를 입력한다. 동일 PR의 기존 버전 커밋을 재사용하므로 재실행으로 버전이 다시 오르지 않는다.
태그만 생성된 경우 빠진 Release를 생성하고, 바이너리 업로드가 누락된 경우 해당 버전 커밋을 체크아웃해
6개 플랫폼 아카이브와 `SHA256SUMS`를 `--clobber`로 다시 업로드한 뒤 검증한다. 같은 태그가 다른 SHA를 가리키면 충돌로 중단한다.
버전 커밋은 `main` 이력의 단일 부모 커밋이며 `VERSION`과 `package.json`의 최상위 `version`만 한 단계 올렸는지 검증한다.
이전 릴리스를 복구할 때 더 높은 안정 버전의 Release가 있으면 `Latest` 표시를 되돌리지 않는다.

병합 이후 `release:*` 라벨을 바꾸거나 버전 커밋 제목을 다른 커밋에 재사용하지 않는다.

## npm 배포 (`Publish npm Package`)

npm 배포는 [publish-npm.yml](../.github/workflows/publish-npm.yml)이 전담하며, 장기 `NPM_TOKEN` 없이
**npm Trusted Publishing(OIDC)**과 `--provenance`를 사용한다.

* **실행 트리거**: `v*.*.*` 태그 push 또는 GitHub Actions 수동 실행(`workflow_dispatch`, `release_tag`에 `v0.3.0` 입력).
  * `Publish Envalign Release`가 `GITHUB_TOKEN`으로 생성한 태그는 GitHub 보안 정책상 다른 워크플로를 자동 실행하지 않으므로,
    GitHub Release와 바이너리 업로드를 확인한 뒤 `Publish npm Package`를 수동 실행해 명시적으로 npm에 배포한다.
* **사전 검증 게이트**:
  1. npm 레지스트리에 같은 버전이 이미 있으면 안전하게 건너뛴다(멱등성).
  2. 체크아웃된 태그의 `VERSION`과 `package.json` 버전이 태그 버전과 일치하는지 확인한다.
  3. `node scripts/verify-release-assets.mjs --tag vX.Y.Z`로 GitHub Release에 6개 플랫폼 아카이브와 `SHA256SUMS`가 모두 올라가 있는지 확인하고, 비인증 공개 URL로 직접 내려받아 SHA-256 해시 무결성을 검증한다.
  4. `node --test tests/*.test.mjs`와 `node scripts/pack-check.mjs`를 통과한 뒤 `npm publish --access public --provenance`를 실행한다.
* **최초 1회 부트스트랩 (신규 패키지)**:
  * npm 패키지명은 `envalign-cli`(전역 설치 시 `envalign-cli` 및 단축 별칭 `envalign` 바이너리 제공)를 사용한다.
  * npmjs.com의 Trusted Publisher 설정은 패키지가 레지스트리에 존재해야 등록할 수 있으며, `--provenance`와 공개 바이너리 다운로드는 **Public GitHub 저장소**가 필요하다.
  * 저장소를 Public으로 전환하고 첫 바이너리 릴리스(`vX.Y.Z`)가 완료된 뒤, 로컬에서 1회 `npm login && npm publish --access public`으로 패키지를 등록한다.
  * 이후 npmjs.com `envalign-cli` 패키지 Settings → Trusted Publisher → GitHub Actions에 Owner `17-sss`, Repository `envalign`, Workflow filename `publish-npm.yml`을 연결하면 다음 버전부터 OIDC로 토큰 없이 배포할 수 있다.

## 검사와 라벨 관리

릴리스·패키징 스크립트와 테스트는 Node.js 22 이상 내장 모듈과 Go·Git·GitHub CLI(`gh`)만 사용한다.

```sh
node --test tests/*.test.mjs
node scripts/pack-check.mjs
node scripts/release-labels.mjs
node scripts/release-labels.mjs --apply
```

`scripts/release-labels.mjs`의 기본 동작은 미리보기다. `--apply` 또는 `Sync Release Labels` 워크플로가
`[managed:envalign-release:v1]` 마커로 `release:major`, `release:minor`, `release:patch`, `release:none`, `ci:skip` 5개 라벨을 동기화한다.
관리 마커가 없는 동일 이름 라벨이 이미 있으면 덮어쓰지 않고 중단하며, 다른 라벨은 삭제하지 않는다.

워크플로 권한은 최소 권한으로 분리한다.

* `Check Release Versions`: `contents: read`, `pull-requests: read`
* `Publish Envalign Release`: `contents: write`, `pull-requests: read`
* `Publish npm Package`: `contents: read`, `id-token: write`
* `Sync Release Labels`: `contents: read`, `issues: write`

## CI 실행 범위와 PR 생략

`ci:skip` 라벨을 붙이면 PR의 기본 `CI` 검사를 생략하고, 진행 중인 같은 PR의 `CI`를 취소한다.
라벨을 제거하면 현재 PR head의 `CI`를 다시 실행한다. 다른 라벨 변경은 진행 중인 `CI`를 취소하거나 재실행하지 않는다.
`Check Release Versions`는 `ci:skip`의 영향을 받지 않으므로 `release:*` 라벨과 `VERSION`/`package.json` 계약은 계속 검증한다.
`release:none`은 버전 발행만 생략하며, `ci:skip`은 `release:*` 라벨을 대신하지 않는다.
`main` push에서는 `ci:skip` 여부와 관계없이 기본 `CI`를 실행한다.

기본 `CI`는 `go vet ./...`, `go test -race ./...`, `go build ./cmd/envalign`, `node --test tests/*.test.mjs`, `node scripts/pack-check.mjs`를 실행한다.
