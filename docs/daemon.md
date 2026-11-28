# Daemon HOGP persistente (prototipo offline)

Rama `feat/hogpd-persistente`, sobre `fix/p0-robustez` (`d56b6fd`) y el rollback
`pre-fix-20261127-f5f571f`. Este documento describe el primer entregable:
un único proceso de larga vida que **reutiliza el vínculo existente**, registra
el GATT una vez, anuncia sin caducidad y expone una API local mínima con una
sola flecha. No se ha ejecutado contra hardware.

## 1. Alcance y límites

Incluido:

- Modo `--mode daemon`: comprueba el vínculo, registra el servicio HID+PNP una
  vez, anuncia de forma permanente y sirve `GET /state` y `POST /key`.
- Fail closed: sin vínculo no anuncia y sale con código 3; si el vínculo
  desaparece en caliente, deja de anunciar, marca `bond_missing` y **no**
  empareja ni borra nada.
- Teclas verificadas: flechas, Aceptar, Volumen +/− y Menú (pulsación larga
  1,5 s). **Power no existe en la API** (`403 power_disabled`).
- Modo `--mode inspect`: solo lectura de BlueZ (Appearance, Class, UUIDs,
  Modalias, estado del vínculo). Sin radio, sin GATT, sin anuncio.
- Pruebas offline, build Linux/ARM64 y utilidad de huella de handles.

Excluido deliberadamente:

- Emparejar, habilitar `Pairable`, registrar agente, borrar vínculos o
  desconectar. No hay ninguna ruta de código que llame a `remove`/`RemoveDevice`.
- Power, apagado, despertar, ADB, SSH, instalación, systemd y HA.
- Cambiar la identidad Bluetooth, la MAC, las claves o el mando original.

## 2. Qué está probado y qué no (claims del informe)

| Afirmación del informe | Estado tras contrastar fuente/código | Consecuencia en el prototipo |
|---|---|---|
| «El cierre a ~30 s es un temporizador ATT de BlueZ» | El temporizador existe: `src/shared/att.c` `timeout_cb` cierra con `io_shutdown` cuando una petición/indicación sigue pendiente. Las corridas 13:47, 13:57, 14:54 y 18:35 muestran 28–33 s. **La causalidad no está probada**: también hay supervisión del kernel, `reason=0x08` en el apagado y cierres locales `0x13`. El propio informe lo llama hipótesis. | No se combate el temporizador; el daemon simplemente no desregistra ni mata el ATT mientras vive. Se registra `attr=` de indicaciones TX para poder correlacionarlo en la prueba física. |
| «Faltan 2A4C y 2A4E, características obligatorias, y por eso falla» | HOGP 1.0 §3.3.2 (requisitos del *Report Host*): HID Information M, Report Map M, Report M, PnP M; **HID Control Point C.1** (solo si el host soporta suspend) y **Protocol Mode O**. La tabla del HID Service sí marca Control Point M y Protocol Mode C.4 (obligatoria solo con boot protocol). Es una desviación de conformidad, **no una causa demostrada** de la falta de icono ni del fallo de suscripción. | El perfil por defecto reproduce el árbol verificado (sin 2A4C/2A4E). `--hogp-extra` las añade para un ensayo separado; sus flags son `write-without-response` y `read`+`write-without-response`. |
| «Los handles cambian porque se sirven desde un `map`» | Verificado en código: godbus v5.2.0 `encoder.go` codifica mapas con `v.MapKeys()` (orden no especificado); BlueZ `gdbus/client.c` `parse_managed_objects` recorre la respuesta en orden y `gatt-database.c` `proxy_added_cb` encola en ese orden. Que ese orden determine los handles es inferencia fuerte del código; que un cambio de handles rompa la caché de Android es **hipótesis**. | No se afirma estabilidad entre reinicios. El proceso registra una sola vez (estable mientras vive) e imprime `HOGPD_LAYOUT fingerprint=…`; `--layout-file` compara arranques y avisa `HOGPD_LAYOUT_CHANGED`. |
| «El CCC no persiste; cada reconexión exige reescribirlo» | BlueZ persiste solo el CCC de *Service Changed* (`gatt-database.c`, `device_store_svc_chng_ccc`). El CCC de las demás características vive en el estado ATT de la conexión (`gatt_ccc_read_cb`). Que Android reescriba el CCC en una reconexión HID es lo que hay que medir; no está probado. | El daemon exige `StartNotify` nuevo tras cada cambio de generación (`advanceCapture`). Si Android no vuelve a suscribir, la API responde `409 not_subscribed`; no se fuerza nada. |
| «El anuncio caduca solo a `duration+3`» | **Corregido**: el código anterior rellenaba el campo Timeout pero los flags eran `1|1<<14`; el bit 13 («usar Timeout») no estaba puesto, y `mgmt-protocol.rst` dice que los campos no marcados reciben valores por defecto. El valor por defecto es sin caducidad. No hay evidencia de autodestrucción; sí la hay de retirada explícita (`0x003f`) y de invalidación al apagar el controlador. | El daemon usa flags `1|1<<13|1<<14` y `Timeout=0` explícito, y reanuda el anuncio tras desconexión o reinicio del controlador. |
| «La publicidad no tiene Appearance» | Cierto: el AD verificado no incluye el tipo 0x19 y el flag bit 5 no está puesto. BlueZ sí expone un servicio GAP `0x1800` con `0x2A01`, pero su valor sale de `btd_adapter_get_class` (`gap_appearance_read_cb`), no de nuestro árbol. | No se cambia la apariencia. Se documenta como diagnóstico separado (§6). |

## 3. Arquitectura del modo daemon

```
arranque
  └─ leer BlueZ (Device1) ── sin Bonded ──> HOGPD_BOND_REQUIRED, exit 3 (no anuncia)
  └─ observar HCI (monitor, solo metadatos)
  └─ registrar GATT /hogpd una vez (HID 0x1812 + DIS 0x180a)
  └─ API loopback 127.0.0.1:8765
  └─ bucle 1 s:
       refrescar BlueZ · capturar generación de StartNotify ·
       anunciar solo si no hay enlace · bloquear si el vínculo desaparece
```

- El GATT **no se desregistra** hasta la parada ordenada. No se llama a
  `Device1.Disconnect` al salir: salir no es motivo para tirar el enlace.
- Anuncio: instancia 1, conectable, AD y scan response idénticos a los del
  ensayo físico; solo cambia el tratamiento explícito del Timeout.
- La puerta de emisión reutiliza el criterio ya probado: vínculo `Bonded`,
  `StartNotify` de BlueZ, monitor HCI vivo, un único dispositivo conectado y
  la misma generación de enlace. Un cambio de generación invalida la
  suscripción hasta un nuevo `StartNotify`.
- La generación 0 es válida cuando el enlace ya existía al arrancar (no habrá
  un evento `CONNECTED` nuevo). Por eso la suscripción se marca con un flag
  `captured` independiente del número, y el arranque siembra la generación del
  enlace preexistente en 1; nunca se usa 0 como centinela.
- Salud del ciclo: si el monitor HCI muere, se retira el anuncio y todo queda
  bloqueado (`monitor_down`); no se finge un reanuncio operativo. Si cambia el
  owner D-Bus de `org.bluez` (reinicio de `bluetoothd`), el `sender` de
  `StartNotify` y el registro GATT de la fase anterior dejan de ser válidos:
  el daemon marca `bluez_restarted`, retira el anuncio y rechaza teclas. **No
  hay recuperación automática en esta fase**: hay que reiniciar el daemon, y
  eso queda fuera del primer ensayo físico (ver §7).

## 4. API local

Solo loopback (`127.0.0.1`/`::1`). Si `HOGPD_TOKEN` está definido, `/key`
exige `X-Hogpd-Token`; `/state` queda legible para sondeo local. Sin CORS.

```sh
curl -s http://127.0.0.1:8765/state
curl -s -X POST http://127.0.0.1:8765/key \
  -H 'Content-Type: application/json' -d '{"name":"right"}'
# Silencio de anuncio (90 s por defecto) tras arrancar el proyector desde HA:
curl -s -X POST http://127.0.0.1:8765/quiet \
  -H 'Content-Type: application/json' -d '{"seconds":90}'
```

`GET /state`:

```json
{"version":"0.2.0","bonded":true,"connected":true,"subscribed":true,
 "advertising":false,"gatt_registered":true,"generation":7,"monitor_ok":true,
 "blocked":"","layout_fingerprint":"…","last_key":"right",
 "last_key_at":"2026-11-27T…Z","keys_accepted":1,"keys_rejected":0,
 "smp_failures":0,"peer_rebond_suspected":false,"power_available":false}
```

`POST /key` acepta exactamente `{"name":"…"}` con
`right|left|down|up|select|volume_up|volume_down|menu`. Campos extra, otro
método, otro content-type o cuerpo > 512 bytes se rechazan.

`POST /quiet` acepta cuerpo vacío, `{}` o `{"seconds":N}` (1..600; 90 por
defecto) y devuelve `{"ok":true,"quiet_seconds":N}`. Solo aplaza el anuncio
mientras la ventana siga viva: **no** desconecta, desuscribe ni toca bonds. Si
llega con un enlace activo no cambia nada visible. `quiet_seconds` en `/state`
indica el tiempo restante.

| Resultado | HTTP | Cuerpo |
|---|---|---|
| Emitida (pulsación y liberación aceptadas) | 200 | `{"ok":true,"result":{…}}` |
| Sin vínculo / sin suscripción / ocupado | 409 | `not_ready` + `reason` |
| Generación cambiada, monitor caído, enlace perdido, otra conexión | 503 | `link_changed` + `reason` |
| Pulsación aceptada, liberación fallida | 502 | `release_failed` (no se reintenta) |
| Power | 403 | `power_disabled` |
| Tecla desconocida | 400 | `unknown_key` |

