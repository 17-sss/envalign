# Envalign documentation / 문서 목록

| Language | README |
| --- | --- |
| English | [Quick start](../README.md) |
| 한국어 | [시작하기](readme/README.ko.md) |
| 日本語 | [クイックスタート](readme/README.ja.md) |
| 简体中文 | [快速开始](readme/README.zh-CN.md) |
| Español | [Inicio rápido](readme/README.es.md) |

The maintenance and release references below are in Korean.

## Package layout / 패키지 구조

| Path | Role |
| --- | --- |
| `cmd/envalign` | CLI 진입점 (Go 빌드 시 `envalign` 바이너리) |
| `internal/dotenv` | 무손실 `.env` 파서·시리얼라이저(멀티라인, 인라인 주석, 주석 옵션 키, CRLF/BOM, 미인식 구문·단독 CR 감지) |
| `internal/sync` | 순수 동기화·마스킹 diff·빈 값 검사 엔진(안전 우선 보존, Extra 섹션, `--prune`, `--diff`, 인터랙티브 값 인용) |
| `internal/resolve` | 템플릿·타겟 경로 해석, 모호성·심볼릭 링크·특수 파일·경로 충돌 및 `..` 순회 검증 |
| `internal/config` | `.envalign.json` 다중 타겟 설정 탐지·검증·기본 옵션 병합 |
| `internal/cli` | 인자 파싱, 출력 포맷팅, 디렉터리 핸들 고정 원자적 파일 쓰기·백업·소유권/Linux POSIX ACL 보존 및 스냅샷 검증 |
| `version.go` | 루트 [VERSION](../VERSION) 임베딩 및 `-ldflags` 오버라이드 |
| `bin/envalign.js`, `scripts/npm-runtime.mjs`, `scripts/install.mjs` | npm 래퍼 진입점(`envalign-cli` 및 단축 별칭 `envalign` 제공) 및 `SHA256SUMS` 검증 기반 바이너리 다운로더 |
| `scripts/build-release-assets.mjs`, `scripts/verify-release-assets.mjs`, `scripts/pack-check.mjs` | 6개 플랫폼 릴리스 아카이브 빌드, 공개 에셋 다운로드·SHA-256 검증, npm 타르볼 계약 검사 |
| `scripts/release.mjs`, `scripts/release-versioning.mjs`, `scripts/release-labels.mjs`, `scripts/github-api.mjs` | PR 라벨·버전 검증, `VERSION`/`package.json` 자동 갱신, 태그·GitHub Release 발행, 라벨 동기화 |

## Maintenance / 유지보수

- `go vet ./...` — Go 정적 검사
- `go test -race ./...` — 파서·동기화·탐지·CLI 전체 테스트
- `node --test tests/*.test.mjs` — PR 라벨·버전·릴리스·npm 래퍼 종단 간 테스트
- `node scripts/pack-check.mjs` — npm 배포 타르볼 파일 목록 및 실행 권한 검사
- [릴리스 관리](release-management.md) — PR 라벨 정책, `VERSION`/`package.json` 동기화, 6개 플랫폼 바이너리 릴리스, OIDC npm 배포, `ci:skip`
- [작업 지침](../AGENTS.md) — 설계 원칙, 다국어 문서 규칙, Git 브랜치·커밋 규칙
- [라이선스](../LICENSE) — MIT License
