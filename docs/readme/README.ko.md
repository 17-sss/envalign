# Envalign

[English](../../README.md) | **한국어** | [日本語](./README.ja.md) | [简体中文](./README.zh-CN.md) | [Español](./README.es.md)

Envalign은 `.env.example` 같은 템플릿 환경 파일이 업데이트되었을 때, `.gitignore`에 포함된 로컬 `.env`(또는 `.env.local`)의 기존 값·따옴표·멀티라인·주석을 보존하면서 안전하게 동기화하고 검증하는 Go CLI입니다.

- **안전 우선 기본값**: 로컬에 이미 있는 키의 값(의도적으로 비워둔 `KEY=` 포함)은 덮어쓰지 않고, 템플릿에서 사라진 키도 `--prune`을 명시하지 않으면 파일 하단 `# --- Extra / Deprecated (not in template) ---` 섹션에 보존합니다.
- **무손실 파싱**: 값 내부 `=`, 쌍따옴표/홑따옴표/백틱 멀티라인 값(PEM 키 등), 인라인 주석, 템플릿에 주석 처리된 옵션 키(`# REDIS_URL=...`)의 활성 값 인플레이스 유지, CRLF/BOM을 보존합니다.
- **시크릿 출력 금지**: 요약·`--dry-run`·`check` 출력에는 키 이름과 개수만 표시하고 기존 로컬 값은 출력하지 않습니다.

## 설치

환경에 맞는 설치 경로를 선택할 수 있습니다(공개 배포 이후에는 별도 빌드 없이 npm·`go install`로 바로 실행됩니다).

- **npm / npx** (Node.js 18 이상, GitHub Releases의 macOS/Linux/Windows `amd64`/`arm64` 사전 빌드 바이너리를 내려받아 `SHA256SUMS` 검증 후 `envalign` 명령 제공):

  ```sh
  npx envalign-cli --dry-run
  npm install -g envalign-cli
  ```

- **Go** (Go 1.23 이상):

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **소스에서 빌드** (로컬 체크아웃에서 바로 실행 가능):

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## 첫 동기화 실행하기

저장소 루트에서 바이너리를 빌드한 뒤(전역 설치했다면 `envalign`으로 실행) 임시 디렉터리에서 바로 동작을 확인할 수 있습니다.

```sh
go build -o ./bin/envalign ./cmd/envalign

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

./bin/envalign --dir "$tmp" --dry-run
./bin/envalign --dir "$tmp" --backup
```

`--dry-run`은 파일을 수정하지 않고 추가될 키(`NEW_FLAG`)와 하단 섹션에 유지될 키(`OLD_SECRET`)를 미리 보여줍니다. 이어서 `--backup`으로 실행하면 원본을 `$tmp/.env.bak`에 백업하고 `$tmp/.env`를 원자적으로 갱신합니다.

- `PORT`는 기존 값 `8080`을 유지하면서 템플릿의 인라인 주석(`# local dev port`)을 이어받습니다.
- `NEW_FLAG=false`가 템플릿 위치에 추가됩니다.
- 주석 처리된 옵션 키 `# REDIS_URL=...` 자리에 활성 값 `REDIS_URL=redis://127.0.0.1:6379`가 그대로 유지됩니다.
- 템플릿에 없는 `OLD_SECRET=keep-me`는 하단 Extra 섹션으로 보존됩니다.

확인이 끝나면 임시 디렉터리를 정리합니다(`rm -rf "$tmp"`).

## 파일 자동 탐지와 주요 옵션

템플릿과 타겟 경로를 생략하면 지정한 디렉터리(`--dir`, 기본 `.`)에서 아래 후보를 찾습니다.

- **템플릿 후보**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **타겟 후보**: `.env`, `.env.local` (둘 다 없으면 `.env`를 대상으로 삼음)

후보가 2개 이상 발견되면 임의로 덮어쓰지 않고 오류를 반환합니다. 이 경우 위치 인자(`<template> <target>`)나 `-t`/`-o` 플래그로 명시합니다.

```sh
./bin/envalign .env.template .env.local
./bin/envalign sync --template .env.sample --target .env.local --backup
```

| 플래그 | 설명 |
| --- | --- |
| `-t, --template <path>` | 기준 템플릿 파일 경로 |
| `-o, --target <path>` | 동기화 대상 로컬 환경 파일 경로 |
| `-d, --dir <path>` | 상대 경로·자동 탐지 기준 디렉터리 (기본 `.`) |
| `-n, --dry-run` | 파일을 수정하지 않고 변경 요약만 출력 |
| `-c, --check` | 파일을 수정하지 않고 누락 키·타겟 부재 여부를 검사 (`envalign check`와 동일) |
| `--strict` | `check` 모드에서 템플릿에 없는 extra 키도 실패(종료 코드 `1`)로 처리 |
| `--prune` | 템플릿에 없는 키를 하단 섹션에 남기지 않고 제거 |
| `-b, --backup` | 기존 타겟을 덮어쓰기 전에 `<target>.bak` 생성 |
| `-i, --interactive` | 새로 추가되는 키의 값을 표준 입력으로 프롬프트 |
| `-v, --version` | 내장된 `VERSION` 기준 버전 출력 (`envalign version`과 동일) |

## Git 훅 및 CI 연동 (`check`)

`envalign check`는 정상일 때 `0`, 누락 키나 타겟 파일 부재가 감지되면(또는 `--strict` 시 extra 키가 있으면) `1`, 인자·파싱·파일 오류일 때 `2`를 반환합니다. `lefthook`, `husky`, CI에 한 줄로 연결할 수 있습니다.

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign check
```

## 로컬 검증

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[문서 목록](../README.md) | [릴리스 관리](../release-management.md) | [작업 지침](../../AGENTS.md) | [라이선스](../../LICENSE)
