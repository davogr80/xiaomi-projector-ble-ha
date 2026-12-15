> ⚠️ **DEPRECADO (15/12/2026).** Este add-on (`hogpd`, Supervisor `a8434a44_hogpd`) fue
> **desinstalado de Home Assistant** y sustituido por la app fusionada en
> **[`davogr80/miprojlas2-ble-control`](https://github.com/davogr80/miprojlas2-ble-control)**
> (add-on `miprojlas2`, slug Supervisor `7f0d3c83_miprojlas2`), que integra este mismo
> daemon HOGP (mando BLE completo, auto_rebond, fallback ADB) **más** el encendido por
> wake BLE vía la ESP32 XIAO-C3 (`POST /power_on`), en una sola app.
>
> El código del daemon (`hogp/`) sigue viviendo en ese repo nuevo, no se ha reescrito desde
> cero. Este repo se conserva solo como archivo histórico de la investigación (ver
> `docs/daemon.md`) — no instalar ni usar en producción. Detalle completo de la fusión y
> del incidente de instalación en paralelo en la nota de Obsidian
> `2026-12-12 MiProjLAS2 - HOGP 0.4.3-0.4.6 cierre.md`.

# Xiaomi MiProjLAS2 como receptor de un segundo mando BLE

Experimento con Raspberry Pi 5, HAOS / BlueZ y Xiaomi MiProjLAS2 (Android 6.0.1). La Pi usa **su propia dirección Bluetooth y el código que muestra el Xiaomi**. El mando físico se conserva. Solo para equipos propios y una ventana de prueba acordada; no ejecutar sobre una pareja que ya funciona.

## Estado a 2026-11-28 (ver `docs/daemon.md` §7 para la cronología y la evidencia completa)

**Resuelto, verificado en vivo:**
- Causa raíz del rechazo de emparejamiento (SMP Pairing Failed en bucle): el daemon cerraba la ventana de alta dando por bueno un bond preexistente sin confirmar que ESE intento concreto completó. Corregido en `f7fe9d3` (rama `fix/commission-asymmetric-bond`).
- Causa raíz del corte `LOCAL_DISCONNECT_COMMAND 0x13` ~3.3 s después de quedar listo para teclas: carrera contra el timeout fijo de 30 s de BlueZ (`src/shared/att.c` `ATT_TIMEOUT_INTERVAL`, no configurable) sobre una indicación `Service Changed` que BlueZ reenvía si existe un vínculo "fantasma" (CCC persistido) de un intento anterior. **Solución probada:** borrar ese vínculo fantasma en la Pi (`bluetoothctl remove <mac_xiaomi>`) y repetir el alta manual una vez. Tras esto el enlace aguantó >2 min estable y entregó una tecla real (`POST /key` con `press_accepted/release_accepted: true`).
- No es un bug del código del daemon en ninguno de los dos casos: confirmado con lectura de código propio + fuente de BlueZ 5.85 + dos revisiones independientes (incluida una de Codex).

**PENDIENTE — bloqueante para el uso real, sin solución todavía:**
- **El vínculo BLE no sobrevive a un reinicio real del proyector.** Verificado en vivo (`docs/daemon.md` §7.9): tras apagar/encender el proyector con los scripts normales de Home Assistant, Android vuelve a `BOND_NONE` y reintenta `createBond` en bucle sin éxito, mientras la Pi sigue creyendo `Bonded: yes`. Es un vínculo asimétrico nuevo, de la misma familia que el ya resuelto, pero disparado por el **reinicio del proyector**, no por el emparejamiento. No se ha intentado ningún fix todavía — haría falta investigar si Android pierde la clave de verdad en cada arranque en frío (comportamiento del propio Android/firmware Xiaomi) o si hay algo recuperable sin repetir el pairing completo.
- Sin esta pieza, el "segundo mando" solo sobrevive mientras el proyector no se apague — **no es apto para uso diario tal cual**.
- No existe integración de Home Assistant: el daemon sigue siendo un binario/proceso transitorio lanzado a mano por SSH (`systemd-run --unit=hogpd-test`), nunca una unidad systemd instalada ni un add-on. Ese es el siguiente paso una vez resuelta la persistencia tras reinicio.
- `go test -race` nunca se ha podido ejecutar en la Pi (requiere runtime Linux arm64 con cgo, no disponible en el Mac de desarrollo); queda pendiente para cuando haya acceso directo a la Pi para desarrollo (no solo SSH temporal de prueba).

**Siguiente sesión, en orden:**
1. Diagnosticar por qué Android pierde el bond en cada reinicio del proyector (con `bluetoothd -d` + logcat de Android durante el ciclo de apagado/encendido, igual que se hizo para los dos problemas anteriores).
2. Si hay fix de código posible, implementarlo con la misma disciplina (verificación offline completa antes de cualquier commit, prueba en vivo de apagar→encender→reconexión automática→tecla).
3. Si no es arreglable (ej. comportamiento irreversible del lado Android), diseñar una recuperación automática aceptable (ventana de re-alta acotada y NO permanente tras detectar bond perdido, sin agente de pairing siempre activo — siguiendo la restricción original del usuario).
4. Convertir el prototipo en integración real de Home Assistant (unidad systemd persistente o add-on), solo después de resolver el punto 1.

**Resultado en el equipo real:** Android recibió `KEY_RIGHT` (pulsación y liberación) por BLE. En otra prueba, sin teclas, el Xiaomi leyó PnP ID, pero Android informó VID/PID a cero. La Pi inició el primer cierre HCI; tras una reconexión breve Android retiró el vínculo, mientras BlueZ lo conservó. El motivo del primer cierre aún no se conoce. Ver [bitácora técnica](docs/field-notes.md) para la cronología, las pruebas fallidas y los límites de la evidencia.

## Compilar

Go 1.26.4, macOS con herramientas Swift y Python 3.9+, Pi ARM64 con BlueZ reciente y adaptador `hci0`. El ensayo requiere acceso SSH administrativo **al host HAOS**, no al complemento SSH, que en el montaje probado permitía D-Bus pero no HCI MGMT. El lanzador no abre SSH, no importa claves, no instala servicios y no abre el menú Android. Configura y retira cualquier acceso temporal por separado. Verifica previamente la identidad SSH del host (`StrictHostKeyChecking=yes`).

```sh
mkdir -p .build
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o .build/hogp-local-pair .
swiftc mac/XiaomiPairPrompt.swift -o .build/XiaomiPairPrompt
# Opcional, solo para el ensayo ATT antiguo (xiaomi_att_host_trial.py):
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o .build/hogp-att-host-trial .
```

Todos los modos (`pair`, `observe`, `arrow`, `pair-power`, `keys`, `pair-keys`, `daemon`, `inspect`) salen del **mismo** `.build/hogp-local-pair`; el modo se elige con `--mode`. Antes de cualquier acceso ADB o SSH, cada lanzador verifica que el artefacto exacto que va a copiar existe en `.build/`, no está vacío y es un ELF Linux real, e imprime su tamaño y `sha256` (`ARTIFACT_OK ...`). Un binario antiguo con otro nombre en la raíz del repo ya no se acepta.

El modo **`daemon`** es un prototipo offline de mando HOGP persistente: reutiliza el vínculo, registra el GATT una vez, anuncia sin caducidad y expone una API loopback con `GET /state`, `POST /key` (sin Power) y `POST /quiet` (silencio temporal del anuncio). Si no hay vínculo, falla en cerrado y no empareja ni borra nada. `--mode inspect` es solo lectura. Diseño, límites, claims verificados y plan de despliegue reversible en [docs/daemon.md](docs/daemon.md). **Sí se ha probado contra el proyector** (§7 de `docs/daemon.md`: alta con PIN, teclas, reinicio real); el límite conocido es que el vínculo no sobrevive a un reinicio real porque Android lo pierde. La observabilidad SMP, el backoff de anuncio y `POST /quiet` son una **versión provisional (0.2.0) aún sin validar en campo**. Esqueleto del add-on de HA (Camino A, **sin construir ni probar**): [addon-hogpd/](addon-hogpd/) — ver §7.11.

| Variable | Uso |
|---|---|
| `XIAOMI_BLE_PEER` | Dirección Bluetooth del **proyector**, confirmada localmente; no confundir con su IP ni con la MAC de la Pi o del mando original. |
| `PI_SSH_TARGET` | Alias SSH del host ya configurado por el operador con su identidad autorizada. |

Copia `.env.example` a `.env`, sustituye ambos valores y conserva ese fichero solo en local, con permisos `0600`. No pongas allí el código de emparejamiento.

```sh
set -a; . ./.env; set +a
python3 mac/pair.py --check-config
```

`--check-config` no conecta a la Pi. Desde el host, el binario con `--check-host` sondea el socket de gestión sin cambiar el adaptador; `--check-bluez` consulta las propiedades del peer y no anuncia ni intenta enlazar. Ambos leen `XIAOMI_BLE_PEER`.

## Ejecutar una sola prueba

| Comando en el Mac | Qué hace |
|---|---|
| `python3 mac/pair.py` | Alta sola. Si la Pi ya encuentra al Xiaomi vinculado, imprime `ALREADY_PAIRED` y no intenta otra alta. |
| `python3 mac/pair.py --mode observe` | Mantiene GATT unos 110 s y registra lecturas PnP y metadatos HCI del Xiaomi. No emite teclas. |
| `python3 mac/pair.py --mode arrow` | Intenta emitir una única flecha derecha y su liberación, solo con suscripción activa, vínculo y el Xiaomi como único dispositivo conectado. No envía Power. |

1. Comprueba que el mando original funciona, que no hay otros clientes usando el adaptador de la Pi y que puedes ver la proyección. En Android deja preparado **Añadir mando**; para una flecha elige un menú donde una pulsación a la derecha sea inocua.
2. Arranca el modo elegido y pulsa **Empezar** en la ventana del Mac. Si el Xiaomi muestra un código para el intento activo, introdúcelo **solo** en el diálogo enmascarado del Mac. Si no aparece, no adivines ni reutilices uno anterior. Se pasa por la entrada estándar de SSH, nunca en argumentos ni configuración. Los modos experimentales no ordenan borrar vínculos ni desconectar, pero habilitan temporalmente el alta y pueden recibir una solicitud nueva incluso si BlueZ conserva un vínculo obsoleto. Android puede volver a olvidar el vínculo de la Pi.
3. `HOGP_SUBSCRIBED` significa suscripción; `ARROW_SIGNAL_EMITTED` significa emisión local. Solo `getevent -lt` en Android mostrando `KEY_RIGHT DOWN`/`UP` o una reacción visible inequívoca verifica recepción. ADB no debe inyectar ninguna tecla. Lee ambos extremos para verificar persistencia; `PI_PAIRED_PEER` solo comprueba el lado BlueZ.
4. Antes y después comprueba `Powered: yes`, `Pairable: no` y cero anuncios de prueba. El lanzador restablece `Pairable` y borra el binario temporal; el anuncio tiene duración acotada incluso si falla la limpieza. Tras una interrupción, comprueba el adaptador por separado. Si abriste SSH temporalmente, retira la autorización usada y verifica que el puerto queda cerrado.

## Ensayo de Power por BLE (experimental, no desplegado)

No uses el interruptor ni un comando ADB como sustituto de esta prueba. Verifica primero que el proyector está despierto (`dumpsys power`: `Awake` y pantalla `ON`), que ambos lados conservan el vínculo y que tienes disponible un método de encendido BLE ya verificado. `mac/pair.py` no ejecuta el ciclo ni expone este camino.

No existe `--mode power-trial`. El modo del binario es `--mode pair-power`, y el lanzador soportado es `xiaomi_pair_power.py`, que añade preflight (incluida la verificación del artefacto), control positivo de ADB, clasificación del resultado y confirmación del apagado. En el host HAOS, con `.build/hogp-local-pair` compilado, `XIAOMI_BLE_PEER` configurado y acceso administrativo temporal ya autorizado:

```sh
.build/hogp-local-pair --check-host
.build/hogp-local-pair --mode pair-power
```

`pair-power` reutiliza el alta: habilita `Pairable` durante una ventana acotada, registra el mismo agente `KeyboardOnly` que la ventana `--commission` del daemon (pide el código que muestra el Xiaomi, que se pasa por la entrada estándar) y exige suscripción HOGP activa y que el proyector vinculado sea el único dispositivo conectado al adaptador. No desconecta para provocar la suscripción. Tras la suscripción hace **una sola** pulsación y liberación de Power, sin retransmitir, e informa de `POWER_PRESS_ACCEPTED` solo si la emisión de la pulsación fue aceptada. `POWER_SIGNAL_EMITTED` no garantiza recepción ni reposo.

Para verificar el ciclo, observa `KEY_POWER` en Android sin inyectarlo, confirma reposo con pantalla apagada y estado `Asleep` o, si se apaga la red, con pérdida de TCP/ICMP desde un estado inicial despierto. Solo tras verificar reposo cuenta **120 segundos**; si sigue dormido, invoca el script BLE de despertar previamente verificado y espera `Awake` y `ON`. Tras el arranque vuelve a comprobar ambos vínculos, si aparece de nuevo la Pi como cliente HID y si se pidió un PIN. El método de wake probado restaura el adaptador, pero lo reinicializa temporalmente: anótalo al interpretar una posible pérdida de enlace. Si no hubo envío o no se verificó reposo, no se dispara wake. Nunca cortar la alimentación.

Para ejecutar las pruebas puras en macOS: `go test -v arrow_gate.go arrow_gate_test.go link_metadata.go link_metadata_test.go`. En Linux, `go test -v ./...` incluye asimismo las de validación de configuración y emparejamiento. Las pruebas unitarias no cambian Bluetooth. Para separar explícitamente la verificación offline de cualquier pairing físico y sus prerrequisitos/limitaciones, consulta [docs/pairing-recovery.md](docs/pairing-recovery.md).

Los modos de pairing y control del repositorio siguen siendo experimentales; el apagado HOGP no se considera resuelto para uso diario. El encendido BLE desde HA sí quedó probado en un add-on independiente: [addon-xiaomi-ble-wake](addon-xiaomi-ble-wake/). Mantén el encendido BLE y el apagado por ADB como rutas separadas.

## Ciclo completo verificado: alta, suscripción, apagado real y persistencia

Ensayo físico que completó por primera vez todo el ciclo sin desconectar deliberadamente ni perder el vínculo: alta de la Pi como segundo mando → Android se suscribe al informe HID → la Pi envía Power → el proyector se apaga de verdad → se enciende por el script BLE ya existente → **el vínculo Pi–Xiaomi sigue intacto en ambos lados** tras todo eso.

Script de referencia (no publicado con direcciones reales): `xiaomi_pair_power.py` + `xiaomi_att_host_trial.py`, ejecutados desde el Mac contra el host HAOS con las variables `PI_LAN_HOST`, `PI_BLE_ADDR`, `PI_SSH_KEY`, `ANDROID_ADB_TARGET` del `.env.example`. Hallazgos clave:

- **El servicio HID+DIS debe estar registrado en BlueZ *antes* de que Android abra la conexión**, en el mismo proceso que hace el alta. Separar alta y suscripción en dos fases con una desconexión entre medias es lo que producía la pérdida de vínculo observada en los ensayos anteriores.
- **El PIN se lee de la pantalla del proyector por ADB** (`uiautomator dump`, filtrando el texto de 6 dígitos), no de un diálogo del Mac: el valor vive solo en memoria de Python, nunca se imprime ni se guarda, y no depende de que alguien vea y pulse una ventana del Mac a tiempo.
- Tras `HOGP_SUBSCRIBED`, conviene esperar unos segundos antes de emitir Power, para dar tiempo a que Android acabe de leer PnP ID y estabilice el canal.
- La desconexión BLE con `reason=0x08` (supervision timeout) tras emitir Power coincide con el apagado real; verificar siempre con una señal independiente (p. ej. pérdida de ADB/TCP al proyector), nunca solo con `POWER_SIGNAL_EMITTED`.

Detalle completo, con cronología y los ensayos fallidos previos, en la nota de Obsidian del proyecto (fuera de este repo) y en [docs/field-notes.md](docs/field-notes.md).

## Botones verificados: flechas y Aceptar recibidos por Android

Repitiendo el mismo patrón de alta (`xiaomi_pair_keys.py`, modo `pair-keys`) y enviando, tras `HOGP_SUBSCRIBED`, derecha/izquierda/abajo/arriba/aceptar en vez de Power, `getevent -lt` en Android capturó las diez transiciones exactas (`KEY_RIGHT`, `KEY_LEFT`, `KEY_DOWN`, `KEY_UP`, `KEY_ENTER`, cada una `DOWN`/`UP`) en el orden enviado. ADB solo observó. **Sin repetir el alta completa (sin pedir PIN de nuevo), Android no llega a suscribirse** al reconectar solo; forzar «Añadir mando» sobre un vínculo ya existente provoca un bucle de conectar/desconectar en vez de ayudar. Detalle en [docs/field-notes.md](docs/field-notes.md).

**Volumen** también verificado (`0x80`/`0x81`, mismo canal). **Home/Menú** se intentaron con un segundo canal GATT (página Consumer); provocó un bucle de conectar/desconectar durante el emparejamiento y se revirtió — no publicado en este repo. Detalle en [docs/field-notes.md](docs/field-notes.md).

**Pulsación larga (Menú):** probado `0x76` con ~1,5 s de sujeción por el mismo canal verificado — se entregó correctamente (`KEY_PROPS DOWN`/`UP` con esa duración exacta), pero Android traduce `0x76` a `KEY_PROPS`, no `KEY_MENU`; falta encontrar el código real que usa el mando original. Detalle en [docs/field-notes.md](docs/field-notes.md).

**Menú confirmado:** capturando el mando original con `getevent` se vio que envía `KEY_COMPOSE`, que corresponde a HID `0x65` ("Keyboard Application"), no `0x76`. Con ese código, el menú se abrió en el proyector real. Flechas, Aceptar, Volumen +/−, Power y Menú verificados con el mismo canal único.

**Reconexión sin PIN:** cerrada sin éxito tras extender la espera a 160 s; el resultado fue peor que antes (Android ni completa el descubrimiento de servicios). Recomendación: repetir el ciclo completo de alta cada vez (automático, ~15-25 s, sin intervención humana) para una futura acción de HA. Detalle en [docs/field-notes.md](docs/field-notes.md).

**Hipótesis de la caché descartada:** repitiendo la prueba con un vínculo recién creado en ambos lados (sin residuo posible de los experimentos de Home), el resultado fue idéntico. El problema es estructural, no un residuo: Android solo acepta la conexión HID de este periférico cuando «Añadir mando» está abierto dirigiendo el proceso. Detalle en [docs/field-notes.md](docs/field-notes.md).

## Encendido BLE desde HA — integración persistente y prueba de campo (2026-12-05)

El encendido confirmado no usa el enlace HOGP. `script.proyector_encender_ble` inicia el add-on one-shot `local_xiaomi_ble_wake` v1.0.4; este anuncia por BLE desde el host HAOS, con la identidad/ad payload temporal del mando original. El procedimiento detiene HOGPD y Bluetooth, recupera el canal HCI USER, emite durante 12 s y restaura la MAC original, Bluetooth y HOGPD. Evidencia: `WAKE_EXIT=0`, `HCI_ADDRESS_RESTORED`, `HOGPD_RESTART_HTTP=200`; ADB confirmó `sys.boot_completed=1`, `mWakefulness=Awake` y pantalla `ON` tras ~60 s. La documentación y fuente reproducible están en [`addon-xiaomi-ble-wake/`](addon-xiaomi-ble-wake/); el Dockerfile compila el ejecutable Linux/aarch64 desde `wake.go` y las direcciones específicas no se guardan en Git. La reconstrucción cruzada Linux/aarch64 desde `wake.go` también se verificó con Go 1.26.4.

La clave SSH temporal se retiró, pero el listener `dropbear` en 22222 seguía abierto en la última comprobación: queda como pendiente operativo, no se afirma que el puerto esté cerrado.
