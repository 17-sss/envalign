# Envalign

[English](../../README.md) | **한국어** | [日本語](./README.ja.md) | [简体中文](./README.zh-CN.md) | [Español](./README.es.md)

Envalign은 `.env.example` 같은 템플릿 환경 파일이 업데이트되었을 때, `.gitignore`에 포함된 로컬 `.env`(또는 `.env.local`)의 기존 값·따옴표·멀티라인·주석을 보존하면서 안전하게 동기화하고 검증하는 Go CLI입니다.

- **안전 우선 기본값**: 로컬에 이미 있는 키의 값(의도적으로 비워둔 `KEY=` 포함)과 기존 파일 권한·Unix UID/GID 소유권·Linux POSIX 액세스 ACL을 보존합니다. 템플릿에서 사라진 키와 로컬 전용 주석·비활성 항목도 `--prune`을 명시하지 않으면 파일 하단 `# --- Extra / Deprecated (not in template) ---` 섹션에 보존합니다. 심볼릭 링크·특수 파일 타겟, 인식 불가 구문 또는 템플릿 내 중복 활성 키, 경로·백업 충돌, 교체 직전 검증에서 감지된 동시 수정은 덮어쓰지 않고 안전하게 중단합니다(단, 최종 파일시스템 이름 변경 직전의 미세 경쟁 구간에서 발생하는 외부 동시 쓰기는 별도 파일 잠금 없이 완전히 배제할 수 없습니다).
- **무손실 파싱**: 값 내부 `=`, 쌍따옴표/홑따옴표/백틱 멀티라인 값(PEM 키 등), 인라인 주석, 템플릿에 주석 처리된 옵션 키(`# REDIS_URL=...`)의 활성 값 인플레이스 유지, CRLF/BOM을 보존합니다.
- **시크릿 출력 금지**: 요약·`--dry-run`·`--diff`·`check` 출력에서 기존 로컬 시크릿 값과 로컬 전용 주석은 절대 노출하지 않으며, 마스킹된 diff에서는 `<preserved>`·`<redacted>` 및 주석 마스킹으로 표시합니다.
- **모노레포 지원**: `.envalign.json`에 여러 템플릿↔타겟 페어를 선언해 한 번의 명령으로 전체를 동기화하거나 검증할 수 있습니다.

## 설치

환경에 맞는 설치 경로를 선택할 수 있습니다.

- **npm / npx** (Node.js 18 이상, GitHub Releases의 macOS/Linux/Windows `amd64`/`arm64` 사전 빌드 바이너리를 내려받아 `SHA256SUMS` 검증 후 실행; 전역 설치 시 `envalign-cli`와 단축 별칭 `envalign` 명령을 함께 제공):

  ```sh
  npx envalign-cli --dry-run --diff
  npm install -g envalign-cli
  ```

- **Go** (Go 1.25 이상, `envalign` 바이너리 설치):

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **소스에서 빌드** (로컬 체크아웃에서 바로 실행 가능):

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## 첫 동기화 실행하기

`envalign-cli`로(전역 설치 없이 `npx envalign-cli` 사용 가능, Go 설치 또는 로컬 빌드 시 `envalign` / `./bin/envalign`으로 대체) 임시 디렉터리에서 바로 동작을 확인할 수 있습니다.

```sh
tmp=$(mktemp -d)
cat <<'EOF' > "$tmp/.env.example"
# --- Server ---
PORT=3000 # local dev port
NEW_FLAG=false
# REDIS_URL=redis://localhost:6379
EOF

cat <<'EOF' > "$tmp/.env"
PORT=8080
REDIS_URL=redis://127.0.0.1:6379
OLD_SECRET=keep-me
EOF

envalign-cli --dir "$tmp" --dry-run --diff
envalign-cli --dir "$tmp" --backup
```

`--dry-run --diff`는 파일을 수정하지 않고 로컬 값을 가린 unified diff(`PORT=<preserved> # local dev port`, `+NEW_FLAG=false`, `OLD_SECRET=<preserved>`)를 미리 보여줍니다. 이어서 `--backup`으로 실행하면 원본을 `$tmp/.env.bak`에 백업하고 `$tmp/.env`를 원자적으로 갱신합니다.

- `PORT`는 기존 값 `8080`을 유지하면서 템플릿의 인라인 주석(`# local dev port`)을 이어받습니다.
- `NEW_FLAG=false`가 템플릿 위치에 추가됩니다.
- 주석 처리된 옵션 키 `# REDIS_URL=...` 자리에 활성 값 `REDIS_URL=redis://127.0.0.1:6379`가 그대로 유지됩니다.
- 템플릿에 없는 `OLD_SECRET=keep-me`는 하단 Extra 섹션으로 보존됩니다.

