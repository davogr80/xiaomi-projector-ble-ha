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
```

`GET /state`:

```json
{"version":"0.1.0-offline","bonded":true,"connected":true,"subscribed":true,
 "advertising":false,"gatt_registered":true,"generation":7,"monitor_ok":true,
 "blocked":"","layout_fingerprint":"…","last_key":"right",
 "last_key_at":"2026-11-27T…Z","keys_accepted":1,"keys_rejected":0,
 "power_available":false}
```

`POST /key` acepta exactamente `{"name":"…"}` con
`right|left|down|up|select|volume_up|volume_down|menu`. Campos extra, otro
método, otro content-type o cuerpo > 512 bytes se rechazan.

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

# Pruebas portables (macOS/Linux; no tocan Bluetooth)
go test -race gatt_layout.go advertising.go daemon_state.go daemon_keys.go \
  daemon_api.go gatt_layout_test.go advertising_test.go daemon_state_test.go \
  daemon_api_test.go

# Verificación cruzada
GOOS=linux GOARCH=arm64 go vet ./...
GOOS=linux GOARCH=arm64 go test -c -o /tmp/daemon-tests-arm64 \
  gatt_layout.go advertising.go daemon_state.go daemon_keys.go daemon_api.go \
  gatt_layout_test.go advertising_test.go daemon_state_test.go daemon_api_test.go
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

## 8. Integración HA: fase separada

No está lista ni demostrada. La API escucha en loopback **del host**; el
contenedor de HA puede no compartir esa red. Antes de afirmar nada hay que
medir el transporte:

- ¿HA Core usa red de host en este HAOS? Comprobar desde el contenedor:
  `curl -sS http://127.0.0.1:8765/state`.
- Si no llega: socket UNIX + pequeño puente, o publicar en la interfaz LAN con
  firewall y token (no implementado).
- Solo entonces, un `rest_command`/script de HA que llame a `/key` y trate
  409/503 como fallo visible, sin reintentos ciegos.

El encendido BLE existente y el apagado por ADB se mantienen intactos.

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
