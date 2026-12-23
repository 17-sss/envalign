# Envalign

[English](../../README.md) | [한국어](./README.ko.md) | [日本語](./README.ja.md) | [简体中文](./README.zh-CN.md) | **Español**

Envalign es una CLI escrita en Go que sincroniza y verifica archivos `.env` locales ignorados por Git (como `.env` o `.env.local`) a partir de una plantilla actualizada (como `.env.example`, `.env.sample` o `.env.template`) sin perder valores existentes, comillas, valores multilínea ni comentarios.

- **Seguro por defecto**: Conserva los valores locales existentes (incluido `KEY=` vacío a propósito), así como los permisos del archivo, la propiedad UID/GID en Unix y las ACL de acceso POSIX en Linux. Las claves eliminadas de la plantilla, junto con comentarios locales y entradas comentadas, se conservan al final en la sección `# --- Extra / Deprecated (not in template) ---`, salvo que se indique `--prune`. Los destinos que sean enlaces simbólicos o archivos especiales, sintaxis no reconocida o claves activas duplicadas en la plantilla, colisiones de rutas/copias de seguridad y los cambios concurrentes detectados antes del renombrado atómico final se detienen de forma segura en lugar de sobrescribirse (sin un bloqueo externo de archivos, no se puede eliminar la ventana residual de carrera justo en el renombrado final del sistema de archivos).
- **Análisis sin pérdida**: Mantiene signos `=` dentro de los valores, cadenas multilínea con comillas dobles/simples/invertidas (como claves PEM), comentarios en línea, valores activos en el lugar de claves opcionales comentadas (`# REDIS_URL=...`) y los marcadores CRLF/BOM.
- **Sin exposición de secretos**: La salida de resumen, `--dry-run`, `--diff` y `check` nunca muestra valores locales existentes ni comentarios locales; el diff enmascarado sustituye los valores locales por `<preserved>` o `<redacted>` y oculta comentarios ajenos a la plantilla.
- **Listo para monorepos**: Declara múltiples pares plantilla/destino en `.envalign.json` y sincroniza o comprueba todos con un solo comando.

## Instalación

Elige el método adecuado para tu entorno:

- **npm / npx** (Node.js 18+; descarga el binario precompilado para macOS/Linux/Windows `amd64`/`arm64` desde GitHub Releases y verifica `SHA256SUMS`; la instalación global registra tanto `envalign-cli` como el alias corto `envalign`):

  ```sh
  npx envalign-cli --dry-run --diff
  npm install -g envalign-cli
  ```

- **Go** (Go 1.25+; instala el binario `envalign`):

  ```sh
  go install github.com/17-sss/envalign/cmd/envalign@latest
  ```

- **Desde el código fuente** (funciona directamente en una copia local del repositorio):

  ```sh
  go build -o ./bin/envalign ./cmd/envalign
  ```

## Ejecuta tu primera sincronización

Ejecuta un ejemplo desechable con `envalign-cli` (o antepón `npx ` sin instalar globalmente; si instalaste con Go o compilaste desde el código fuente, sustituye por `envalign` o `./bin/envalign`):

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

`--dry-run --diff` no modifica archivos y muestra un diff unificado enmascarado (`PORT=<preserved> # local dev port`, `+NEW_FLAG=false`, `OLD_SECRET=<preserved>`) sin revelar secretos locales. Al ejecutar con `--backup`, guarda el archivo original en `$tmp/.env.bak` y actualiza `$tmp/.env` de forma atómica:

- `PORT` conserva `8080` y hereda el comentario en línea de la plantilla (`# local dev port`).
- `NEW_FLAG=false` se inserta en su posición dentro de la plantilla.
- `# REDIS_URL=...` se reemplaza en su lugar por el valor activo `REDIS_URL=redis://127.0.0.1:6379`.
- `OLD_SECRET=keep-me` se conserva en la sección extra al final.