La API **no encola**: si la puerta no está abierta en ese instante, rechaza.

## 5. Compilar, probar y ejecutar

```sh
mkdir -p .build
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o .build/hogp-local-pair .

# Suite completa con el detector de carreras en macOS: el codigo HCI/MGMT
# Linux-only vive tras build tags, asi que el paquete entero compila en darwin.
gofmt -l .            # debe quedar vacio
go vet ./...
go test -race ./...

# Verificación cruzada (binario de producción)
GOOS=linux GOARCH=arm64 go vet ./...
GOOS=linux GOARCH=arm64 go test -c -o /tmp/daemon-tests-arm64 .
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o .build/hogp-local-pair .
```

En el host HAOS (no en el complemento SSH), con `XIAOMI_BLE_PEER` definido:

```sh
.build/hogp-local-pair --mode inspect        # solo lectura
.build/hogp-local-pair --mode daemon --api 127.0.0.1:8765
```

`--mode inspect` no requiere root ni HCI; `--mode daemon` sí requiere D-Bus y
sockets HCI del host (verificado en HAOS 18.5: `HCI_SOCKET_OK`).

### 5.1 Alta única con ventana explícita (`--commission`)

El daemon normal exige vínculo y nunca empareja. Para dar de alta **solo** al
peer configurado, sin borrar vínculos y sin JustWorks:

```sh
# 1. Daemon con GATT/anuncio vivos y ventana de alta (5 min por defecto)
XIAOMI_BLE_PEER=... /mnt/data/hogpd/hogp-local-pair --mode daemon \
  --commission --commission-window=5m --api 127.0.0.1:8765

# 2. El TV muestra un PIN al abrir "Añadir mando". Se introduce por el FIFO
#    0600, sin argv ni logs (el valor no se imprime):
read -rsp 'PIN del TV: ' PIN; echo
printf '%s' "$PIN" | ssh -p 22222 -i <clave> root@<host> 'cat > /run/hogpd-passkey.fifo'
unset PIN
```

Reglas de la ventana: solo el peer configurado; el agente solo acepta
`RequestPasskey` (rechaza `RequestConfirmation`, `DisplayPasskey`,
`RequestAuthorization`, PIN legacy); `Pairable` se activa y se restaura solo;
el FIFO se crea 0600 y se borra al cerrar; no se llama a `RemoveDevice` ni se
toca el mando original. Al confirmar el bond, el mismo proceso sigue como
daemon permanente (no reinicia GATT ni anuncio). Si el bond local ya existía y
Android no vuelve a emparejar, la ventana caduca sin cambios y se informa.

## 6. Icono de mando ausente: diagnóstico, no conclusión

Hecho observado: el Xiaomi muestra icono de mando para el mando original, no
para la Pi. No hay evidencia de que ese icono sea la causa del fallo de
suscripción; tampoco de que sea solo cosmético. Candidatos, sin orden de
causa:

1. **Appearance GAP.** El AD verificado no lleva `0x19`; el servicio GAP de
   BlueZ expone `0x2A01` a partir de la clase del adaptador. Un valor 0 o
   ausente puede hacer que Android clasifique el dispositivo como BLE genérico.
2. **Class of Device / Major Device Class.** Nuestro adaptador probablemente no
   tiene clase de periférico HID configurada.
3. **UUIDs anunciados.** El AD/scan response verificado anuncia `0x1812`, pero
   no `0x180F` (batería) ni otros servicios que el host puede esperar de un
   mando.
4. **Report Map.** Declara dos informes (ID 1 y `0xF1`) y solo existe
   característica para el ID 1. Es el mismo desajuste que ya se relacionó con
   los bucles al añadir la segunda característica, sin causalidad probada.
5. **PnP / VID-PID.** La Pi devuelve VID `0x2717`, PID `0x32b8` (los del mando
   original), pero los ensayos registraron `hid_info_callback pid=0x0 vid=0x0`
   en Android. La UI de Xiaomi podría usar su propia lista blanca por nombre,
   dirección o estado del asistente, no solo el descriptor.

Datos a comparar **sin modificar nada**:

| Dato | Mando original | Pi |
|---|---|---|
| `Device1.Appearance`, `Class`, `UUIDs`, `Modalias` | `--mode inspect` con su dirección (solo lectura) | `--mode inspect` con la dirección de la Pi |
| Appearance/Class vistos por Android | `adb shell dumpsys bluetooth_manager` (solo lectura, requiere autorización aparte) | igual |
| Dispositivo de entrada Android | `adb shell dumpsys input` (VID/PID, clases, descriptor) | igual |
| AD real (tipos 0x01/0x03/0x19, UUIDs) | captura pasiva de un anuncio al pulsar un botón | captura pasiva del anuncio del daemon |
| Servicio GAP `0x2A01` | lectura GATT desde un cliente de prueba | ídem |

No se debe fijar `0x03C1` (teclado) ni `0x0180` (mando genérico) por
imitación: primero se mide el valor del mando original. En BlueZ 5.86 el
`0x2A01` del GAP se sirve desde `btd_adapter_get_class`
(`gap_appearance_read_cb`, `src/gatt-database.c`), es decir, desde la clase del
adaptador y no desde nuestro árbol GATT. El comando MGMT «Set Appearance»
aparece en `doc/mgmt-protocol.rst`, pero no se localizó su manejador en esta
versión descargada; no se propone usarlo ni se afirma que esté disponible.
Cambiar apariencia o clase sería una prueba aparte con rollback y medida previa
del mando original; no forma parte de este entregable. La relación entre el
icono ausente y el fallo de reconexión sigue **sin demostrar**: puede ser solo
clasificación de UI o puede señalar un perfil incompleto, pero ninguna de las
dos cosas se deduce de los datos actuales.

## 7. Despliegue real y límites (2026-11-27)

Verificado en el host HAOS 18.5 (Raspberry Pi 5): root temporal, sockets HCI
(`HCI_SOCKET_OK`), D-Bus y `/mnt/data` persistentes. El binario se copió a
`/mnt/data/hogpd-live-20261127/` y se arrancó como **unidad transitoria** de
systemd (no hay fichero de unidad instalado):

```sh
systemd-run --unit=hogpd-test --collect \
  --property=WorkingDirectory=/mnt/data/hogpd-live-20261127 \
  --property=StandardOutput=append:/mnt/data/hogpd-live-20261127/daemon.log \
  --property=StandardError=append:/mnt/data/hogpd-live-20261127/daemon.log \
  --setenv=XIAOMI_BLE_PEER=... \
  /mnt/data/hogpd-live-20261127/hogp-local-pair --mode daemon --api 127.0.0.1:8765
```

Motivo: `dropbear.service` mata todo su cgroup al cerrar el SSH temporal; un
`setsid`/`nohup` desde esa sesión muere con él. La unidad transitoria sobrevive
al cierre de SSH, pero **no sobrevive a un reinicio del host**; no es una
instalación permanente. Rollback: `systemctl stop hogpd-test.service`, borrar
`/mnt/data/hogpd-live-20261127`, retirar la clave SSH temporal y verificar que
el vínculo sigue `Bonded: yes`. No se toca el mando original.

### 7.1 Arnés ADB de laboratorio (separado del producto)

`tools/lab/adb_observe.sh` solo lee `dumpsys bluetooth_manager` y `logcat`
(ACL/BOND/HID) y enmascara direcciones. **No** se importa desde Go, no lo usa
el daemon/API y no forma parte de la solución: la integración final no puede
depender de ADB. No se usó para inyectar teclas, Power ni reset de Bluetooth.

### 7.2 Evidencia real del alta (no hipótesis)

- Alta con PIN por FIFO 0600: `HOGPD_PASSKEY_REQUIRED`,
  `HOGPD_PASSKEY_SUBMITTED`, `HOGPD_COMMISSION_END reason=bonded bonded=true`.
- `HOGPD_HOGP_SUBSCRIBED` y `HOGPD_READY_FOR_KEYS`; `keys_accepted=0` (no se
  envió ninguna flecha).
- Android 6.0.1: `ACL_CONNECTED` 22:44:40, dispositivo HID de entrada creado
  22:44:51, `ACL_DISCONNECTED` 22:45:24. El Pi sigue en `HidService`
  (`state=0`) y el vínculo `Bonded=yes`: **Android no borró el alta**.
- Desconexión: el controlador local envió `Disconnect` (reason 0x13) ~4 s
  después de `READY_FOR_KEYS`. No hay panic ni OOM del daemon. **Hipótesis, no
  hecho**: BlueZ cierra el enlace cuando Android termina el flujo de alta y
  deja el cliente GATT; no se ha demostrado la causa exacta.
- Sin reconexión automática en ~10 min: Android no inicia `ACL_CONNECTED`.
  **Hipótesis**: su host HID no escanea fuera de la UI de ajustes/alta. Falta
  la prueba de reconnection sin `ADD_REMOTE`.

Criterio de NO-GO se mantiene: bucle de desconexión, pérdida del vínculo en
Android o `/state` sin `subscribed` tras la ventana acordada.

**Fuera del primer ensayo:** si `bluetoothd` se reinicia durante la prueba, el
daemon detecta el cambio de owner, retira el anuncio y queda bloqueado
(`bluez_restarted`). No se re-registra el GATT ni se renueva el `sender`; la
recuperación es reiniciar el proceso y repetir la comprobación de `/state`.
Tampoco se recupera automáticamente una muerte del monitor HCI
(`monitor_down`). Ambas cosas se documentan como límite conocido, no como
funcionalidad de esta fase.

