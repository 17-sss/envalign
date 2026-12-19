# Envalign

**English** | [한국어](docs/readme/README.ko.md) | [日本語](docs/readme/README.ja.md) | [简体中文](docs/readme/README.zh-CN.md) | [Español](docs/readme/README.es.md)

Envalign is a Go CLI that synchronizes and checks gitignored local env files (such as `.env` or `.env.local`) against an updated template (such as `.env.example`, `.env.sample`, or `.env.template`) without losing existing values, quotes, multiline entries, or comments.

- **Safe by default**: Existing local values (including intentionally blank `KEY=`) are preserved. Keys removed from the template are kept under `# --- Extra / Deprecated (not in template) ---` unless you explicitly pass `--prune`.
- **Lossless parsing**: Preserves `=` inside values, double/single/backtick multiline values (such as PEM keys), inline comments, active values for commented optional keys (`# REDIS_URL=...`) in place, and CRLF/BOM markers.
- **No secret echo**: Summary, `--dry-run`, and `check` output print key names and counts only—never existing local secret values.

## Installation

Choose the option that fits your environment (once published publicly, npm and `go install` require no local build):

- **npm / npx** (Node.js 18+; installs the `envalign` CLI by downloading the prebuilt binary for macOS/Linux/Windows `amd64`/`arm64` from GitHub Releases and verifying `SHA256SUMS`):

  ```sh
  npx envalign-cli --dry-run
  npm install -g envalign-cli
  ```

- **Go** (Go 1.23+):

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **From source** (works directly in a local checkout):

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## Sync your first env file

From the repository root, build the binary (or substitute `envalign` if installed globally) and run a disposable example.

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

`--dry-run` leaves files untouched and reports that `NEW_FLAG` would be added and `OLD_SECRET` would be kept in the extra section. Running with `--backup` saves the original file to `$tmp/.env.bak` and atomically updates `$tmp/.env`:

- `PORT` keeps `8080` and inherits the template inline comment (`# local dev port`).
- `NEW_FLAG=false` is inserted at its template position.
- `# REDIS_URL=...` is replaced in place with the active value `REDIS_URL=redis://127.0.0.1:6379`.
- `OLD_SECRET=keep-me` is preserved in the bottom extra section.

Remove the temporary directory when done (`rm -rf "$tmp"`).

## File auto-detection and flags

When template and target paths are omitted, Envalign checks `--dir` (default `.`) for:

- **Templates**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **Targets**: `.env`, `.env.local` (defaults to `.env` when neither exists)

If more than one candidate matches, Envalign exits with an error instead of guessing. Pass explicit positional paths (`<template> <target>`) or `-t`/`-o`:

```sh
./bin/envalign .env.template .env.local
./bin/envalign sync --template .env.sample --target .env.local --backup
```

| Flag | Description |
| --- | --- |
| `-t, --template <path>` | Template env file path |
| `-o, --target <path>` | Target local env file path |
| `-d, --dir <path>` | Working directory for resolution and auto-detection (default `.`) |
| `-n, --dry-run` | Preview changes without modifying files |
| `-c, --check` | Check sync status without modifying files (same as `envalign check`) |
| `--strict` | With `check`/`--check`, also fail (exit code `1`) when extra keys exist |
| `--prune` | Remove target-only keys instead of preserving them in the extra section |
| `-b, --backup` | Write `<target>.bak` before overwriting an existing target |
| `-i, --interactive` | Prompt on stdin for values of newly added keys |
| `-v, --version` | Print embedded `VERSION` (same as `envalign version`) |

## Git hooks and CI (`check`)

`envalign check` exits `0` when in sync, `1` when required keys or the target file are missing (or extra keys exist under `--strict`), and `2` on usage, parse, or I/O errors. Wire it directly into `lefthook`, `husky`, or CI:

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign check
```

## Local verification

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[Documentation](docs/README.md) | [Release management (Korean)](docs/release-management.md) | [Agent guide (Korean)](AGENTS.md) | [License](LICENSE)
