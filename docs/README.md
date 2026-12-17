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
| `cmd/envalign` | CLI 진입점 (`envalign` 바이너리) |
| `internal/dotenv` | 무손실 `.env` 파서·시리얼라이저(멀티라인, 인라인 주석, 주석 옵션 키, CRLF/BOM) |
| `internal/sync` | 순수 동기화·diff 엔진(안전 우선 보존, Extra 섹션, `--prune`, 인터랙티브 값 인용) |
| `internal/resolve` | 템플릿·타겟 경로 해석 및 모호성·동일 파일 차단 |
| `internal/cli` | 인자 파싱, 출력 포맷팅, 원자적 파일 쓰기·백업 |
| `version.go` | 루트 [VERSION](../VERSION) 임베딩 및 `-ldflags` 오버라이드 |

## Maintenance / 유지보수

- `go vet ./...` — Go 정적 검사
- `go test -race ./...` — 파서·동기화·탐지·CLI 전체 테스트
- `node --test tests/release.test.mjs` — PR 라벨·버전·워크플로 자동화 테스트
- [릴리스 관리](release-management.md) — PR 라벨 정책, `VERSION` 갱신, `vX.Y.Z` 태그·Release 자동화, `ci:skip`
- [작업 지침](../AGENTS.md) — 설계 원칙, 다국어 문서 규칙, Git 브랜치·커밋 규칙
- [라이선스](../LICENSE) — MIT License
