# Envalign

[English](../../README.md) | [한국어](./README.ko.md) | [日本語](./README.ja.md) | **简体中文** | [Español](./README.es.md)

Envalign 是一个 Go CLI 工具：当 `.env.example` 等模板文件更新时，在不丢失已有值、引号、多行内容和注释的前提下，安全同步并检查被 `.gitignore` 忽略的本地环境文件（如 `.env` 或 `.env.local`）。

- **默认安全**: 保留本地已有的键和值（包括刻意留空的 `KEY=`），并保留原有文件权限、Unix UID/GID 所有权及 Linux POSIX 访问 ACL。模板中已移除的键以及本地专用注释和被注释的条目默认不会被删除，而是保留在文件底部的 `# --- Extra / Deprecated (not in template) ---` 区域，除非显式传入 `--prune`。遇到符号链接或非普通文件目标、无法识别的语法或模板中的重复启用键、路径/备份冲突或在最终原子替换前检测到的并发修改时会安全中止而非覆盖（不过，若无外部文件锁，仍无法完全消除最终文件系统重命名瞬间窗口内的外部并发写入）。
- **无损解析**: 保留值中的 `=`、双引号/单引号/反引号多行值（如 PEM 密钥）、行内注释、模板中注释掉的可选键（`# REDIS_URL=...`）对应的本地启用值（原位保留），以及 CRLF/BOM。
- **不回显密钥**: 摘要、`--dry-run`、`--diff` 和 `check` 输出绝不泄露已有本地密钥值或本地专用注释，脱敏 diff 会将本地值替换为 `<preserved>` 或 `<redacted>` 并对非模板注释脱敏。
- **支持 Monorepo**: 可通过 `.envalign.json` 配置多组模板/目标环境文件，一条命令完成全部同步或检查。

## 安装

根据使用环境选择合适的方式：

- **npm / npx**（Node.js 18+，从 GitHub Releases 下载 macOS/Linux/Windows `amd64`/`arm64` 预编译二进制并校验 `SHA256SUMS`；全局安装后同时提供 `envalign-cli` 与简短别名 `envalign` 命令）：

  ```sh
  npx envalign-cli --dry-run --diff
  npm install -g envalign-cli
  ```

- **Go**（Go 1.25+，安装 `envalign` 二进制）：

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **从源码构建**（在本地仓库目录即可直接运行）：

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## 运行第一次同步

使用 `envalign-cli`（若未全局安装可在命令前加 `npx `；通过 Go 安装或本地构建时替换为 `envalign` 或 `./bin/envalign`），在临时目录中运行示例：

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

`--dry-run --diff` 不会修改文件，而是输出脱敏后的 unified diff（`PORT=<preserved> # local dev port`、`+NEW_FLAG=false`、`OLD_SECRET=<preserved>`），不泄露本地值。接着使用 `--backup` 执行，会先将原文件备份到 `$tmp/.env.bak`，再原子更新 `$tmp/.env`：

- `PORT` 保留原有值 `8080`，并继承模板中的行内注释（`# local dev port`）。
- `NEW_FLAG=false` 插入到模板对应的位置。
- 注释可选键 `# REDIS_URL=...` 的位置会原位保留已启用的 `REDIS_URL=redis://127.0.0.1:6379`。
- 模板中不存在的 `OLD_SECRET=keep-me` 会保留在底部 Extra 区域。

验证完成后清理临时目录（`rm -rf "$tmp"`）。

## 文件自动检测与常用参数

省略模板和目标路径时，Envalign 会先检查 `--dir`（默认 `.`）中是否存在 `.envalign.json`。若不存在配置文件，则查找以下候选文件：

- **模板候选**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **目标候选**: `.env`, `.env.local`（两者都不存在时默认使用 `.env`）

若匹配到多个候选文件，Envalign 会直接报错而不会猜测覆盖。请通过位置参数（`<template> <target>`）或 `-t`/`-o` 显式指定（显式路径也会覆盖自动发现的 `.envalign.json`）：

```sh
envalign-cli .env.template .env.local
envalign-cli sync --template .env.sample --target .env.local --backup
```

| 参数 | 说明 |
| --- | --- |
| `--config <path>` | 多目标 JSON 配置文件路径（自动检测 `--dir` 中的 `.envalign.json`） |
| `-t, --template <path>` | 模板环境文件路径 |
| `-o, --target <path>` | 目标本地环境文件路径 |
| `-d, --dir <path>` | 路径解析与自动检测基准目录（默认 `.`） |
| `-n, --dry-run` | 仅预览变更，不写入文件 |
| `--diff` | 配合 `--dry-run` 或 `check` 输出脱敏 unified diff（`<preserved>`/`<redacted>`） |
| `-c, --check` | 仅检查同步状态，不修改文件（同 `envalign-cli check`） |
| `--strict` | 配合 `check`/`--check`，存在模板外 extra 键时也返回失败（退出码 `1`） |
| `--disallow-empty` | 配合 `check`/`--check`，已存在的模板键值为空（`KEY=`）时也返回失败（退出码 `1`） |
| `--prune` | 删除模板中不存在的键以及本地专用注释/被注释条目，而非保留在 Extra 区域 |
| `-b, --backup` | 覆盖已有目标文件前先写入 `<target>.bak`（Unix 上为 `0600` 权限，Windows 上继承父目录 ACL） |
| `-i, --interactive` | 通过标准输入交互填写新增键的值 |
| `-v, --version` | 输出内嵌 `VERSION` 版本号（同 `envalign-cli version`） |
| `-h, --help` | 显示用法与参数说明（同 `envalign-cli help`） |

## 多文件 / Monorepo 配置（`.envalign.json`）

在仓库根目录放置 `.envalign.json`（或传入 `--config <path>`），即可一条命令管理多组环境文件。相对路径基于配置文件所在目录解析，顶层选项（`strict`、`disallowEmpty`、`prune`、`backup`）作为默认值，可被单个目标或 CLI 参数覆盖：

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

写入任何文件前都会先校验并解析全部目标，并拒绝目标、模板、备份与配置文件之间的任何路径冲突。

## Git 钩子与 CI 集成（`check`）

`envalign-cli check` 同步一致时返回退出码 `0`，缺少必需键或目标文件（以及 `--strict` 下的 extra 键或 `--disallow-empty` 下的空值）时返回 `1`，参数/配置/解析/I/O 错误时返回 `2`。可直接接入 `lefthook`、`husky` 或 CI：

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign-cli check --disallow-empty
```

## 本地验证

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[文档索引](../README.md) | [发布管理（韩语）](../release-management.md) | [开发指南（韩语）](../../AGENTS.md) | [许可证](../../LICENSE)
