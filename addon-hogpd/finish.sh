#!/bin/sh

# s6 pasa 256 y el número de señal si el proceso murió por señal.
status="$1"
if [ "${status}" -eq 256 ]; then
    status=$((128 + $2))
fi
printf '%s\n' "${status}" > /run/s6-linux-init-container-results/exitcode
exec /run/s6/basedir/bin/halt
