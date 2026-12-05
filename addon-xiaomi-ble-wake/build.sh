#!/bin/sh
set -eu
cd "$(dirname "$0")"
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -buildvcs=false -o wake .
chmod 0755 wake