확인이 끝나면 임시 디렉터리를 정리합니다(`rm -rf "$tmp"`).

## 파일 자동 탐지와 주요 옵션

템플릿과 타겟 경로를 생략하면 먼저 `--dir`(기본 `.`)에 `.envalign.json`이 있는지 확인합니다. 설정 파일이 없으면 아래 후보를 찾습니다.

- **템플릿 후보**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **타겟 후보**: `.env`, `.env.local` (둘 다 없으면 `.env`를 대상으로 삼음)

후보가 2개 이상 발견되면 임의로 덮어쓰지 않고 오류를 반환합니다. 이 경우 위치 인자(`<template> <target>`)나 `-t`/`-o` 플래그로 명시합니다(명시 경로를 지정하면 자동 탐지된 `.envalign.json`도 우회합니다).

```sh
envalign-cli .env.template .env.local
envalign-cli sync --template .env.sample --target .env.local --backup
```

| 플래그 | 설명 |
| --- | --- |
| `--config <path>` | 다중 타겟 JSON 설정 파일 경로 (`--dir`의 `.envalign.json` 자동 탐지) |
| `-t, --template <path>` | 기준 템플릿 파일 경로 |
| `-o, --target <path>` | 동기화 대상 로컬 환경 파일 경로 |
| `-d, --dir <path>` | 상대 경로·자동 탐지 기준 디렉터리 (기본 `.`) |
| `-n, --dry-run` | 파일을 수정하지 않고 변경 요약만 출력 |
| `--diff` | `--dry-run` 또는 `check`와 함께 시크릿을 마스킹한 unified diff 출력 (`<preserved>`/`<redacted>`) |
| `-c, --check` | 파일을 수정하지 않고 누락 키·타겟 부재 여부를 검사 (`envalign-cli check`와 동일) |
| `--strict` | `check` 모드에서 템플릿에 없는 extra 키도 실패(종료 코드 `1`)로 처리 |
| `--disallow-empty` | `check` 모드에서 값은 비어 있는 템플릿 키(`KEY=`)도 실패(종료 코드 `1`)로 처리 |
| `--prune` | 템플릿에 없는 키와 로컬 전용 주석·비활성 항목을 하단 섹션에 남기지 않고 제거 |
| `-b, --backup` | 기존 타겟을 덮어쓰기 전에 `<target>.bak` 생성 (Unix에서는 `0600` 권한, Windows에서는 상위 디렉터리 ACL 상속) |
| `-i, --interactive` | 새로 추가되는 키의 값을 표준 입력으로 프롬프트 |
| `-v, --version` | 내장된 `VERSION` 기준 버전 출력 (`envalign-cli version`과 동일) |
| `-h, --help` | 사용법과 플래그 요약 출력 (`envalign-cli help`와 동일) |

## 다중 파일 / 모노레포 설정 (`.envalign.json`)

저장소 루트에 `.envalign.json`을 두거나 `--config <path>`를 전달하면 여러 환경 파일 페어를 한 번에 관리할 수 있습니다. 상대 경로는 설정 파일이 있는 디렉터리 기준으로 해석되며, 최상위 옵션(`strict`, `disallowEmpty`, `prune`, `backup`)은 각 타겟이나 CLI 플래그로 덮어쓸 수 있는 기본값으로 동작합니다.

```json
{
  "backup": true,
  "targets": [
    {
      "name": "web",
      "template": "apps/web/.env.example",
      "target": "apps/web/.env.local"
    },
    {
      "name": "api",
      "dir": "apps/api",
      "strict": true,
      "disallowEmpty": true
    }
  ]
}
```

```sh
envalign-cli check
envalign-cli --dry-run --diff
envalign-cli sync
```

파일을 쓰기 전에 모든 타겟을 먼저 검증·파싱하며, 타겟·템플릿·백업·설정 파일 간 경로 충돌을 모두 차단합니다.

## Git 훅 및 CI 연동 (`check`)

`envalign-cli check`는 정상일 때 `0`, 누락 키나 타겟 파일 부재(`--strict` 시 extra 키, `--disallow-empty` 시 빈 값 포함)가 감지되면 `1`, 인자·설정·파싱·파일 오류일 때 `2`를 반환합니다. `lefthook`, `husky`, CI에 한 줄로 연결할 수 있습니다.

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign-cli check --disallow-empty
```

## 로컬 검증

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[문서 목록](../README.md) | [릴리스 관리](../release-management.md) | [작업 지침](../../AGENTS.md) | [라이선스](../../LICENSE)