Elimina el directorio temporal al terminar (`rm -rf "$tmp"`).

## Detección automática y opciones principales

Si omites las rutas de plantilla y destino, Envalign busca primero `.envalign.json` en `--dir` (por defecto `.`). Si no existe archivo de configuración, busca en `--dir`:

- **Plantillas**: `.env.example`, `.env.sample`, `.env.template`, `.env.dist`
- **Destinos**: `.env`, `.env.local` (usa `.env` por defecto si no existe ninguno)

Si coinciden varios candidatos, Envalign devuelve un error en lugar de adivinar. Indica las rutas con argumentos posicionales (`<template> <target>`) o con `-t`/`-o` (las rutas explícitas también omiten `.envalign.json` autodetectado):

```sh
envalign-cli .env.template .env.local
envalign-cli sync --template .env.sample --target .env.local --backup
```

| Opción | Descripción |
| --- | --- |
| `--config <path>` | Ruta de configuración JSON multiarchivo (autodetecta `.envalign.json` en `--dir`) |
| `-t, --template <path>` | Ruta del archivo plantilla |
| `-o, --target <path>` | Ruta del archivo `.env` local de destino |
| `-d, --dir <path>` | Directorio base para resolver rutas y autodetección (por defecto `.`) |
| `-n, --dry-run` | Previsualiza los cambios sin modificar archivos |
| `--diff` | Con `--dry-run` o `check`, muestra un diff unificado enmascarado (`<preserved>`/`<redacted>`) |
| `-c, --check` | Comprueba el estado de sincronización sin modificar archivos (igual que `envalign-cli check`) |
| `--strict` | Con `check`/`--check`, también falla (código `1`) si existen claves extra |
| `--disallow-empty` | Con `check`/`--check`, también falla (código `1`) si una clave de plantilla tiene valor vacío |
| `--prune` | Elimina claves ausentes de la plantilla y comentarios/entradas locales en lugar de conservarlos en la sección extra |
| `-b, --backup` | Crea `<target>.bak` antes de sobrescribir un destino existente (`0600` en Unix; hereda las ACL del directorio padre en Windows) |
| `-i, --interactive` | Solicita por entrada estándar los valores de claves nuevas |
| `-v, --version` | Muestra la versión integrada en `VERSION` (igual que `envalign-cli version`) |
| `-h, --help` | Muestra el uso y el resumen de opciones (igual que `envalign-cli help`) |

## Configuración multiarchivo / monorepo (`.envalign.json`)

Coloca un archivo `.envalign.json` en la raíz del repositorio (o pasa `--config <path>`) para gestionar múltiples pares de archivos `.env` en un solo comando. Las rutas relativas se resuelven respecto al directorio del archivo de configuración, y las opciones superiores (`strict`, `disallowEmpty`, `prune`, `backup`) sirven como valores predeterminados que cada destino o bandera CLI puede sobrescribir:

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

Todos los destinos configurados se validan y analizan antes de escribir cualquier archivo, y se rechazan las colisiones entre destinos, plantillas, copias de seguridad y el archivo de configuración.

## Integración con Git hooks y CI (`check`)

`envalign-cli check` devuelve `0` si está sincronizado, `1` si faltan claves requeridas o el archivo destino (o hay claves extra con `--strict`, o valores vacíos con `--disallow-empty`), y `2` ante errores de uso, configuración, análisis o E/S. Puedes conectarlo directamente a `lefthook`, `husky` o CI:

```yaml
# lefthook.yml
post-merge:
  commands:
    envalign:
      run: envalign-cli check --disallow-empty
```

## Verificación local

```sh
go vet ./...
go test -race ./...
node --test tests/*.test.mjs
node scripts/pack-check.mjs
```

[Documentación](../README.md) | [Gestión de versiones (coreano)](../release-management.md) | [Guía de desarrollo (coreano)](../../AGENTS.md) | [Licencia](../../LICENSE)
