ARG BUILD_FROM=ghcr.io/home-assistant/aarch64-base:3.20
ARG GO_BUILD_IMAGE=golang:1.26-alpine
# Supervisor usa esta carpeta (addon-hogpd/) como contexto de build, no la raiz
# del repo, asi que el codigo Go no esta disponible por COPY local. Por eso el
# builder clona el propio repo de GitHub en build-time y compila desde ahi.
# Fijar REPO_REF a un tag/commit estable evita que un push posterior a la
# rama cambie en caliente lo que instala un add-on ya en produccion.
ARG REPO_URL=https://github.com/davogr80/xiaomi-projector-ble-ha.git
ARG REPO_REF=main

# --- builder: clona el repo y compila el binario Linux/ARM64 desde el fuente.
FROM ${GO_BUILD_IMAGE} AS builder
ARG REPO_URL
ARG REPO_REF
RUN apk add --no-cache git
WORKDIR /src
RUN git clone --depth 1 --branch "${REPO_REF}" "${REPO_URL}" .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false \
    -o /out/hogpd-local-pair .

# --- imagen final del add-on ---
FROM ${BUILD_FROM}

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

COPY --from=builder /out/hogpd-local-pair /usr/bin/hogpd
COPY run.sh /etc/services.d/hogpd/run
RUN chmod 0755 /usr/bin/hogpd /etc/services.d/hogpd/run

LABEL \
  io.hass.name="HOGP Daemon Xiaomi (provisional)" \
  io.hass.description="PROVISIONAL y sin validar en campo: daemon HOGP con API loopback /state, /key y /quiet" \
  io.hass.arch="aarch64" \
  io.hass.type="addon" \
  io.hass.version="0.2.0"

# Sin CMD/ENTRYPOINT propios: la imagen base de HA ya define
# ENTRYPOINT ["/init"] (s6-overlay). Un CMD ["/init"] aqui duplicaba ese
# ENTRYPOINT y pasaba "/init" como ARGUMENTO al propio /init, lo que hacia que
# s6-overlay-suexec se ejecutara sin ser PID 1 ("can only run as pid 1").
