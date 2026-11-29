# Guía técnica histórica del add-on HOGP

> Archivo conservado como referencia de implementación; no es la guía para usuarios. Algunos estados y afirmaciones de esta instantánea quedaron obsoletos. Usa [`../addon-hogpd/README.md`](../addon-hogpd/README.md) para la configuración actual y consulta `docs/field-notes.md` para el estado de pruebas. El add-on sí se construyó y arrancó en HAOS; ADB y Just Works todavía requieren validación de campo.

## Qué es

Un add-on de Home Assistant para HAOS aarch64 que ejecuta el mismo binario del daemon HOGP
del repo (`--mode daemon`) como servicio supervisado por s6. Con
`host_network: true` y `host_dbus: true` comparte la red y el bus D-Bus del host,
de modo que:

- la API loopback queda en `127.0.0.1:8765` **del host** (no en la red del
  contenedor), que puede usar un `rest_command` si HA Core comparte esa red (pendiente de E7);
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
| `token` | password | `""` | Si no está vacío, `/key`, `/quiet`, `/commission/pin` y `/commission/start` exigen `X-Hogpd-Token` |
| `commission` | bool | `false` | Abre ventana de alta explícita. **Nunca** borra vínculos |
| `commission_window` | int(1,60) | `5` | Minutos de la ventana de arranque; `/commission/start` usa `window_seconds` (1..3600) |
| `pairing_method` | `passkey`, `justworks` o `adb` | `passkey` | Método inicial; `/commission/start` puede elegirlo por petición |
| `adb_target` | str | `""` | IPv4 privada y puerto ADB, obligatorios con `pairing_method: adb`; el endpoint no lo cambia |

En las opciones del add-on, activa `commission: true` y elige
`pairing_method`. Con `commission: false` se ignora el método.

### Validar y guardar desde la API del Supervisor

Si `POST /addons/a8434a44_hogpd/options/validate` devuelve
`Missing option 'peer' in root`, comprueba la estructura del JSON.
Para validar, envía las opciones directamente en la raíz del cuerpo.
Para guardar mediante `POST /addons/a8434a44_hogpd/options`, envuelve
ese mismo objeto en `{"options": {...}}`.

Ejemplo de validación desde una sesión con `SUPERVISOR_TOKEN` disponible:

```sh
curl -sS http://supervisor/addons/a8434a44_hogpd/options/validate \
  -H "Authorization: Bearer ${SUPERVISOR_TOKEN}" \
  --json '{"peer":"AA:BB:CC:DD:EE:01","api":"127.0.0.1:8765","token":"","commission":true,"commission_window":5,"pairing_method":"adb","adb_target":"192.0.2.99:5555"}'
```

