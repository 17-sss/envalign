# Envalign

[English](../../README.md) | [한국어](./README.ko.md) | [日本語](./README.ja.md) | [简体中文](./README.zh-CN.md) | **Español**

Envalign es una CLI escrita en Go que sincroniza y verifica archivos `.env` locales ignorados por Git (como `.env` o `.env.local`) a partir de una plantilla actualizada (como `.env.example`, `.env.sample` o `.env.template`) sin perder valores existentes, comillas, valores multilínea ni comentarios.

- **Seguro por defecto**: Conserva los valores locales existentes (incluido `KEY=` vacío a propósito). Las claves eliminadas de la plantilla se conservan al final en la sección `# --- Extra / Deprecated (not in template) ---`, salvo que se indique `--prune`.
- **Análisis sin pérdida**: Mantiene signos `=` dentro de los valores, cadenas multilínea con comillas dobles/simples/invertidas (como claves PEM), comentarios en línea, valores activos en el lugar de claves opcionales comentadas (`# REDIS_URL=...`) y los marcadores CRLF/BOM.
- **Sin exposición de secretos**: La salida de resumen, `--dry-run` y `check` muestra solo nombres de claves y conteos, nunca valores locales existentes.

## Instalación

Elige el método adecuado para tu entorno (una vez publicado públicamente, npm y `go install` no requieren compilación local):

- **npm / npx** (Node.js 18+; instala el comando `envalign` descargando el binario precompilado para macOS/Linux/Windows `amd64`/`arm64` desde GitHub Releases y verificando `SHA256SUMS`):

  ```sh
  npx envalign-cli --dry-run
  npm install -g envalign-cli
  ```

- **Go** (Go 1.23+):

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **Desde el código fuente** (funciona directamente en una copia local del repositorio):

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## Ejecuta tu primera sincronización

Desde la raíz del repositorio, compila el binario (o sustituye por `envalign` si lo instalaste globalmente) y prueba con un directorio temporal.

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

`--dry-run` no modifica archivos y muestra que se añadiría `NEW_FLAG` y se conservaría `OLD_SECRET` en la sección extra. Al ejecutar con `--backup`, guarda el archivo original en `$tmp/.env.bak` y actualiza `$tmp/.env` de forma atómica:

- `PORT` conserva `8080` y hereda el comentario en línea de la plantilla (`# local dev port`).
- `NEW_FLAG=false` se inserta en su posición dentro de la plantilla.
- `# REDIS_URL=...` se reemplaza en su lugar por el valor activo `REDIS_URL=redis://127.0.0.1:6379`.
- `OLD_SECRET=keep-me` se conserva en la sección extra al final.

Elimina el directorio temporal al terminar (`rm -rf "$tmp"`).

## Detección automática y opciones principales

Si omites las rutas de plantilla y destino, Envalign busca en `--dir` (por defecto `.`):

- **Plantillas**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **Destinos**: `.env`, `.env.local` (usa `.env` por defecto si no existe ninguno)

Si coinciden varios candidatos, Envalign devuelve un error en lugar de adivinar. Indica las rutas con argumentos posicionales (`<template> <target>`) o con `-t`/`-o`:

```sh
./bin/envalign .env.template .env.local
./bin/envalign sync --template .env.sample --target .env.local --backup
```

| Opción | Descripción |
| --- | --- |
| `-t, --template <path>` | Ruta del archivo plantilla |
| `-o, --target <path>` | Ruta del archivo `.env` local de destino |
| `-d, --dir <path>` | Directorio base para resolver rutas y autodetección (por defecto `.`) |
| `-n, --dry-run` | Previsualiza los cambios sin modificar archivos |
| `-c, --check` | Comprueba el estado de sincronización sin modificar archivos (igual que `envalign check`) |
| `--strict` | Con `check`/`--check`, también falla (código `1`) si existen claves extra |
| `--prune` | Elimina claves ausentes de la plantilla en lugar de conservarlas en la sección extra |
| `-b, --backup` | Crea `<target>.bak` antes de sobrescribir un destino existente |
| `-i, --interactive` | Solicita por entrada estándar los valores de claves nuevas |
| `-v, --version` | Muestra la versión integrada en `VERSION` (igual que `envalign version`) |

## Integración con Git hooks y CI (`check`)

`envalign check` devuelve `0` si está sincronizado, `1` si faltan claves requeridas o el archivo destino (o hay claves extra con `--strict`), y `2` ante errores de uso, análisis o E/S. Puedes conectarlo directamente a `lefthook`, `husky` o CI:

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign check
```

## Verificación local

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[Documentación](../README.md) | [Gestión de versiones (coreano)](../release-management.md) | [Guía de desarrollo (coreano)](../../AGENTS.md) | [Licencia](../../LICENSE)
