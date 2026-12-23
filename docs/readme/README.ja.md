# Envalign

[English](../../README.md) | [한국어](./README.ko.md) | **日本語** | [简体中文](./README.zh-CN.md) | [Español](./README.es.md)

Envalign は、`.env.example` などのテンプレート環境ファイルが更新された際に、`.gitignore` 対象のローカル環境ファイル（`.env` や `.env.local`）の既存の値・クォート・複数行の値・コメントを保持したまま安全に同期・検証する Go 製 CLI です。

- **安全優先のデフォルト**: 既存のローカル値（意図的に空にした `KEY=` を含む）と、既存のファイル権限・Unix UID/GID 所有者・Linux POSIX アクセス ACL を保持します。テンプレートから消えたキーやローカル専用のコメント・コメントアウト設定も、`--prune` を明示しない限りファイル末尾の `# --- Extra / Deprecated (not in template) ---` セクションに保持します。シンボリックリンク・特殊ファイルのターゲット、未認識の構文やテンプレート内の重複有効キー、パス/バックアップ衝突、最終的なアトミック置換前の検証で検知された同時変更は上書きせず安全に中断します（ただし、最終リネーム直前のわずかな競合ウィンドウ内の外部同時書き込みは外部ファイルロックなしには完全に防げません）。
- **ロスレス解析**: 値に含まれる `=`、ダブル/シングル/バッククォートの複数行値（PEM 鍵など）、インラインコメント、テンプレート側でコメントアウトされた任意キー（`# REDIS_URL=...`）の有効値のそのまま保持、CRLF/BOM を維持します。
- **シークレット非出力**: サマリー・`--dry-run`・`--diff`・`check` の出力で既存のローカル値やローカル専用コメントは表示しません。マスク付き diff ではローカル値を `<preserved>` や `<redacted>` に、テンプレート外コメントもマスク表記に置換します。
- **モノレポ対応**: `.envalign.json` に複数のテンプレート/ターゲット組を定義し、1 回のコマンドでまとめて同期・検証できます。

## インストール

環境に合わせてインストール方法を選択できます。

- **npm / npx**（Node.js 18 以上、GitHub Releases の macOS/Linux/Windows `amd64`/`arm64` 事前ビルドバイナリを取得し `SHA256SUMS` を検証して実行。グローバルインストールすると `envalign-cli` と短縮エイリアス `envalign` の両方を提供）:

  ```sh
  npx envalign-cli --dry-run --diff
  npm install -g envalign-cli
  ```

- **Go**（Go 1.25 以上、`envalign` バイナリをインストール）:

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **ソースからビルド**（ローカルチェックアウトですぐに実行可能）:

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## はじめての同期を実行する

`envalign-cli`（グローバルインストールしない場合は先頭に `npx ` を付与、Go インストールまたはローカルビルド時は `envalign` / `./bin/envalign` に置き換え）を使い、一時ディレクトリで動作を確認できます。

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

`--dry-run --diff` はファイルを変更せず、ローカル値をマスクした unified diff（`PORT=<preserved> # local dev port`、`+NEW_FLAG=false`、`OLD_SECRET=<preserved>`）を表示します。続いて `--backup` 付きで実行すると、元ファイルを `$tmp/.env.bak` に保存したうえで `$tmp/.env` をアトミックに更新します。

- `PORT` は既存の値 `8080` を保ちつつ、テンプレートのインラインコメント（`# local dev port`）を引き継ぎます。
- `NEW_FLAG=false` がテンプレートの位置に追加されます。
- コメントアウトされた任意キー `# REDIS_URL=...` の位置に、有効な `REDIS_URL=redis://127.0.0.1:6379` がそのまま残ります。
- テンプレートにない `OLD_SECRET=keep-me` は末尾の Extra セクションに保持されます。

確認が終わったら一時ディレクトリを削除します（`rm -rf "$tmp"`）。

## 自動検出と主なフラグ

テンプレートとターゲットのパスを省略すると、まず `--dir`（既定 `.`）内の `.envalign.json` を探します。設定ファイルが無い場合は次の候補を探します。

- **テンプレート候補**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **ターゲット候補**: `.env`, `.env.local`（どちらも無い場合は `.env` を対象とする）

候補が複数見つかった場合は推測で上書きせずエラーを返します。位置引数（`<template> <target>`）または `-t`/`-o` で明示してください（明示パスを指定すると自動検出の `.envalign.json` より優先されます）。

```sh
envalign-cli .env.template .env.local
envalign-cli sync --template .env.sample --target .env.local --backup
```

| フラグ | 説明 |
| --- | --- |
| `--config <path>` | マルチターゲット JSON 設定のパス（`--dir` の `.envalign.json` を自動検出） |
| `-t, --template <path>` | 基準テンプレートファイルのパス |
| `-o, --target <path>` | 同期先ローカル環境ファイルのパス |
| `-d, --dir <path>` | パス解決・自動検出の基準ディレクトリ（既定 `.`） |
| `-n, --dry-run` | ファイルを変更せず変更サマリーのみ出力 |
| `--diff` | `--dry-run` または `check` でローカル値をマスクした unified diff を出力（`<preserved>`/`<redacted>`） |
| `-c, --check` | ファイルを変更せず不足キー・ターゲット不在を検査（`envalign-cli check` と同じ） |
| `--strict` | `check` モードでテンプレートにない extra キーも失敗（終了コード `1`）にする |
| `--disallow-empty` | `check` モードで値が空のテンプレートキー（`KEY=`）も失敗（終了コード `1`）にする |
| `--prune` | テンプレートにないキーやローカル専用コメント・コメントアウト項目を Extra セクションに残さず削除する |
| `-b, --backup` | 既存ターゲットを上書きする前に `<target>.bak` を作成する（Unix では `0600` 権限、Windows では親ディレクトリの ACL を継承） |
| `-i, --interactive` | 新規追加されるキーの値を標準入力で対話入力する |
| `-v, --version` | 埋め込まれた `VERSION` を表示（`envalign-cli version` と同じ） |
| `-h, --help` | 使い方とフラグ一覧を表示（`envalign-cli help` と同じ） |

## マルチファイル / モノレポ設定（`.envalign.json`）

リポジトリルートに `.envalign.json` を配置（または `--config <path>` を指定）すると、複数の環境ファイル組を一度に管理できます。相対パスは設定ファイルのディレクトリ基準で解決され、トップレベルのオプション（`strict`, `disallowEmpty`, `prune`, `backup`）は各ターゲットや CLI フラグで上書きできる既定値として機能します。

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

書き込み前に全ターゲットを検証・解析し、ターゲット・テンプレート・バックアップ・設定ファイル間のパス衝突をすべて拒否します。

## Git フック・CI 連携（`check`）

`envalign-cli check` は同期済みなら `0`、必須キーやターゲットファイルの不足（`--strict` 時の extra キー、`--disallow-empty` 時の空値を含む）があれば `1`、引数・設定・構文・I/O エラー時は `2` で終了します。`lefthook`、`husky`、CI にそのまま組み込めます。

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign-cli check --disallow-empty
```

## ローカル検証

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[ドキュメント一覧](../README.md) | [リリース管理（韓国語）](../release-management.md) | [作業ガイド（韓国語）](../../AGENTS.md) | [ライセンス](../../LICENSE)