Consulta el [contrato de la API del Supervisor](https://contributors.home-assistant.io/apps/supervisor-api/apps/).

### Métodos de emparejamiento

- **`passkey` (predeterminado).** Es la opción más segura porque el código
  que muestra el proyector autentica el emparejamiento. El agente BlueZ se
  registra como `KeyboardOnly`. Envía los seis dígitos a
  `POST /commission/pin` cuando el daemon los solicite. La API loopback
  entrega el PIN al FIFO `/run/hogpd-passkey.fifo`. Revisado por código, pero
  **requiere un operador presente en cada reconexión** para leer la pantalla y
  entregar el código; no es un alta desatendida.
- **`justworks` (opcional).** El agente se registra como `NoInputNoOutput`
  y acepta automáticamente `RequestAuthorization` o `RequestConfirmation` de
  BlueZ, solo para el peer configurado mientras la ventana esté abierta.
  El vínculo queda **sin autenticar**.
  Los límites de la aceptación son la MAC configurada y el tiempo de la
  ventana. Un dispositivo que suplante esa MAC puede pasar el filtro.
  La aceptación automática por autorización/confirmación **nunca se ha probado
  contra hardware real**: el método está implementado y cubierto por código,
  pero no hay evidencia de campo. Además, la selección efectiva del método SMP
  (JustWorks frente a Passkey) la deciden BlueZ y Android según sus IO
  capabilities; registrar `NoInputNoOutput` no fuerza por sí solo JustWorks.
- **`adb` (passkey autenticado y automático).** Conserva `KeyboardOnly` y el
  emparejamiento autenticado: durante `RequestPasskey`, el daemon conecta al
  `adb_target` configurado y, en cada intento, ejecuta en el proyector
  `uiautomator dump <fichero temporal> ; cat <fichero> ; rm -f <fichero>` hasta
  leer un código de seis dígitos inequívoco o vencer el límite (máximo 60 s).
  El volcado a fichero es obligatorio en el MiProjLAS2 (Android 6.0.1):
  `uiautomator dump /dev/stdout` no escribe nada útil allí y el proceso muere
  después de volcar, así que un estado de salida distinto de cero **no** se
  interpreta como fallo si el XML llegó. El XML se analiza en memoria y su
  búfer se borra; el fichero remoto se crea con `mktemp` bajo `umask 077`
  (0600), se vacía antes del volcado y se elimina al salir y ante
  `HUP`/`INT`/`TERM`, de modo que un `adb` que agota su tiempo no deja el XML
  en el proyector. Su contenido nunca se registra ni se envía por
  argv/FIFO/API.
  En este modo el FIFO 0600 sigue abierto en paralelo: si ADB no está
  disponible (es lo observado en campo: `adb connect` del add-on offline) el
  PIN que muestra la pantalla se puede entregar con `POST /commission/pin`, y
  el log indica la vía con `HOGPD_PASSKEY_SOURCE source=adb|fifo`. El stdin no
  forma parte del modo `adb`: es la vía del modo `passkey` y depende de que el
  servicio herede el pipe del contenedor, algo que no está verificado dentro
  de HAOS.
  El método sigue restringido al peer Bluetooth configurado y a la ventana de
  alta. Requiere depuración ADB por red activada, destino IPv4 privado `host:puerto`
  y que el proyector ya confíe en la clave ADB del add-on. La clave se guarda
  bajo `/data/.android` (el cliente ADB usa `$HOME/.android/adbkey`; el add-on
  fija `HOME=/data`) con permisos restringidos y persiste entre reinicios.
  Si aún no confía en esa clave, Android puede exigir una autorización única
  en pantalla antes del alta; por tanto, no se puede prometer cero intervención
  inicial. La ruta ADB **sí quedó validada en producción el 28-11**: el daemon
  leyó el PIN de la pantalla del proyector y completó el alta automática.
  Si la sesión ADB queda en `device offline` o sin transporte (`device not found`),
  ejecuta `adb disconnect` y `adb connect` sobre el mismo destino antes de reintentar;
  y mientras anuncia sin enlace **durante una ventana de alta activa (`commissioning`)**,
  abre «Añadir mando» para que Android arranque su escaneo activo (fuera de la ventana
  de alta no toca la pantalla del proyector).

### Abrir una ventana en caliente

`POST /commission/start` abre una ventana nueva **en el proceso ya arrancado**,
sin cambiar opciones en Supervisor ni reiniciar el contenedor. Reutiliza el
mismo `startCommission` que las opciones de arranque: registra el agente
seleccionado, hace `Pairable` solo durante la ventana y nunca toca el vínculo
existente. Si ya hay una ventana activa responde `409` y no la pisa; lo mismo
ocurre si otra petición está abriendo la ventana o si la anterior expiró pero
el supervisor aún no la limpió (en ese caso no se toca el agente ni el vínculo).

```sh
curl -s -X POST http://127.0.0.1:8765/commission/start \
  -H 'Content-Type: application/json' \
  -d '{"pairing_method":"adb","window_seconds":300}'
```

`pairing_method` es obligatorio y solo admite `passkey`, `justworks` o `adb`.
`window_seconds` es opcional: por defecto 300 s (los 5 min de
`commission_window`) y como máximo 3600 s (el límite `int(1,60)` minutos del
schema). El campo `commission_window` sigue en **minutos** y solo fija la
ventana de arranque: esta petición no modifica las opciones de Supervisor.
Tampoco cambia `adb_target`: el modo `adb` usa el destino configurado al
arrancar. Devuelve `{"ok":true}`; el propio `HOGPD_COMMISSIONING_WINDOW` del
daemon confirma la ventana abierta. Como `/key`, `/quiet` y `/commission/pin`,
exige `X-Hogpd-Token` cuando `token` está configurado.

Para enviar el PIN en modo `passkey`:

```sh
# Cuando aparezca HOGPD_PASSKEY_REQUIRED, hay hasta 60 s para enviar el PIN,
# dentro de la ventana de alta. Ejecuta la petición desde la red del host
# (p. ej. desde Node-RED con host_network: true).
curl -s -X POST http://127.0.0.1:8765/commission/pin \
  -H 'Content-Type: application/json' \
  -d '{"pin":"123456"}'
```

Devuelve `{"ok":true}` si lo entregó a tiempo, o un error (`no_passkey_pending`
si ya no hay ventana abierta, `invalid_passkey` si no son seis dígitos) en caso
contrario. El mismo filtro de `token` que `/key` y `/quiet` aplica aquí si está
configurado.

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

Para introducir el PIN durante una ventana de alta, ver `POST /commission/pin`
más arriba.

## Configuración de HA Core para /quiet

[El ejemplo YAML](ha-quiet.example.yaml) está pensado para el bind
predeterminado `127.0.0.1:8765`. Si cambias el puerto loopback en `api`,
actualiza ambas URL. Pon en `secrets.yaml` una entrada `hogpd_token` con
el mismo valor que la opción `token` del add-on. Si elegiste dejar vacío el
token, elimina el bloque `headers` del comando `hogpd_quiet`. Fusiona las
entradas del ejemplo con las secciones `rest_command` y `script` de
`configuration.yaml` o de los archivos que ya incluyas para esas secciones,
sin duplicar las claves de primer nivel.

En E7, ejecuta `rest_command.hogpd_state` desde las herramientas de
desarrollador de **HA Core** y comprueba que devuelve HTTP 200 con el estado
del daemon. Si la API no es accesible desde Core, detén la integración hasta
resolver el transporte.

Una vez verificado E7, el paso que se inserta inmediatamente antes de la
acción de encendido existente es:

```yaml
- action: script.hogpd_prepare_start
```

La llamada directa espera a que termine el script. Conserva el tratamiento
de errores predeterminado de HA para que un fallo detenga la secuencia.
El script solicita 90 s, espera dos segundos y exige una ventana activa,
`advertising: false` y `quiet_mgmt_withdrawal: confirmed`. El daemon publica
`confirmed` cuando MGMT confirma la retirada de la instancia del daemon
durante esa ventana. El script detiene el encendido si la retirada falla
(`failed`), sigue sin confirmarse (`pending`), la ventana termina
(`inactive`) o el daemon omite el campo. Si el anuncio ya figuraba apagado
al abrir la ventana, ese estado local por sí solo deja la retirada pendiente.
Una extensión conserva el resultado de la ventana activa.

El campo confirma una operación del plano de control MGMT. E4 sigue siendo
necesaria para observar el anuncio real y verificar que 90 s bastan para
el arranque. El script también se detiene con el daemon 0.2.3 anterior a este cambio,
que carece del campo.

El formato de las acciones y sus respuestas está documentado en
[RESTful Command](https://www.home-assistant.io/integrations/rest_command/)
y [Scripts](https://www.home-assistant.io/integrations/script/).
El ejemplo se prueba offline con
`python3 -m unittest -v test_ha_quiet_example` (PyYAML y Jinja2).

## Riesgos y pendientes conocidos

- **Sin probar nada de esto en hardware.** El primer riesgo es que la imagen
  base `ghcr.io/home-assistant/aarch64-base:3.20` no sea la adecuada para la
  versión de HAOS del host; ajústala si el build falla.
- `host_dbus: true` + `full_access: true` dan al add-on acceso amplio al host.
  Aceptable para una prueba controlada, no para producción sin revisar.
- El build necesita red saliente desde el host HAOS durante la instalación (el
  stage `builder` descarga los fuentes de GitHub y las dependencias Go). Sin red, el
  build falla en ese paso, no en un `COPY` de un binario ausente.
- `POST /commission/pin` escribe en el FIFO solo si `RequestPasskey` ya lo
  tiene abierto para lectura (es decir, solo mientras hay de verdad una
  ventana de 60s esperando el PIN); fuera de eso falla con
  `no_passkey_pending` en vez de dejar un PIN sin consumir para un intento
  futuro.
- El add-on no arregla la causa raíz de §7.9 (Android pierde el bond tras un
  reinicio real). Es transporte y empaquetado, no emparejamiento.
- JustWorks sigue sin validación en hardware. El log de campo previo termina
  tras `PAIRING_REQUEST` con desconexión remota `reason=0x13`, sin
  `HOGPD_JUSTWORKS_*` ni `HOGPD_AGENT_REJECTED`. Se corrigió y se cubrió en
  tests un rechazo real de `RequestAuthorization` en modo JustWorks, pero el
  log no demuestra que BlueZ llegara al agente ni que ese fallo explique el
  corte observado. No considerar el pairing resuelto hasta comprobar el bond
  de extremo a extremo.