### 7.3 Bucle SMP del 2026-11-27 (evidencia Android + HCI)

- HCI del host: por cada conexión, `LE Connection Complete 0x00` → `SMP Pairing
  Request` io_capability 0x04 (KeyboardDisplay), auth 0x05 (Bonding|MITM) →
  `SMP Pairing Failed 0x05` (Pairing Not Supported) → `Disconnect 0x13`. 98
  pares en ~20 min, mismo handle 0x0040.
- Lado Android (ADB de solo lectura vía la integración `androidtv`, sin UI):
  - `BondStateMachine`: `createBond ... AA:BB:CC:DD:EE:02` (dirección pública
    con OUI Raspberry Pi, nombre cacheado «小米蓝牙语音遥控器») y en el mismo
    instante `10 (BOND_NONE) → 11 (BOND_BONDING) → 10`. Repetido en cada intento.
  - `grep -c 'NewState: 12'` = **0** en todo el buffer retenido (23:09–23:17):
    Android nunca llegó a `BOND_BONDED` en esa ventana.
  - Quien llama `createBond` es `BleRemoteControllerService` del proyector, no
    los ajustes del sistema.
  - `HidService mInputDevices: AA:BB:CC:DD:EE:02 : 0` es una entrada HID
    desconocida, **no** prueba de vínculo: la lectura de 7.2 («Android no borró
    el alta») queda corregida por esta evidencia.
- Conclusión: vínculo **asimétrico**. Pi `Bonded=yes`, Android `BOND_NONE`. Sin
  agente, BlueZ contesta `Pairing Failed 0x05`; Android aborta a `BOND_NONE` y
  desconecta 0x13; el anuncio lo reintenta → bucle infinito.
- Lo que **no** es la causa (comprobado): la identidad BLE del Pi es estable
  (misma dirección pública en todos los `createBond`), así que no hay que fijar
  AddressType ni RPA; el monitor HCI tampoco pierde el peer (CONNECTED y
  DISCONNECTED son del mismo handle 0x0040). El `blocked=link_not_tracked` del
  `/state` es informativo y posterior al fallo SMP, no su causa.

Corrección aplicada (sin agente permanente):

- `commissionCheck` ya no cierra la ventana con un bond preexistente:
  `bondedAtStart` se lee al abrir y solo la cierran un passkey **y** un bond
  creado en esa misma ventana (`commissionOutcome`). En el caso asimétrico real
  (Pi ya `Bonded=yes`) la ventana sigue abierta hasta su plazo, que es lo que
  interesa: el agente sigue disponible para que Android complete el alta. Antes
  cerraba 8 ms después del passkey (`20 HOGPD_COMMISSION_END` tras `12
  HOGPD_PASSKEY_SUBMITTED` en el alta de 22:44).
- `RequestPasskey` limita la espera al tiempo restante de la ventana (máximo
  60 s) y rechaza si ya expiró; `Cancel` libera la espera pendiente en vez de
  dejar el agente bloqueado y un PIN obsoleto en la FIFO.

Recommissioning recomendado (una vez, cierre automático, sin agente después):

```sh
# parar la unidad transitoria anterior y arrancar con ventana corta
systemd-run --unit=hogpd-test --collect ... \
  hogp-local-pair --mode daemon --api 127.0.0.1:8765 \
  --commission --commission-window=3m --passkey-fifo /run/hogpd-passkey.fifo
# en la TV: menú de emparejamiento; el código de 6 dígitos va a la FIFO
# al cerrarse la ventana (bonded o plazo) no queda ningún agente registrado
```

Criterio de vínculo sano: `BondStateMachine` con `NewState: 12` (BOND_BONDED),
`/state` con `bonded=true` y `keys_accepted` sin cambios, y ninguna nueva
`SMP Pairing Request` en HCI después de cerrar la ventana.

Límite conocido (no implementado): si Android vuelve a borrar el vínculo, el
daemon vuelve al bucle 0x05 hasta que se abra otra ventana. Es el
comportamiento de seguridad correcto, pero el anuncio perpetuo con
`Bonded=yes` en el Pi cuesta batería y logs; frenarlo tras N intentos SMP
fallidos queda como propuesta, no como código.

### 7.4 Prueba en vivo del fix (2026-11-27 23:28–23:34)

Binario del commit `f7fe9d3` (`sha256 afa059c1…637d`) ejecutado en el host
como unidad transitoria `hogpd-test` con `--commission
--commission-window=3m`. La UI de alta se abrió por ADB (una sola vez,
`am start -W -a com.xiaomi.mitv.settings.ADD_REMOTE` →
`.bluetooth.AddRemoteActivity`, componente resuelto con `pm dump`); sin tocar
Power, botones ni el mando original. El passkey se leyó de la pantalla y se
entregó por el FIFO 0600 (nunca en logs ni en argv).

Evidencia Android (`logcat -s BondStateMachine`, peer del Pi):

```
23:28:55.889 createBond BondState is:10
23:28:55.901 OldState: 10 NewState: 11
23:28:57.743 sspRequestCallback ... pairingVariant 3 passkey
23:29:14.823 OldState: 11 NewState: 12   (BOND_BONDED, primer caso observado)
23:29:47.706 bondStateChangeCallback Status: 0 newState: 0
23:29:47.709 OldState: 12 NewState: 10   (bond eliminado)
```

Evidencia daemon:

```
HOGPD_PASSKEY_REQUIRED timeout_seconds=60
HOGPD_PASSKEY_SUBMITTED
HOGPD_HOGP_SUBSCRIBED / HOGPD_READY_FOR_KEYS
LOCAL_DISCONNECT_COMMAND handle=0x0040 reason=0x13
DISCONNECTED handle=0x0040 reason=0x16
HOGPD_COMMISSION_END reason=timeout bonded=true
```

Qué demuestra: el fix cumple su objetivo — Android llega a `BOND_BONDED` y la
ventana ya no se cierra con el bond previo del Pi (termina por plazo). Qué no
Qué no demuestra: el vínculo no perdura; el host corta el enlace 3.353 s
después de la última confirmación ATT de Android (`opcode=0x1e`, no de
`READY_FOR_KEYS`, que es anterior) y Android borra el bond 0.7 s más tarde. La
causa del `LOCAL_DISCONNECT_COMMAND 0x13` se analiza en §7.5 y no está en el
daemon.

Criterio de éxito corregido: `NewState: 12` **y** que siga siendo 12 al menos
60 s después (sin `12→10`), `/state bonded=true`, y ninguna
`SMP Pairing Request` nueva tras cerrar la ventana. Solo `NewState: 12` no
basta.

### 7.5 Quién emite el `LOCAL_DISCONNECT_COMMAND reason=0x13` (2026-11-27)

Pregunta: ¿lo emite el daemon (cierre de la ventana de alta, timeout de fase,
watchdog, carrera con `StartNotify`) o BlueZ? Respuesta con evidencia de
código y de fuente: **lo emite `bluetoothd`, no el daemon**, y el disparador
más probable es el temporizador ATT de 30 s sobre una indicación que Android
confirma tarde (~30 s). La ventana de alta queda descartada como causa.

**1. El daemon no tiene ninguna ruta de desconexión.** Enumeración exhaustiva
de sus escrituras a BlueZ/MGMT (grep de `.Call(` y de `request(fd,…)` en todo
el paquete, sin tests):

| Llamada | Fichero:línea | ¿Puede tirar el enlace? |
|---|---|---|
| `AgentManager1.RegisterAgent` / `RequestDefaultAgent` / `UnregisterAgent` | `daemon_commission.go:239,243,359,385` | No: solo el agente SMP |
| `Properties.Set Adapter1.Pairable` | `daemon_commission.go:266` | No: propiedad del adaptador |
| `GattManager1.RegisterApplication` / `UnregisterApplication` | `hogpd.go:190,204` | Indirecto, ver punto 4 |
| MGMT `0x003f` (Remove Advertising), `0x0054`/`0x0055` (Add Ext Advertising Params/Data) | `hogpd.go:305,315,320,328` | No: publicidad, no enlace |

No existe `Device1.Disconnect`, ni `RemoveDevice`, ni MGMT `0x0014`
(«Disconnect», `doc/mgmt-protocol.rst:899`), ni un `HCI_Disconnect` propio.
`0x003f` es «Remove Advertising» (`doc/mgmt-protocol.rst:2867`), no una
desconexión. El único camino que sí imprime algo al final de la ventana es
`finishCommission` (`daemon_commission.go:342-372`): desregistra el agente,
restaura `Pairable` y borra el FIFO.

**2. La ventana de alta no puede ser la causa, por orden de eventos.** En la
corrida de 23:29 el log muestra `LOCAL_DISCONNECT_COMMAND` → `DISCONNECTED` y
**después** `HOGPD_COMMISSION_END`. `commissionCheck` corre en el tick de 1 s
(`daemon_monitor.go:110`) y `finishCommission` imprime en la misma llamada, así
que si el cierre de ventana hubiera disparado el corte, `COMMISSION_END`
aparecería antes, no después.

**3. `reason=0x13` no significa «lo cortó el otro extremo».** Cuando se cierra
localmente el último canal L2CAP, el kernel fija
`conn->disc_reason = HCI_ERROR_REMOTE_USER_TERM` (0x13) antes de mandar el
`HCI_Disconnect` (`net/bluetooth/l2cap_core.c:588,7895,8293`, v6.6), y el
controlador reporta luego `0x16` (terminado por el host local). Es decir: un
corte **local** siempre viaja con razón 0x13. La razón no atribuye el extremo;
la línea `DISCONNECTED … reason=0x16` sí atribuye el corte al host local.

