#!/bin/bash
set -eu
umask 077
cd "$(dirname "$0")"
set -a
source .env
set +a
exec .venv/bin/python -u bridge.py "$@"
