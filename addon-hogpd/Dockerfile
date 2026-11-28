ARG BUILD_FROM=ghcr.io/home-assistant/aarch64-base:3.20
FROM ${BUILD_FROM}

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

# El binario Linux/ARM64 se compila en el Mac con el comando documentado y se
# copia aquí con addon-hogpd/build.sh. No se compila dentro del add-on: la
# imagen base de HA no trae Go y el host de build no debe descargarlo.
COPY hogpd-local-pair /usr/bin/hogpd
COPY run.sh /etc/services.d/hogpd/run
RUN chmod 0755 /usr/bin/hogpd /etc/services.d/hogpd/run

LABEL \
  io.hass.name="HOGP Daemon Xiaomi (provisional)" \
  io.hass.description="PROVISIONAL y sin validar en campo: daemon HOGP con API loopback /state, /key y /quiet" \
  io.hass.arch="aarch64" \
  io.hass.type="addon" \
  io.hass.version="0.2.0"

CMD ["/init"]
