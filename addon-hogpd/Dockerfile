ARG BUILD_FROM=ghcr.io/home-assistant/aarch64-base:3.20
ARG GO_BUILD_IMAGE=golang:1.26-alpine
ARG BUILD_VERSION=0.4.11
# Supervisor usa esta carpeta (addon-hogpd/) como contexto de build, no la raiz
# del repo, asi que el codigo Go no esta disponible por COPY local. Por eso el
# builder clona el propio repo de GitHub en build-time y compila desde ahi.
# REPO_REF fija un SHA exacto (no una rama) a proposito: "refs/heads/main" es
# el mismo texto en cada build, asi que el cache de Docker reutilizaba el
# clon viejo aunque hubiera commits nuevos en GitHub. Fijar el SHA cambia el
# texto de esta instruccion en cada despliegue real y revienta el cache.
ARG REPO_URL=https://github.com/davogr80/xiaomi-projector-ble-ha.git
ARG REPO_REF=794fe47acd817223c4046d1c16f1ef668211fa24

# --- builder: clona el repo y compila el binario Linux/ARM64 desde el fuente.
FROM ${GO_BUILD_IMAGE} AS builder
ARG REPO_URL
ARG REPO_REF
ARG BUILD_VERSION
RUN apk add --no-cache git
WORKDIR /src
RUN git init -q . \
    && git fetch --depth 1 "${REPO_URL}" "${REPO_REF}" \
    && git checkout --detach FETCH_HEAD \
    && { grep -Fxq "const daemonVersion = \"${BUILD_VERSION}\"" daemon_runtime.go \
         || { echo "El código de ${REPO_REF} no coincide con BUILD_VERSION=${BUILD_VERSION}" >&2; exit 1; }; }
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -mod=readonly -trimpath -buildvcs=false \
    -o /out/hogpd-local-pair .

# --- imagen final del add-on ---
FROM ${BUILD_FROM}
ARG BUILD_VERSION
# android-tools (binario adb de Alpine) retirado: el cliente ADB nativo en Go
# (adb_native.go) reemplaza el binario subprocesado, que resultó poco fiable
# en este contenedor (handshake colgado pese a tener servidor local
# persistente; ver docs/field-notes.md §8, 2026-11-29).

ENV DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/dbus/system_bus_socket

COPY --from=builder /out/hogpd-local-pair /usr/bin/hogpd
COPY run.sh /etc/services.d/hogpd/run
COPY finish.sh /etc/services.d/hogpd/finish
RUN chmod 0755 /usr/bin/hogpd /etc/services.d/hogpd/run /etc/services.d/hogpd/finish

LABEL \
  io.hass.name="HOGP Daemon Xiaomi (provisional)" \
  io.hass.description="PROVISIONAL y sin validar en campo: daemon HOGP con API loopback /state, /key y /quiet" \
  io.hass.arch="aarch64" \
  io.hass.type="addon" \
  io.hass.version="${BUILD_VERSION}"
# La versión 0.2.5 añade pairing autenticado automático por ADB/UIAutomator; sin validación en hardware.

# Sin CMD/ENTRYPOINT propios: la imagen base de HA ya define
# ENTRYPOINT ["/init"] (s6-overlay). Un CMD ["/init"] aqui duplicaba ese
# ENTRYPOINT y pasaba "/init" como ARGUMENTO al propio /init, lo que hacia que
# s6-overlay-suexec se ejecutara sin ser PID 1 ("can only run as pid 1").