**4. Los únicos cortes locales de BlueZ son violaciones del protocolo ATT, y
todas dejan esta misma firma.** En BlueZ 5.86 `src/shared/att.c` hay cuatro
puntos que llaman `io_shutdown(chan->io)` (corte local inmediato → el kernel
manda `HCI_Disconnect` con `disc_reason` 0x13 → el controlador reporta `0x16`,
exactamente lo observado):

| Línea | Condición | Efecto |
|---|---|---|
| 474-506 `timeout_cb` | 30 s sin respuesta a un `pending_req` **o** a un `pending_ind` (`ATT_TIMEOUT_INTERVAL 30000`, línea 32) | cierra el bearer |
| 830-838 | llega una *respuesta* ATT sin petición pendiente | cierra el bearer |
| 886-895 `handle_conf` | llega una *confirmación* `0x1E` sin indicación pendiente (o PDU inválida) | cierra el bearer |
| 1077-1085 | llega una petición con otra petición ya en curso | cierra el bearer |

Ninguno de los cuatro es un temporizador del daemon. `passkeyWait` solo vive
dentro de `RequestPasskey` y ya había terminado; no hay ningún otro
`time.After`/deadline de enlace en el paquete.

**5. Qué encaja con los tiempos reales de la corrida de 23:29.** Timestamps del
monitor (`daemon-final.log`):

```
23:29:43.555  ATT direction=RX handle=0x0040 opcode=0x1e   (confirmación de Android)
23:29:46.908  LOCAL_DISCONNECT_COMMAND handle=0x0040 reason=0x13   (+3.353 s)
23:29:46.976  DISCONNECTED handle=0x0040 reason=0x16               (+68 ms)
23:29:47.7    Android: 12 → 10 (borra el bond)
```

Dos lecturas compatibles con la tabla anterior, y **solo una** de ellas es un
timeout de 30 s:

- **Timeout de 30 s sobre una operación enviada por BlueZ hacia las 23:29:16.9**
  (justo el instante de la suscripción/servicio, ~2 s después del bond). En
  `att.c` una petición (`pending_req`) y una indicación (`pending_ind`) pueden
  estar pendientes a la vez y tienen temporizadores independientes, así que la
  confirmación de las 43.555 s pudo cancelar el de la indicación mientras el de
  la petición seguía vivo y venció a los 46.9 s. Encaja al milisegundo con el
  patrón 28-33 s de las corridas 13:47/13:57/14:54/18:35.
- **Confirmación inesperada o respuesta inesperada** (líneas 838/895). Encaja
  con el hueco de 3.35 s solo si el PDU culpable no es el `0x1e` registrado,
  porque esas dos rutas son inmediatas.

La confirmación de Android a las 43.555 s también deja un hecho propio: llega
**26-30 s tarde** (en el ensayo ATT instrumentado, 29,954 s). Android es lento
confirmando indicaciones en este proyector; cualquier operación pendiente que
dependa de su respuesta vive al filo del límite de BlueZ.

Quién origina la operación pendiente: del lado del daemon, la única escritura
relevante es `GattManager1.RegisterApplication`, que hace que `bluetoothd`
restaure el CCC de *Service Changed* de cada dispositivo vinculado y notifique
`0x0001–0xFFFF` (`src/gatt-database.c:4278-4305`;
`gatt_db_service_added`, 1587-1593; envío como indicación en
`send_notification_to_device`, 1413-1508). Si el peer ya estaba conectado al
registrar, esa indicación sale inmediatamente. No queda excluido que la
operación pendiente sea una petición del propio `bluetoothd` como cliente GATT
(caché de servicios) o el CCC del informe `2A4D` en modo indicación: el
`opcode`/`attr` exacto no se conservó en el informe.

**6. Prueba discriminante que falta (una sola sesión, solo lectura):**

```sh
# 1. El monitor ya registra opcode y attr de cada operación ATT del peer:
grep -nE "opcode=0x(08|0a|10|12|1d)" /mnt/data/hogpd-live-20261127/daemon.log | tail -20
#    ¿hay una petición TX (0x08/0x0a/0x10) sin respuesta ~30 s antes del corte?
# 2. bluetoothd con debug nombra la rama exacta que cerró el bearer:
journalctl -u bluetooth --since "2026-11-27 23:29:10" --until "2026-11-27 23:30:05"
#    "Operation timed out: 0x.."        -> timeout de 30 s (att.c:474)
#    "Received unexpected ATT response"  -> att.c:830
#    "Received unexpected/invalid ATT confirmation" -> att.c:886
# 3. CCC efectivo del informe y de Service Changed (solo lectura):
ls -l /var/lib/bluetooth/*/*/attributes 2>/dev/null
```

- Si el log de bluetoothd dice `Operation timed out: 0x1d` sobre `0x2A05`: el
  disparador es el registro de la app con el peer conectado; la mitigación es
  no registrar en ese momento (o aceptar el corte como límite de BlueZ 5.86).
- Si dice `Operation timed out` con opcode de petición (`0x08`/`0x0a`/`0x10`):
  el pendiente es una lectura de `bluetoothd` que Android no contesta; la
  mitigación no está en este repositorio y hay que decidirla con esa traza.
- Si dice `unexpected ... confirmation`: el `0x1e` de Android llegó cuando
  BlueZ ya no esperaba indicación; investigar el desfase de CCC.
- Si no aparece ninguna de las tres y el corte coincide con
  `HOGPD_COMMISSION_END`: entonces sí hay que revisar el cierre de ventana.

**No se modificó código.** El corte lo ejecuta `bluetoothd` dentro de `att.c`;
ninguna mitigación del daemon tiene causalidad demostrada y las tres candidatas
(orden estable de handles, momento del `RegisterApplication`, `Flags` del
informe) cambian el perfil físico verificado. Se dejan como ensayos, con la
traza de arriba como puerta de entrada.

**Verificación offline ejecutada en esta sesión (sin cambios de código):**

```
GOOS=linux GOARCH=arm64 go vet ./...      # limpio
GOOS=linux GOARCH=arm64 go test -c        # compila
GOOS=linux GOARCH=arm64 go build          # binario aarch64
gofmt -l .                                # vacío
git diff --check                          # limpio
```

`go test -race` no se pudo ejecutar: `-race` exige cgo y no hay runtime Linux
arm64 local (el puerto 22222 del host está cerrado y no quedan claves
temporales), así que queda pendiente en la próxima sesión con acceso. `go test`
en macOS no aplica: el paquete usa `unix.AF_BLUETOOTH`/`SockaddrHCI` solo Linux.

### 7.6 Prueba en vivo con `bluetoothd -d` (2026-11-27 23:52–23:58)

Objetivo: capturar el log interno de BlueZ en la ventana del corte. Como el
`bluetoothd` de HAOS 18.5 (BlueZ 5.85) está compilado con `DBG` pero arranca sin
`-d`, se añadió un drop-in **volátil** en
`/run/systemd/system/bluetooth.service.d/debug.conf` (`ExecStart=` vacío +
`ExecStart=/usr/libexec/bluetooth/bluetoothd -d`), se hizo `daemon-reload` y se
reinició **solo `bluetooth.service`** (no HA ni la Pi). El drop-in se retiró y
el servicio se reinició sin `-d` al terminar; el vínculo local del mando siguió
`Bonded: yes` antes y después.

Corrida de alta (23:52:57, `--commission --commission-window=3m`, mismo binario
`afa059c1…637d`, UI «Añadir mando» abierta una sola vez por ADB, PIN por FIFO
0600):

```
23:53:21.090  TX 0x02 (Exchange MTU Request, cliente GATT de bluetoothd)
23:53:21.090  TX 0x1d attr=0x0008   (Service Changed, indicación)
23:53:23.07   Android 11 → 12 (BOND_BONDED)
23:53:50      bluetoothd: src/gatt-database.c:service_changed_conf()
23:55:40      POST /key right → 200, keys_accepted=1
```

- La confirmación `0x1e` llegó **29,729 s** después de la indicación: dentro del
  `ATT_TIMEOUT_INTERVAL` de 30 s. `journalctl -u bluetooth` de toda la ventana
  (con `-d`) no contiene **ni una** línea `Operation timed out`,
  `Received unexpected ATT response` ni `unexpected/invalid ATT confirmation`.
- El enlace aguantó **2 min 43 s** con `subscribed=true`, Android en
  `NewState: 12` y sin `LOCAL_DISCONNECT_COMMAND`; la flecha derecha se entregó
  (`keys_accepted=1`). Es la primera corrida con vínculo **y** tecla real
  sostenidos.
- Dos ciclos más de la misma indicación (reinicio del daemon sin tocar la UI):
  confirmada a **29,97 s** (23:56:45) y sin corte; el ACL siguió arriba. En esos
  ciclos Android no reescribió el CCC del informe, así que `subscribed` quedó en
  `false` y `/key` respondió `409 not_ready` (la API no encola): reiniciar el
  daemon re-registra la app GATT y pierde la suscripción sobre un ACL vivo.

Comparación con la corrida que sí falló (§7.4/7.5): allí la confirmación llegó
**30,667 s** después de la indicación (fuera del límite de 30 s) y el corte
llegó 3,353 s después de esa confirmación. Las tres corridas de hoy sitúan la
latencia de Android en 29,7–30,7 s, justo sobre el temporizador de indicación de
BlueZ.

Qué queda demostrado y qué no:

- **Demostrado:** el corte no es determinista; aparece solo en la corrida con
  confirmación > 30 s. El `Service Changed` que arma ese temporizador lo envía
  `bluetoothd` al registrar/renovar la app GATT con el peer vinculado
  (`gatt_db_service_added` → `send_service_changed`), no el daemon.
