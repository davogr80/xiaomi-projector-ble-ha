# Add-on HOGP Daemon Xiaomi (PROVISIONAL)

**EXPERIMENTAL. Sin probar contra hardware real.** Este esqueleto existe para la
prueba de campo del 2026-11-28. No se ha construido la imagen ni se ha instalado
en HAOS: el Mac donde se preparó no tiene Docker y no se tocó el host.

## Qué es

Un add-on de Home Assistant para HAOS aarch64 que ejecuta el mismo binario del daemon HOGP
del repo (`--mode daemon`) como servicio supervisado por s6. Con
`host_network: true` y `host_dbus: true` comparte la red y el bus D-Bus del host,
de modo que:

- la API loopback queda en `127.0.0.1:8765` **del host** (no en la red del
  contenedor), que es lo que espera un `rest_command` de HA Core;
- el daemon ve `org.bluez` y los sockets HCI del host (los mismos que usaba la
  unidad transitoria `hogpd-test` de §7 del informe).

`full_access: true` es lo que Codex recomendó para el Camino A; implica
privilegios amplios cuando se desactiva el modo de protección.
`NET_ADMIN` y `NET_RAW` se declaran para los sockets HCI del daemon.

## Estado (honesto)

| Elemento | Estado |
|---|---|
| `config.yaml` (YAML válido, versión = `daemonVersion`) | Verificado offline |
| `run.sh` (sintaxis `sh`/`bash`) | Verificado offline (`sh -n`) |
| `Dockerfile` (sintaxis) | **No construido**: no hay Docker en el Mac. Pendiente de build real |
| Imagen/instalación en HAOS | **No probado** |
| `--check-host` dentro del contenedor (Paso 0) | **No probado** — primer paso de mañana |
| Daemon dentro del add-on (bond, anuncio, teclas, `/quiet`) | **No probado** |

## Opciones

| Opción | Tipo | Defecto | Uso |
|---|---|---|---|
| `peer` | str | `""` | MAC del proyector (`XIAOMI_BLE_PEER`). Obligatoria; sin ella el add-on no arranca |
| `api` | str | `127.0.0.1:8765` | Dirección loopback de la API; el daemon rechaza cualquier otra |
| `token` | password | `""` | Si no está vacío, `/key` y `/quiet` exigen `X-Hogpd-Token` |
| `commission` | bool | `false` | Abre ventana de alta explícita. **Nunca** borra vínculos |
| `commission_window` | int(1,60) | `5` | Minutos de la ventana de alta |

`--commission` solo se pasa si `commission` es `true`. El FIFO del PIN es
`/run/hogpd-passkey.fifo` dentro del contenedor; escribir en él desde HAOS queda
pendiente de resolver (no hay shell en el add-on por defecto).

## Construir el binario y la imagen

Desde 2026-11-28 el `Dockerfile` es multi-stage: el stage `builder`
(`golang:1.26-alpine`) descarga `REPO_REF` con `git fetch --depth 1` del
propio repo y compila el binario ahí. Copia solo el binario resultante a la
imagen final de HA. Esto respeta cómo construye Supervisor (el contexto de
build de un add-on es su propia carpeta, `addon-hogpd/`, que no tiene `go.mod`
ni los `*.go`): en vez de depender de un `COPY` desde la raíz del repo, el
builder clona el código por su cuenta en build-time, así el add-on es
instalable directamente desde GitHub sin pasos manuales ni binario
pre-compilado.

Por defecto `REPO_REF` apunta a `refs/heads/main` en GitHub. El builder
comprueba que `daemonVersion` coincida con `BUILD_VERSION`, que Supervisor
toma de `config.yaml` y que también se usa en el label de la imagen. La
versión forma parte de la clave de caché de la descarga. Para un build manual
se puede pasar un ref, tag o SHA concreto con `--build-arg REPO_REF=…`.

```sh
# Build real en HAOS: lo hace Supervisor al instalar el add-on (ver abajo).
# Para probar la compilación del binario localmente sin Docker:
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o /tmp/hogpd .

# Si tienes Docker a mano, construir la imagen completa (contexto = esta carpeta):
docker build -f addon-hogpd/Dockerfile -t local/hogpd-addon addon-hogpd
```

`addon-hogpd/build.sh` y el binario `hogpd-local-pair` que genera quedan solo
como atajo de desarrollo para pruebas manuales fuera de Docker; **ya no son un
requisito** para instalar desde GitHub.

## Instalación desde GitHub en HAOS

1. En Ajustes → Add-ons → Tienda de add-ons → ⋮ → **Repositorios**, añade
   `https://github.com/davogr80/xiaomi-projector-ble-ha`.
2. Instala **HOGP Daemon Xiaomi (provisional)**. Supervisor construye la imagen
   desde `addon-hogpd/` y descarga los fuentes durante el build.
3. Configura `peer` en la UI del add-on y desactiva su modo de protección
   para que Supervisor aplique `full_access`. Para arrancar con
   `commission: false` se requiere un vínculo existente.
4. Arranca el add-on y revisa el log: debe imprimir
   `HOGPD_GATT_REGISTERED`, `HOGPD_API_READY addr=127.0.0.1:8765` y, si el vínculo existe pero el proyector está desconectado, `HOGPD_ADVERTISING_ON`. Si no hay vínculo y `commission` es `false`,
   sale con `HOGPD_BOND_REQUIRED` y **no** anuncia (falla en cerrado).

### Paso 0 obligatorio antes de cualquier otra prueba

El arranque del daemon sondea si puede abrir el socket HCI MGMT. Para
repetir el sondeo en un contenedor en marcha desde el host, sustituye
`<slug>` por el identificador completo del add-on:

```sh
docker exec addon_<slug> /usr/bin/hogpd --mode daemon --ha-addon --check-host
# Debe imprimir: HOST_MGMT_OK
```

Este sondeo abre y cierra el socket sin enviar comandos HCI. El modo
`--ha-addon` permite ejecutarlo con s6 como PID 1. Si falla el arranque, el
log muestra el error de HCI o del daemon y s6 detiene el contenedor.

Después, desde el host:

```sh
curl -s http://127.0.0.1:8765/state
curl -s -X POST http://127.0.0.1:8765/quiet -H 'Content-Type: application/json' -d '{"seconds":90}'
```

## Riesgos y pendientes conocidos

- **Sin probar nada de esto en hardware.** El primer riesgo es que la imagen
  base `ghcr.io/home-assistant/aarch64-base:3.20` no sea la adecuada para la
  versión de HAOS del host; ajústala si el build falla.
- `host_dbus: true` + `full_access: true` dan al add-on acceso amplio al host.
  Aceptable para una prueba controlada, no para producción sin revisar.
- El build necesita red saliente desde el host HAOS durante la instalación (el
  stage `builder` descarga los fuentes de GitHub y las dependencias Go). Sin red, el
  build falla en ese paso, no en un `COPY` de un binario ausente.
- La ventana `--commission` dentro del add-on no tiene un camino cómodo para
  introducir el PIN (FIFO dentro del contenedor). Queda pendiente; por eso el
  add-on no la activa por defecto.
- El add-on no arregla la causa raíz de §7.9 (Android pierde el bond tras un
  reinicio real). Es transporte y empaquetado, no emparejamiento.
