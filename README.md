# Envalign

**English** | [한국어](docs/readme/README.ko.md) | [日本語](docs/readme/README.ja.md) | [简体中文](docs/readme/README.zh-CN.md) | [Español](docs/readme/README.es.md)

Envalign is a Go CLI that synchronizes and checks gitignored local env files (such as `.env` or `.env.local`) against an updated template (such as `.env.example`, `.env.sample`, or `.env.template`) without losing existing values, quotes, multiline entries, or comments.

- **Safe by default**: Existing local values (including intentionally blank `KEY=`) are preserved, along with existing file permissions, Unix UID/GID ownership, and Linux POSIX access ACLs. Keys removed from the template—along with local-only comments and commented-out entries—are preserved under `# --- Extra / Deprecated (not in template) ---` unless you explicitly pass `--prune`. Symlink or non-regular targets, unrecognized syntax or duplicate active template keys, path/backup collisions, and concurrent edits detected before the final atomic rename abort safely instead of overwriting data (uncoordinated writes racing inside the final filesystem rename window cannot be eliminated without external file locking).
- **Lossless parsing**: Preserves `=` inside values, double/single/backtick multiline values (such as PEM keys), inline comments, active values for commented optional keys (`# REDIS_URL=...`) in place, and CRLF/BOM markers.
- **No secret echo**: Summary, `--dry-run`, `--diff`, and `check` output never print existing local secret values or local-only comments—masked diffs replace local values with `<preserved>` or `<redacted>` and redact non-template comments.
- **Monorepo ready**: Configure multiple template/target pairs in `.envalign.json` and sync or check all of them in a single command.

## Installation

Choose the option that fits your environment:

- **npm / npx** (Node.js 18+; downloads the prebuilt binary for macOS/Linux/Windows `amd64`/`arm64` from GitHub Releases and verifies `SHA256SUMS`; global install registers both `envalign-cli` and the short alias `envalign`):

  ```sh
  npx envalign-cli --dry-run --diff
  npm install -g envalign-cli
  ```

- **Go** (Go 1.25+; installs the `envalign` binary):

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **From source** (works directly in a local checkout):

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## Sync your first env file

Run a disposable example with `envalign-cli` (or prefix commands with `npx ` without installing globally; if installed via Go or built locally, substitute `envalign` or `./bin/envalign`):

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

`--dry-run --diff` leaves files untouched and prints a masked unified diff (`PORT=<preserved> # local dev port`, `+NEW_FLAG=false`, `OLD_SECRET=<preserved>`) without revealing local values. Running with `--backup` saves the original file to `$tmp/.env.bak` and atomically updates `$tmp/.env`:

- `PORT` keeps `8080` and inherits the template inline comment (`# local dev port`).
- `NEW_FLAG=false` is inserted at its template position.
- `# REDIS_URL=...` is replaced in place with the active value `REDIS_URL=redis://127.0.0.1:6379`.
- `OLD_SECRET=keep-me` is preserved in the bottom extra section.

Remove the temporary directory when done (`rm -rf "$tmp"`).

## File auto-detection and flags

When template and target paths are omitted, Envalign first checks for `.envalign.json` in `--dir` (default `.`). If no config file is present, it searches `--dir` for:

- **Templates**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **Targets**: `.env`, `.env.local` (defaults to `.env` when neither exists)

If more than one candidate matches, Envalign exits with an error instead of guessing. Pass explicit positional paths (`<template> <target>`) or `-t`/`-o` (explicit paths also bypass an auto-discovered `.envalign.json`):

```sh
envalign-cli .env.template .env.local
envalign-cli sync --template .env.sample --target .env.local --backup
```

| Flag | Description |
| --- | --- |
| `--config <path>` | Multi-target JSON config path (auto-detects `.envalign.json` in `--dir`) |
| `-t, --template <path>` | Template env file path |
| `-o, --target <path>` | Target local env file path |
| `-d, --dir <path>` | Working directory for resolution and auto-detection (default `.`) |
| `-n, --dry-run` | Preview changes without modifying files |
| `--diff` | With `--dry-run` or `check`, print a masked unified diff (`<preserved>`/`<redacted>`) |
| `-c, --check` | Check sync status without modifying files (same as `envalign-cli check`) |
| `--strict` | With `check`/`--check`, also fail (exit code `1`) when extra keys exist |
| `--disallow-empty` | With `check`/`--check`, also fail (exit code `1`) when a present template key has an empty value |
| `--prune` | Remove target-only keys and local-only comments/entries instead of preserving them in the extra section |
| `-b, --backup` | Write `<target>.bak` (`0600` on Unix; inherits parent directory ACLs on Windows) before overwriting an existing target |
| `-i, --interactive` | Prompt on stdin for values of newly added keys |
| `-v, --version` | Print embedded `VERSION` (same as `envalign-cli version`) |
| `-h, --help` | Show usage and flag summary (same as `envalign-cli help`) |

## Multi-file / monorepo configuration (`.envalign.json`)

Place a `.envalign.json` file at your repository root (or pass `--config <path>`) to manage multiple env pairs in one command. Relative paths are resolved from the config file's directory, and top-level options (`strict`, `disallowEmpty`, `prune`, `backup`) act as defaults that each target or CLI flag can override:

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

All configured targets are validated and parsed before any file is written, and collisions across targets, templates, backups, and the config file are rejected.

## Git hooks and CI (`check`)

`envalign-cli check` exits `0` when in sync, `1` when required keys or the target file are missing (or extra keys under `--strict`, or empty values under `--disallow-empty`), and `2` on usage, config, parse, or I/O errors. Wire it directly into `lefthook`, `husky`, or CI:

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign-cli check --disallow-empty
```

## Local verification

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[Documentation](docs/README.md) | [Release management (Korean)](docs/release-management.md) | [Agent guide (Korean)](AGENTS.md) | [License](LICENSE)