- **No demostrado:** la rama exacta de `att.c`. Las dos candidatas
  (`timeout_cb`, `att.c:474-506`, y confirmación inesperada, `att.c:886-895`)
  cortan **inmediatamente**; ninguna explica el retardo de 3,35 s observado en
  la corrida fallida, y esa corrida es anterior a `-d`, así que no hay línea que
  la nombre.
- **Prueba discriminante que falta:** repetir el alta hasta que la confirmación
  caiga > 30 s **con `-d` activo** y leer en `journalctl -u bluetooth` la línea
  exacta (`Operation timed out: 0x1d` vs `Received unexpected/invalid ATT
  confirmation`). Sin esa línea no se toca código: cualquier mitigación
  (suprimir el `Service Changed`, CCC a cero, orden de handles) cambia el perfil
  físico verificado y no tiene causalidad probada.

Limpieza verificada: `hogpd-test` parado, drop-in retirado, `bluetooth.service`
sin `-d`, `/root/.ssh/authorized_keys` borrado (0 claves, `22222` cerrado) y
`Bonded: yes` intacto. No se ejecutó `git push`.

### 7.7 Corte fallido capturado con `-d`: línea exacta (2026-11-28 00:05–00:06)

La prueba discriminante de §7.6 ya está hecha. Con `bluetoothd -d` activo, una
sola muestra bastó: la confirmación de Android llegó **97 ms después** del
límite y `bluetoothd` cortó el enlace. Línea decisoria, con precisión de
microsegundos (`journalctl -o short-precise`), copiada a
`/mnt/data/hogpd-live-20261128/bluetoothd-debug-window.log`:

```
00:05:58.606724  src/shared/att.c:timeout_cb() (chan 0x558d96b210) Operation timed out: 0x1d
```

Secuencia completa (mismo reloj del host, daemon `afa059c1…637d`,
`--commission --commission-window=30m`, UI «Añadir mando» abierta **una** vez
por ADB, PIN por FIFO 0600):

```
00:05:33.943  LINK CONNECTED handle=0x0040
00:05:33.968  bluetoothd: gatt-database.c:send_notification_to_device() GATT server sending indication
              (la indicación queda ENCOLADA al conectar; aún no sale)
00:05:58.606  LINK TX opcode=0x1d attr=0x0008          <-- Service Changed en el aire
00:05:59.909  Android BondStateMachine: 11 -> 12
00:06:28.606724  att.c:timeout_cb() Operation timed out: 0x1d
00:06:28.606750  gatt-database.c:service_changed_conf()   <-- callback de descarte, no la confirmación real
00:06:28.606835  att.c:disconnect_cb() Failed to obtain disconnect error: Bad file descriptor
00:06:28.703  LINK RX opcode=0x1e                     <-- confirmación 30,097 s después de 0x1d
00:06:32.860  LINK LOCAL_DISCONNECT_COMMAND reason=0x13
00:06:32.933  LINK DISCONNECTED reason=0x16
00:06:32.934  bluetoothd: adapter.c:dev_disconnected() ... reason 2
00:06:33.629  Android BondStateMachine: 12 -> 10 (borra el vínculo de su lado)
```

Qué queda demostrado, punto por punto:

- **La rama es `timeout_cb`** (`src/shared/att.c:474`), no una confirmación
  inesperada ni una respuesta inesperada: el `0x1e` llegó cuando el canal ATT
  ya estaba cerrado, así que `handle_conf` no lo procesó. El temporizador se
  armó en `can_write_data()` al escribir el `0x1d` y venció a los
  **30,0007 s** exactos (`ATT_TIMEOUT_INTERVAL 30000`, `att.c:32`).
- **El retardo de 3,3–4,3 s que §7.6 no explicaba no es la decisión**: es el
  desmontaje posterior a `io_shutdown(chan->io)`. `timeout_cb` cierra el canal
  ATT de inmediato (a las 00:06:28.606) y el kernel tarda ~4,3 s en tirar el
  ACL (`dev_disconnected` a las 00:06:32.934). En la corrida fallida de 23:29
  fueron 3,353 s por lo mismo.
- **El margen es de décimas**: la confirmación de Android cae en 29,7–30,7 s
  (cuatro muestras: 29,729 / 29,970 / 30,097 / 30,667 s). Una de cada cuatro
  cruza el límite. No hay holgura que el daemon pueda ampliar.
- **`service_changed_conf()` a las .606750 no es la confirmación**: es el
  callback de descarte que `disc_att_send_op()` invoca al vencer el
  temporizador. Confirma que la indicación seguía pendiente en ese instante.

Por qué **no es arreglable desde el daemon** (revisados `daemon_commission.go`,
`hogpd.go`, `main_pair_power.go` y el código de BlueZ 5.85):

1. La indicación la encola BlueZ, no el daemon, en dos rutas de núcleo:
   `gatt_db_service_added()` → `send_service_changed()` en **cada**
   `RegisterApplication` (`gatt-database.c:1587-1593`) y
   `btd_gatt_database_restore_svc_chng_ccc()` en el arranque del adaptador
   (`adapter.c:9454`), que notifica `0x0001–0xFFFF` a todo dispositivo vinculado
   con CCC persistido. Ambas son incondicionales: no comparan el *hash* de la
   base, así que **estabilizar los handles no las evita**.
2. Si el peer está desconectado, la indicación queda pendiente
   (`state_set_pending`) y se envía en cuanto el servidor GATT conecta
   (`btd_gatt_database_server_connected`): exactamente las 00:05:33.968. El
   daemon no puede impedir que BlueZ tenga un `pending` para un peer vinculado
   con `[ServiceChanged] CCC_LE=2` (valor que persiste el propio BlueZ y que
   escribe Android).
3. Registrar más tarde no mejora nada: si el peer ya está conectado,
   `send_service_changed` envía la indicación **de inmediato**, con el mismo
   temporizador de 30 s y la misma latencia de Android. No registrar no es una
   opción: sin app GATT no hay HID que Android pueda descubrir.
4. El temporizador (30 s) y la latencia de confirmación (~30 s) están fuera del
   proceso. Ninguna llamada de `GattManager1`/`AgentManager1` los toca.

Las únicas salidas son de sistema operativo, no de este repositorio: parchear
`ATT_TIMEOUT_INTERVAL` en el `bluetoothd` de HAOS, o borrar el CCC persistido
de *Service Changed* del dispositivo (cambia el perfil verificado y Android
puede reescribirlo). **No se modifica código**: el daemon no tiene ninguna
acción que mueva esa carrera.

Estado tras la prueba: el vínculo del Pi sigue `Bonded: yes`; Android borró su
lado (12→10) al perder el enlace, el mismo caso asimétrico ya documentado. El
mando original no se tocó. `authorized_keys` del complemento SSH verificado con
sus 3 líneas antes y después (el incidente previo no se reprodujo).

Limpieza verificada: `hogpd-test` parado, drop-in retirado,
`bluetooth.service` reiniciado sin `-d`, `ListSSHAuthKeys` vacío, `dropbear`
parado y `22222` cerrado, `/run/hogpd-passkey.fifo` borrado. Sin `git push`.

### 7.8 Borrado del vínculo fantasma: el problema de raíz queda resuelto (2026-11-28 00:29–00:34)

Prueba autorizada explícitamente por el operador: borrar en la Pi el vínculo
asimétrico con `AA:BB:CC:DD:EE:01` (MiProjLAS2) y repetir el alta manual una
vez. Solo se tocó el vínculo Pi↔Xiaomi; el mando original y su vínculo con el
proyector no se tocaron en ningún momento (no aparece en la Pi: está vinculado
al proyector, no al adaptador del host).

**Estado previo (confirma la premisa de §7.7).** `bluetoothctl info`:
`Paired: yes`, `Bonded: yes`, `Connected: no`. Enumeración de dispositivos con
`Bonded: yes` en la Pi: **solo** `AA:BB:CC:DD:EE:01 MiProjLAS2` (una única
entrada, sin ambigüedad). Fichero
`/var/lib/bluetooth/AA:BB:CC:DD:EE:02/AA:BB:CC:DD:EE:01/info` con sección
`[ServiceChanged]` y `CCC_LE=2`; `attributes` de 154 bytes. Es decir: la Pi
reenviaba el *Service Changed* a un peer que Android ya consideraba
`BOND_NONE`.

**Borrado.** `bluetoothctl remove AA:BB:CC:DD:EE:01` →
`[DEL] Device … MiProjLAS2`, `Device has been removed`. Verificación:
`bluetoothctl devices` ya no lista la dirección, el directorio
`/var/lib/bluetooth/AA-BB-CC-DD-EE-02/AA:BB:CC:DD:EE:01/` desaparece y la
enumeración de dispositivos vinculados de la Pi queda **vacía** (no había otro
vínculo que pudiera verse afectado).

**Alta limpia** (mismo binario `afa059c1…637d`, unidad transitoria
`hogpd-test`, `--commission --commission-window=3m`, FIFO 0600, UI «Añadir
mando» abierta **una** vez por ADB, PIN leído de `uiautomator` y entregado por
el FIFO):

```
00:31:54.909  Android BondStateMachine: 10 -> 11 (BOND_BONDING)
00:31:58.365  sspRequestCallback ... pairingVariant 3 passkey: 290153
00:32:10.023  Android BondStateMachine: 11 -> 12 (BOND_BONDED)
              StableState(): Entering Off State
00:32:10      daemon: HOGPD_PASSKEY_SUBMITTED
              HOGPD_COMMISSION_END reason=bonded bonded=true
              ATC_SUB_WRITE attr=0x0009 -> HOGPD_HOGP_SUBSCRIBED
              HOGPD_READY_FOR_KEYS
00:33:34      POST /key {"name":"right"} -> 200, keys_accepted=1
00:34:07      /state: bonded=true connected=true subscribed=true
```

