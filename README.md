# Envkeep

Envkeep은 `.env.example` 같은 템플릿 파일이 업데이트되었을 때, `.gitignore`에 포함된 로컬 `.env`(또는 `.env.local`)의 기존 값·주석·레이아웃을 보존하면서 안전하게 동기화하고 검증하기 위한 Go CLI 도구입니다.

## 현재 저장소 상태

이 저장소는 초기 설정 단계이며, 현재 저장소 운영 기반과 PR 기반 릴리스 자동화가 먼저 구성되어 있습니다.

* **준비됨**: [작업 지침](AGENTS.md), [라이선스](LICENSE), 단일 버전 파일([VERSION](VERSION)), PR 기반 버저닝·라벨 동기화 스크립트(`scripts/`), GitHub Actions 워크플로(`.github/workflows/`), 릴리스 자동화 테스트(`tests/release.test.mjs`)
* **아직 없음**: Go 모듈(`go.mod`), `envkeep` CLI 바이너리(파서·동기화·`--check`), 배포 패키지

## 지금 검증하기

Node.js 22 이상과 Git이 있으면 외부 패키지 설치 없이 저장소 루트에서 릴리스 자동화 테스트를 바로 실행할 수 있습니다.

```sh
node --test tests/release.test.mjs
```

성공하면 SemVer 검증, 라벨 규칙, 임시 Git 저장소 기반 릴리스 시뮬레이션, 워크플로 계약 테스트가 모두 통과하고 종료 코드 `0`으로 끝납니다. 이 명령은 현재 작업 트리나 원격 저장소를 변경하지 않습니다.

GitHub 원격 저장소를 연결하고 `gh`에 로그인한 상태라면 아래 명령으로 관리 대상 릴리스 라벨 변경 예정 내역을 미리 볼 수 있습니다. 실제 적용은 `--apply`를 붙입니다.

```sh
node scripts/release-labels.mjs
```

## 계획된 CLI 범위

Go 구현 단계에서 아래 동작을 순서대로 구축할 예정입니다.

| 영역 | 계획 |
| --- | --- |
| 유연한 파일 지정 | `.env.example`·`.env.sample`·`.env.template` 등 템플릿과 `.env`·`.env.local` 등 타겟 파일명 명시 및 안전한 자동 탐지 |
| 무손실 파싱 | 멀티라인 따옴표 값, 값 내부 `=`, 인라인 주석, 주석 처리된 옵션 키, 빈 값(`KEY=`)과 키 미존재 구분 |
| 안전 우선 동기화 | 템플릿의 순서·주석 유지, 기존 로컬 값 보존, 템플릿에서 제거된 키는 기본 보존 후 명시적 제거 옵션 및 `--dry-run` 제공 |
| 훅·CI 연동 | 누락·불일치 시 0이 아닌 종료 코드를 반환하는 `--check` 모드로 `lefthook`, `husky`, CI에 연결 |

## 관련 문서

* [릴리스 관리](docs/release-management.md) — PR 라벨 규칙, `VERSION` 갱신, `vX.Y.Z` 태그·Release 자동화, `ci:skip` 정책
* [작업 지침](AGENTS.md) — 설계 경계, Git 브랜치·커밋 규칙, 검증 기준
