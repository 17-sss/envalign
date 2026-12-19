# Envalign

[English](../../README.md) | [한국어](./README.ko.md) | [日本語](./README.ja.md) | **简体中文** | [Español](./README.es.md)

Envalign 是一个 Go CLI 工具：当 `.env.example` 等模板文件更新时，在不丢失已有值、引号、多行内容和注释的前提下，安全同步并检查被 `.gitignore` 忽略的本地环境文件（如 `.env` 或 `.env.local`）。

- **默认安全**: 保留本地已有的键和值（包括刻意留空的 `KEY=`）。模板中已移除的键默认不会被删除，而是保留在文件底部的 `# --- Extra / Deprecated (not in template) ---` 区域，除非显式传入 `--prune`。
- **无损解析**: 保留值中的 `=`、双引号/单引号/反引号多行值（如 PEM 密钥）、行内注释、模板中注释掉的可选键（`# REDIS_URL=...`）对应的本地启用值（原位保留），以及 CRLF/BOM。
- **不回显密钥**: 摘要、`--dry-run` 和 `check` 输出仅显示键名与数量，不输出已有本地值。

## 安装

根据使用环境选择合适的方式（公开发布后可直接通过 npm 或 `go install` 安装，无需本地编译）：

- **npm / npx**（Node.js 18+，从 GitHub Releases 下载 macOS/Linux/Windows `amd64`/`arm64` 预编译二进制并校验 `SHA256SUMS`，全局安装后提供 `envalign` 命令）：

  ```sh
  npx envalign-cli --dry-run
  npm install -g envalign-cli
  ```

- **Go**（Go 1.23+）：

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **从源码构建**（在本地仓库目录即可直接运行）：

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## 运行第一次同步

在仓库根目录构建二进制文件（若已全局安装可直接运行 `envalign`），并在临时目录中运行示例。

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

`--dry-run` 不会修改文件，仅预览将新增的 `NEW_FLAG` 以及将保留在底部区域的 `OLD_SECRET`。接着使用 `--backup` 执行，会先将原文件备份到 `$tmp/.env.bak`，再原子更新 `$tmp/.env`：

- `PORT` 保留原有值 `8080`，并继承模板中的行内注释（`# local dev port`）。
- `NEW_FLAG=false` 插入到模板对应的位置。
- 注释可选键 `# REDIS_URL=...` 的位置会原位保留已启用的 `REDIS_URL=redis://127.0.0.1:6379`。
- 模板中不存在的 `OLD_SECRET=keep-me` 会保留在底部 Extra 区域。

验证完成后清理临时目录（`rm -rf "$tmp"`）。

## 文件自动检测与常用参数

省略模板和目标路径时，Envalign 会在 `--dir`（默认 `.`）中查找以下候选文件：

- **模板候选**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **目标候选**: `.env`, `.env.local`（两者都不存在时默认使用 `.env`）

若匹配到多个候选文件，Envalign 会直接报错而不会猜测覆盖。请通过位置参数（`<template> <target>`）或 `-t`/`-o` 显式指定：

```sh
./bin/envalign .env.template .env.local
./bin/envalign sync --template .env.sample --target .env.local --backup
```

| 参数 | 说明 |
| --- | --- |
| `-t, --template <path>` | 模板环境文件路径 |
| `-o, --target <path>` | 目标本地环境文件路径 |
| `-d, --dir <path>` | 路径解析与自动检测基准目录（默认 `.`） |
| `-n, --dry-run` | 仅预览变更，不写入文件 |
| `-c, --check` | 仅检查同步状态，不修改文件（同 `envalign check`） |
| `--strict` | 配合 `check`/`--check`，存在模板外 extra 键时也返回失败（退出码 `1`） |
| `--prune` | 删除模板中不再存在的键，而非保留在 Extra 区域 |
| `-b, --backup` | 覆盖已有目标文件前先写入 `<target>.bak` |
| `-i, --interactive` | 通过标准输入交互填写新增键的值 |
| `-v, --version` | 输出内嵌 `VERSION` 版本号（同 `envalign version`） |

## Git 钩子与 CI 集成（`check`）

`envalign check` 同步一致时返回退出码 `0`，缺少必需键或目标文件（或在 `--strict` 下存在 extra 键）时返回 `1`，参数/解析/I/O 错误时返回 `2`。可直接接入 `lefthook`、`husky` 或 CI：

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign check
```

## 本地验证

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[文档索引](../README.md) | [发布管理（韩语）](../release-management.md) | [开发指南（韩语）](../../AGENTS.md) | [许可证](../../LICENSE)