**Evidencia de que la indicación ya no existe:**

- `grep -c "opcode=0x1d" daemon.log` = **0** en toda la corrida. No hubo
  ningún *Service Changed* en el aire (antes salía siempre al registrar la app
  GATT con el peer vinculado).
- Ningún `LOCAL_DISCONNECT_COMMAND` después del bond; los tres `DISCONNECTED
  reason=0x13` del log son de los intentos previos al alta, mientras el PIN
  aún no se había entregado (`HOGPD_PASSKEY_NOT_SUBMITTED`), no del ciclo
  posterior.
- El vínculo nuevo **no tiene** sección `[ServiceChanged]` en `info` y
  `attributes` solo contiene los rangos GATT (`0x2800`), sin CCC de `0x0008`:
  BlueZ no tiene nada que reenviar, así que el temporizador de 30 s de
  `att.c:timeout_cb` no se arma. Es exactamente el mecanismo previsto en §7.7.
- El enlace aguantó >2 min desde el bond en `READY_FOR_KEYS`/`subscribed=true`
  (objetivo: 60–90 s) y la tecla `right` se entregó
  (`keys_accepted=1`, `press_accepted`/`release_accepted`).

**Conclusión.** Con el CCC persistido del vínculo fantasma eliminado, el alta
es simétrica (Android en 12, Pi `Bonded: yes`), no se envía *Service Changed* y
desaparece la carrera de 30 s. Borrar el vínculo fantasma **resuelve el
problema de raíz** en este escenario; el corte de §7.7 no reaparece.

**Procedimiento de recuperación recomendado** (acción explícita del operador,
**no automática**; el daemon nunca debe borrar vínculos):

1. Confirmar el caso asimétrico: Pi `Bonded: yes` y Android en `BOND_NONE`
   (logcat `BondStateMachine`, sin `NewState: 12`).
2. Comprobar que la dirección es la del proyector y que no hay otro dispositivo
   vinculado en la Pi que pudiera confundirse (`bluetoothctl devices`,
   enumerar `Bonded: yes`).
3. `bluetoothctl remove AA:BB:CC:DD:EE:01` y verificar que el directorio
   `/var/lib/bluetooth/<adapter>/AA:BB:CC:DD:EE:01/` ya no existe.
4. Abrir una ventana de alta (`--commission`) y emparejar de nuevo desde la UI
   del proyector. Tras el bond, comprobar que `info` **no** tiene
   `[ServiceChanged]`.
5. Nunca tocar el mando original ni su vínculo: el mando está emparejado al
   proyector, no al adaptador del host.

**Observaciones que no bloquean.** Durante la ventana aparecieron
`HOGPD_ADVERTISING_FLAGS_FALLBACK reason=cannot allocate memory` y
`HOGPD_ADVERTISING_FAILED`, seguidos de `HOGPD_ADVERTISING_ON`; los enlaces se
completaron igual (Android conecta por dirección conocida). Los tres intentos
previos al PIN se cerraron a los ~29–30 s sin `0x1d` de por medio: ese corte es
del lado Android al caducar el diálogo de passkey, distinto del `timeout_cb` de
BlueZ, y no se investigó más porque no afecta al flujo con PIN entregado a
tiempo.

**Limpieza verificada.** `hogpd-test` parado (`inactive`), FIFO borrado,
`ListSSHAuthKeys` = `[]`, `dropbear` parado y `22222` cerrado,
`authorized_keys` del complemento SSH con sus **3 líneas** originales
(570 bytes, sin cambios), log en `/mnt/data/hogpd-live-20261128/run-78.log`.
Tras la prueba el vínculo nuevo queda sano (Pi `Bonded: yes` + Android 12,
conectado); el mando original, intacto. Sin `git push`.

## 7.9 Segunda prueba: reconexión limpia y reinicio real del proyector (2026-11-28 00:36–00:50)

Objetivo doble, autorizado por el operador: (a) confirmar una tecla más tras una
reconexión **sin repetir el alta** y (b) medir si el vínculo sobrevive a un
**reinicio real** del proyector (apagado/encendido por los scripts de HA, no un
simple corte de Bluetooth). Binario `afa059c1…637d`, unidad transitoria
`hogpd-test` **sin** `--commission`.

**Punto de partida.** `bluetoothctl info AA:BB:CC:DD:EE:01` → `Bonded: yes`,
`LE.Bonded: yes`, `Connected: yes` (enlace heredado de la sesión de alta),
`info` con **0** coincidencias de `ServiceChanged`. Daemon arrancado a las
23:36:29Z: `HOGPD_GATT_REGISTERED root=/hogpd nodes=7`,
`HOGPD_API_READY`, y `/state` en 23:36:35Z:
`bonded=true, connected=true, subscribed=false, blocked="not_subscribed"`.

**Resultado (a): no hubo segunda tecla; el enlace no se reabre solo.**

- El enlace que veía BlueZ era el resto de la sesión de alta: Android no abrió
  una conexión GATT nueva contra la aplicación recién registrada, así que
  `subscribed` siguió en `false` y `POST /key {"name":"right"}` respondió
  **HTTP 409** `{"error":"not_ready","ok":false,"reason":"not_subscribed"}`.
- Se hizo **un** reset de enlace no destructivo (`bluetoothctl disconnect`,
  23:37:24Z, bond intacto) para forzar rediscovery. Durante 90 s Android no
  reinició la conexión: `connected=false`, `advertising=true`,
  `blocked="link_not_tracked"`.
- `bluetoothctl connect` desde la Pi falla con
  `org.bluez.Error.Failed le-connection-abort-by-local`: en BLE solo el
  *central* (Android) puede iniciar la conexión; el periférico no puede
  conectar al host. No es un fallo de bond.
- **`LOCAL_DISCONNECT_COMMAND`: exactamente 1** en toda la corrida, a las
  23:37:24Z y provocado por ese `bluetoothctl disconnect` manual
  (`MGMT_DISCONNECT cookie=0x00000001` → `LOCAL_DISCONNECT_COMMAND reason=0x13`
  → `DISCONNECTED reason=0x16`). Ninguno espontáneo del daemon.

**Resultado (b): el bond de la Pi sobrevive; el de Android no.**

Secuencia real: `script.proyector_apagar` (23:42:31Z, `switch.proyector` a
`off`, ADB 5555 cerrado y `adb connect` con timeout) → espera ~25 s →
`script.proyector_encender_ble` (`hassio.app_start
local_xiaomi_ble_wake_trial`) → Android arranca (ADB 5555 abierto,
`media_player` `idle`, fuente `com.xiaomi.mitv.tvplayer`, 23:44:23Z).

- La Pi conserva el vínculo: `bonded=true` ya en 23:43:23Z y
  `Bonded: yes`/`LE.Bonded: yes` al terminar. El reinicio **no** borra el bond
  del lado Pi.
- Android **sí** lo pierde. `logcat -s BondStateMachine` muestra, cada ~7 s,
  `createBond BondState is:10` (BOND_NONE) seguido de
  `bondStateChangeCallback: Status: 11|12 … newState: 0`: vuelve a quedar en
  `BOND_NONE`. Es decir, tras el ciclo real de alimentación Android ya no tiene
  el bond y su HID host intenta emparejar de cero en bucle (el anuncio del
  daemon lo dispara), sin ventana de alta que lo acepte.
- Consecuencia en el aire: bucle `CONNECTED` → `DISCONNECTED reason=0x13` en
  ~0,1 s (y algún `reason=0x3e`, fallo de establecimiento), cada ~7 s.
  `subscribed` nunca pasa a `true`, `keys_accepted=0`, `generation` sube en cada
  reintento. `POST /key` sigue devolviendo **409 `not_subscribed`**. No se
  forzó nada: ni alta, ni borrado de bond, ni UI por ADB.
- **El vínculo no es simétrico tras un reinicio real**: Pi `Bonded: yes` +
  Android `BOND_NONE`. El daemon persistente **no** sobrevive por sí solo a un
  reinicio del proyector; hace falta una nueva alta con consentimiento del
  operador (procedimiento de §7.8, que empieza borrando el vínculo de la Pi).

**Matiz importante a §7.8: la ausencia de `[ServiceChanged]` no es duradera.**

- En el arranque del daemon, con el enlace heredado aún arriba, el log registra
  **2** indicaciones `opcode=0x1d attr=0x0008` (23:36:29Z), las primeras de
  toda la serie: el `RegisterApplication` nuevo cambia la base GATT y BlueZ
  envía *Service Changed* al cliente ya conectado. Android se suscribe a
  Service Changed en **cada** conexión GATT (es obligatorio en su cliente), así
  que el CCC vuelve a persistirse: a las 00:48 el `info` pasó de 799 a **828
  bytes** con `[ServiceChanged] CCC_LE=2`.
- Por tanto, borrar el vínculo fantasma de §7.8 elimina el CCC *heredado* y
  evitó el corte en aquella prueba, pero cualquier conexión GATT posterior de
  Android vuelve a crear ese CCC. El corte de 30 s de §7.7 sigue siendo posible
  en la siguiente conexión que llegue a suscribirse; en esta corrida no se
  observó porque los enlaces se cerraban en ~0,1 s por el bucle de
  emparejamiento, no por el temporizador ATT.

