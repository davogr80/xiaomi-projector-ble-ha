#!/bin/sh
# Compila el binario Linux/ARM64 con el mismo comando documentado en README.md
# y lo deja dentro de addon-hogpd/ para que el Dockerfile lo copie.
#
# El probador de add-ons de HA usa esta carpeta como contexto de build, así que
# el binario (ignorado por git) debe estar aquí antes de instalar/actualizar.
set -eu

here=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
root=$(dirname "$here")

cd "$root"
mkdir -p .build
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o .build/hogp-local-pair .

cp .build/hogp-local-pair "$here/hogpd-local-pair"
chmod 0755 "$here/hogpd-local-pair"

echo "staged $here/hogpd-local-pair"
if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$here/hogpd-local-pair"
else
    shasum -a 256 "$here/hogpd-local-pair"
fi