**Limpieza verificada.** `hogpd-test` parado (`inactive`), log de la corrida en
`/mnt/data/hogpd-live-20261128/run-79.log` (219 líneas), `ListSSHAuthKeys` =
`[]`, `dropbear` parado y `22222` cerrado, `authorized_keys` del complemento
SSH con sus **3 líneas** originales (570 bytes, sha256 `ffb9480d…ccf3`), bond
Pi↔Xiaomi mantenido (`Bonded: yes`; no se borró), mando original intacto (no
hay vínculo BREDR suyo en la Pi y no se tocó). Proyector y amplificador quedaron
apagados por los scripts de HA. Sin `git push`.

**Cierre de la investigación (segunda ronda, misma noche).** Se repitió el
encendido por BLE para comprobar si el bucle era un artefacto del daemon: con
`hogpd-test` **parado** y el proyector recién arrancado (ADB 5555 abierto), la Pi
seguía con `Bonded: yes` y `info` con `[ServiceChanged] CCC_LE=2`; no se abrió
ninguna alta ni se tocó el bond. La causa raíz queda fijada como **pérdida del
vínculo en el lado Android en cada reinicio real** (`BondState` vuelve a 10/
`BOND_NONE` y `createBond` falla en bucle): no es un fallo del daemon ni del
estado del advertising, y **no se puede corregir desde el daemon sin repetir el
emparejamiento**, que requiere autorización explícita del operador y ventana
`--commission`. No se implementó ningún cambio especulativo.

## 7.10 Versión provisional 0.2.0: observabilidad SMP, backoff y `/quiet` (2026-11-28, sin hardware)

**Estado: implementado y verificado solo en local. NADA de esta sección se ha
probado contra el proyector, el host HAOS ni la Pi; es una versión provisional
pendiente de validación en campo (ver E1–E7 al final).** No se abrió SSH, ADB ni
ninguna conexión al host en esta ronda; todo el trabajo es código en el Mac.

Origen: revisión de Codex sobre el estado de §7.9. Se implementaron solo las
propuestas que no exigen hardware.

### 7.10.1 Split por build tags (habilitar `go test -race` en macOS)

Todo el código Linux-only (`AF_BLUETOOTH`, `SockaddrHCI`, `SYS_IOCTL`,
`main()`, `managementSocket`, `request`, `observeLink`, `liveLEHandle`,
`advertise`) vive ahora en `hci_linux.go` con `//go:build linux`.
`hci_stub.go` (`//go:build !linux`) mantiene las mismas firmas
(`managementSocket`, `request`, `observeLink`) devolviendo `HCI MGMT no
disponible fuera de Linux`, y un `main()` que sale con
`HOGPD_UNSUPPORTED_PLATFORM`. `main_pair_power.go` conserva solo el código
D-Bus portable (agente de alta, `peerPath`, ventanas de teclas, `pnpValue`).

Consecuencia: `go test -race ./...` cubre **todo** el paquete en darwin,
incluidos `daemon.mu`, `linkObserver`, el `atomic.Bool` de `arrowReport`, el
bucle de anuncio y `passkeyPending`. El binario de producción sigue siendo
Linux/ARM64 y el stub no se compila en ese target.

### 7.10.2 Observabilidad SMP (S5)

- El observador HCI reconoce el CID fijo **6 (SMP)** además del 4 (ATT). Solo
  cuentan los paquetes **recibidos** (`kind 5` = RX) del handle observado;
  los fragmentos de continuación (PB=01) y otros handles se ignoran. Se
  cuentan `0x01` (Pairing Request) y `0x05` (Pairing Failed). De la carga útil
  solo se registran los parámetros públicos de negociación, nunca material de
  clave: `SMP direction=RX handle=… opcode=0x01 PAIRING_REQUEST
  io_cap=… oob=… auth_req=0x… bonding=… mitm=… sc=… key_size=…` y
  `SMP direction=RX handle=… opcode=0x05 PAIRING_FAILED reason=0x…`. Un PDU
  truncado no añade campos en vez de inventarlos.
- `/state` añade `smp_failures` (acumulado desde el arranque, nunca se
  reinicia) y `peer_rebond_suspected` (bool): `true` si hay **≥2** eventos
  Pairing Request/Failed en los **últimos 60 s** y no ha habido `StartNotify`
  desde entonces. Un `StartNotify` limpia la ventana (el peer superó el
  emparejamiento), no los contadores. Esto describe exactamente el patrón de
  §7.9 (`createBond` en bucle, `subscribed` siempre `false`).
- Los eventos SMP observados **no** modifican `tracked`, `generation` ni la
  puerta de emisión (hay test explícito de que el snapshot no cambia).

### 7.10.3 Backoff de anuncio tras tormenta de reconexión

Si los **últimos 3** enlaces completados duraron **< 2 s** cada uno, el daemon
deja de anunciar durante **30 s** desde el último cierre. Un solo enlace
≥ 2 s descarta el patrón. Mitiga el storm de §7.9 y los
`ADVERTISING_FAILED`/`FLAGS_FALLBACK` intermitentes de §7.8 sin tocar el
enlace, el bond ni la suscripción. `wantAdvertising()` sigue siendo la única
política: el backoff solo la veta temporalmente.

### 7.10.4 Ventana de silencio `POST /quiet` (S1, mitigación de H3)

Endpoint loopback nuevo con el mismo filtro que `/key` (POST, JSON, token si
`HOGPD_TOKEN`, ≤ 512 B, sin campos extra). Acepta cuerpo vacío, `{}` o
`{"seconds":N}` con `1 ≤ N ≤ 600` (90 por defecto) y responde
`{"ok":true,"quiet_seconds":N}`. Efecto: solo aplaza el anuncio hasta el final
de la ventana (aditivo: una petición corta no acorta una larga). **Nunca**
desconecta, desuscribe ni toca bonds; con un enlace activo no cambia nada.
`/state` publica `quiet_seconds` mientras queda ventana.

Uso previsto desde HA: llamar a `/quiet` justo después de iniciar el encendido
del proyector, para que Android termine de arrancar sus servicios Bluetooth
antes de que la Pi empiece a anunciarse.

### 7.10.5 Versión

`daemonVersion` pasa de `0.1.0-offline` a **`0.2.0`**: refleja que hay
despliegue y pruebas en vivo documentadas (§7.1–§7.9) y, a la vez, que este
código nuevo es provisional. Se eligió una versión semver limpia (`0.2.0`) y no
`0.2.0-field-tested` porque el `version` del add-on de HA (§7.11) debe ser una
versión válida y coincidir con esta constante.

### 7.10.6 Verificación offline ejecutada (macOS, sin hardware)

```
gofmt -l .                                   -> vacío
go vet ./...                                 -> limpio (darwin)
go test -race ./...                          -> ok, 59 pruebas de nivel superior
                                                (109 incluyendo subtests; 3 son
                                                de §7.11)
GOOS=linux GOARCH=arm64 go vet ./...         -> limpio
GOOS=linux GOARCH=arm64 go test -c -o /tmp/daemon-tests-arm64 .  -> compila
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false \
  -o .build/hogp-local-pair .                -> ELF64 aarch64, estático
git diff --check                             -> limpio
```

Binario de producción de esta ronda (provisional, **no desplegado**): ELF64
aarch64 estático, 11 016 255 bytes, SHA-256
`33405266703cbd988657977ef9d6feba2180ecb0a3899a8f99fc71aaf46a4b83`. Es el
mismo binario que empaqueta el esqueleto de add-on de §7.11 (`cmp` idéntico).

Tests nuevos, todos sin hardware:

- `TestSMPCountersFromSyntheticFrames`: tramas HCI sintéticas (CID 6) para
  Pairing Request/Failed, respuesta no contada, TX no contado, otro handle,
  fragmento de continuación y observador sin enlace.
- `TestPeerRebondSuspectedNeedsTwoRecentEvents`: ventana de 60 s con reloj
  inyectado, limpieza por `StartNotify` y caducidad de eventos.
- `TestAdvertisingBacksOffAfterReconnectStorm`: duraciones simuladas (2 cortos
  no bastan, 3 sí, expira a los 30 s, un enlace largo descarta el patrón).
- `TestQuietRoute`: default, `1..600`, token, content-type, cuerpo grande,
  trailing data y que un rechazo no aplica la ventana.
- `TestQuietWindowVetoesAdvertisingOnly`: el silencio veta el anuncio y no
  toca `tracked`.
- `TestStateExposesSMPObservability`: los campos nuevos están en el JSON y la
  sospecha se limpia al suscribirse.

### 7.10.7 Límites y dudas explícitas (no resueltas sin hardware)

- El conteo SMP depende de que el monitor HCI reciba los paquetes RX del
  handle observado; si el monitor muere, `monitor_ok=false` lo delata y la
  puerta ya falla en cerrado.
- `peer_rebond_suspected` es **información**, no bloquea nada: no cambia la
  política de anuncio (a propósito, para no ampliar el alcance sin campo).
- El backoff asume que los eventos `CONNECTED`/`DISCONNECTED` llegan; un enlace
  preexistente al arrancar no inicia la cuenta de duración (no fue un fallo de
  reconexión).
- `/quiet` antes de que el daemon escuche no tiene efecto (HA debe reintentar o
  llamarlo tras comprobar `/state`).
- No se ha medido si 60 s / 2 s / 3 enlaces / 30 s son los umbrales correctos
  para este Android; son los valores propuestos por Codex y quedan a la espera
  de E3/E4.

### 7.10.8 Pendiente para mañana (hardware)

Siete pruebas de campo, alineadas con la lista E1–E7 de Codex:

- **E1** — Dentro del contenedor del add-on (§7.11), `--check-host` debe
  imprimir `HOST_MGMT_OK` antes de dar por bueno el Camino A.
- **E2** — Con el bucle de §7.9 reproducido, `/state` debe mostrar
  `smp_failures > 0` y `peer_rebond_suspected=true`.
- **E3** — Tres reconexiones < 2 s deben dejar `advertising=false` durante
  ~30 s (comprobar timestamps del log y `/state`).
- **E4** — `POST /quiet` con 90 s antes del encendido: sin `ADVERTISING_ON`
  durante la ventana y sin cambios en `bonded`/`generation`.
- **E5** — Confirmar que la asimetría del bond tras reinicio real sigue
  igual (estos cambios no la arreglan).
- **E6** — Regresión de teclas tras un alta con `--commission`.
- **E7** — Add-on instalado a mano, HA alcanza `127.0.0.1:8765` con
  `host_network: true` y el arranque del add-on no rompe el bond.

#### Matriz de seguimiento de `4ef345d`

| Pendiente | Estado | Evidencia o siguiente paso |
|---|---|---|
| Split Linux/macOS | Implementado en main | `hci_linux.go` y `hci_stub.go`; suite portable con race y build cruzado ARM64. |
| Contador SMP y `peer_rebond_suspected` (S5) | Implementado en main | `link_metadata.go`, `daemon_runtime.go` y `daemon_observability_test.go`. En campo, E2. |
| Backoff de anuncio | Implementado en main | `daemon_monitor.go` y pruebas sintéticas de `daemon_observability_test.go`. En campo, E3. |
| `POST /quiet` (S1) | Implementado en main | `daemon_api.go`, `daemon_api_test.go` y `daemon_observability_test.go`. En campo, E4. |
| Add-on base (Camino A) | Implementado en main | `config.yaml`, `Dockerfile`, `run.sh` y pruebas en `addon_test.go`. Imagen y arranque requieren campo. |
| `pairing_method` | Implementado en main, versión 0.2.3 | `passkey` es el valor predeterminado y `justworks` exige selección explícita y ventana de alta. Pruebas en `daemon_commission_test.go` y `addon_test.go`. |
| Propuesta 2, configuración de HA Core | Implementado offline | §8 exige una ventana activa con retirada confirmada por MGMT. Pruebas en `daemon_api_test.go` y `test_ha_quiet_example.py`. E4 conserva la validación del anuncio real. |
| Propuesta 2, integración con el encendido real | Requiere campo y decisión | E7 para verificar acceso desde Core y E4 para comprobar el silencio. Después, elegir la secuencia de encendido existente donde insertar el paso y confirmar el tratamiento de fallos. |
| S2 | No implementado, requiere especificación y decisión | Las fuentes agrupan S2/S3/S4. No asignan una operación concreta a S2. |
| S3 | No implementado, requiere especificación y decisión | Las fuentes no identifican qué fallo activa S3 ni su alcance. |
| S4 | No implementado, requiere especificación y decisión | Las fuentes no especifican qué política de emparejamiento corresponde a S4. |
| E1–E7 | Requiere campo | Las siete pruebas anteriores quedan pendientes de un ensayo autorizado. |

`ee35a9d` identifica la **Propuesta 2** como integración real de HA más allá del
add-on base. §7.10.4 aporta la coordinación con `/quiet` y §8 pide comprobar el
transporte y tratar fallos de la API. El commit `977f6a5` aporta el empaquetado
del Camino A. El historial y la nota de Obsidian «Xiaomi MiProjLAS2 - daemon
persistente y alta BLE», consultada en lectura, solo describen S2/S3/S4 en
conjunto como re-alta acotada, recuperación automática y cambios de
emparejamiento. `f8743e5` documenta el bloqueo tras cambio de propietario de
BlueZ o caída del monitor, pero no lo asigna a un número de propuesta.
El siguiente paso es recuperar la propuesta original o acordar, por escrito,
el disparador, alcance, consentimiento y condición de parada de cada medida.
La pérdida del bond descrita en §7.9 y el ciclo de BlueZ requieren evidencia de
campo antes de decidir una recuperación.

## 7.11 Add-on de HA (`addon-hogpd/`, Camino A)

El empaquetado está en main. El historial de §7.10 y la nota externa reflejan
el esqueleto 0.2.0. A partir de `4ef345d`, el add-on está en 0.2.3 y su
instalación, arranque y comportamiento en HAOS siguen pendientes de validación.

### 7.11.1 Contenido en 0.2.3

- `config.yaml` declara `aarch64`, `init: false` (s6 como PID 1),
  `host_network: true`, `host_dbus: true` y `full_access: true`. Las opciones
  incluyen `peer`, `api`, `token`, `commission: false`,
  `commission_window: 5` y `pairing_method: passkey`.
- El `Dockerfile` usa un builder Go que obtiene `REPO_REF` y comprueba
  `BUILD_VERSION`. La etapa final instala el binario y los scripts de s6.
  `build.sh` queda como atajo de desarrollo.
- `run.sh` pasa `--mode daemon --ha-addon` y añade opciones de emparejamiento
  solo con alta explícita. Durante el alta por PIN, `POST /commission/pin`
  entrega los seis dígitos cuando el agente los solicita.
- [README del add-on](../addon-hogpd/README.md) describe las opciones y enlaza
  el ejemplo para HA Core.

### 7.11.2 Verificación offline

`addon_test.go` comprueba el contrato de empaquetado, versión y opciones de
alta. La compilación cruzada verifica el binario Linux/ARM64. El build de la
imagen, el arranque con s6 y los sockets y permisos en HAOS requieren campo.

### 7.11.3 Paso 0 (E1)

En un ensayo autorizado, dentro del contenedor del add-on:

```sh
docker exec addon_local_hogpd /usr/bin/hogpd --mode daemon --ha-addon --check-host
# Debe imprimir HOST_MGMT_OK
```

El sondeo abre y cierra el socket HCI MGMT. Si falla, revisar el error y los
permisos antes de seguir con E2–E7.

### 7.11.4 Riesgos y dudas explícitas

La compatibilidad de la imagen base con el host y el acceso concedido por
`full_access` y `host_dbus` requieren revisión en HAOS. El builder necesita
red saliente para GitHub y las dependencias Go. La pérdida del bond al
reiniciar el proyector sigue descrita en §7.9.

## 8. Integración HA

[El ejemplo de configuración para HA Core](../addon-hogpd/ha-quiet.example.yaml)
declara `GET /state`, `POST /quiet` y `script.hogpd_prepare_start`. La guía de
[configuración del add-on](../addon-hogpd/README.md#configuración-de-ha-core-para-quiet)
explica cómo insertar ese paso en la secuencia existente. El ejemplo pide
90 s, comprueba la respuesta y consulta una vez el estado tras dar al bucle
de anuncio dos segundos para aplicar el cambio. Solo continúa con una ventana
activa, `advertising: false` y `quiet_mgmt_withdrawal: confirmed`. El campo
de `GET /state` distingue `inactive` (sin ventana), `pending` (sin retirada
confirmada), `failed` (error de retirada) y `confirmed` (MGMT completó con
éxito la retirada de la instancia del daemon durante la ventana). Si el
anuncio ya figuraba apagado al empezar la ventana, el estado queda en
`pending`. La extensión de una ventana activa conserva su resultado.
Un campo ausente, por ejemplo al usar el daemon anterior, detiene el script.

E7 debe comprobar `GET /state` desde **HA Core**. El add-on comparte la red
del host y el daemon solo acepta un bind loopback. Si Core no alcanza ese
loopback, el transporte sigue pendiente de decisión. E4 debe comprobar
el anuncio real y contrastarlo con el log. `confirmed` representa una
confirmación del plano de control MGMT para esa instancia. El estado local
`advertising: false` puede aparecer incluso tras
`HOGPD_ADVERTISING_OFF_FAILED`.
El control de teclas desde HA y su tratamiento de 409/503 siguen pendientes
de una secuencia concreta y de la prueba E6.

## 9. Verificación de este entregable

Ejecutada en macOS (portable) y compilación cruzada Linux/ARM64; pruebas de
hardware separadas:

- `go test -race` de la suite portable + commissioning: 32 tests, PASS,
  incluidos anuncio sin bond, rechazo de métodos ciegos, FIFO de PIN y
  `refresh` con D-Bus inyectado.
- `GOOS=linux GOARCH=arm64 go vet ./...`: limpio.
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false`:
  OK; binario ELF64 aarch64, SHA-256
  `472a82a4bcb324ddfb4573b4a821dee5bebafa629ad134dad07ef96f20320146`.
- `gofmt` limpio.
- Hardware: alta confirmada con PIN, suscripción HOGP observada, vínculo
  Android conservado; reconexión autónoma **no demostrada**. El fingerprint
  `e3b0c44298fc1c14` es el hash de entrada vacía: **no prueba** estabilidad de
  layout.

### 9.1 Verificación 2026-11-27 (noche, corrección del bucle SMP)

- `gofmt -l .`: limpio.
- `GOOS=linux GOARCH=arm64 go vet ./...`: limpio.
- `GOOS=linux GOARCH=arm64 go test -c -o /tmp/daemon-tests-arm64 .`: compila.
- Suite portable en macOS con `-race` (11 fuentes + 7 ficheros de prueba,
  incluida `daemon_commission_test.go`): `ok`, 2.17 s. Cubre los casos nuevos:
  bond preexistente no cierra la ventana, bond de esta ventana sí, espera de
  passkey acotada por el plazo, ventana caducada rechazada y `Cancel`.
- `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false`:
  OK; ELF64 aarch64, 11 012 778 bytes, SHA-256
  `afa059c12e5dc3c61fa5b79174c72cac53236531c9d7787058129db25843637d`.
- No se ejecutó nada contra hardware en esta ronda: el ADB se usó solo para
  lectura (`dumpsys`, `logcat`) y el daemon no se relanzó.
