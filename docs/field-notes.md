# Bitácora técnica — Xiaomi MiProjLAS2 y Raspberry Pi 5

## Alcance y banco de pruebas

MiProjLAS2 (`batman`), Android 6.0.1; Raspberry Pi 5 con HAOS, BlueZ y adaptador `hci0`. Se prueba un **segundo mando** con la dirección propia de la Pi, no una clonación ni una sustitución del mando físico. El encendido BLE desde HA, el apagado ADB y el control HOGP son tres rutas distintas. Las pruebas de este repositorio solo cubren HOGP; no cambian los scripts de HA, la alimentación ni el mando original. Los horarios de abajo se muestran en CET; los de HCI y Android vienen de relojes distintos. No atribuir causalidad a su orden cuando la diferencia es de milisegundos.

## Qué permitió llegar al alta

- El menú Bluetooth estándar no mostró el teclado BLE genérico en los ensayos realizados. Esto no demuestra que filtre todos los teclados. La prueba útil fue **Añadir mando** en el asistente de Xiaomi.
- El asistente clasificó el anuncio como mando Xiaomi, pero en algunas ventanas no lo vio o el RSSI quedó fuera del criterio de proximidad. El análisis de `MiTVSettings2.apk` encontró una comparación `TxPower anunciado − RSSI ≤ 54`. En una ventana conectable a 40 ms, el Xiaomi midió −39 dBm y pasó el filtro. Eso no demuestra por sí solo el vínculo.
- Se usó anuncio primario conectable a 40 ms con respuesta de escaneo separada por MGMT (`0x0054` / `0x0055`); BlueZ sirvió GATT por D-Bus. El complemento SSH pudo consultar D-Bus, pero en el banco probado los sockets HCI raw/monitor/MGMT devolvían `EAFNOSUPPORT`. El mismo camino sí funcionó desde el host HAOS con PID 1 `systemd`. Reiniciar Bluetooth en el complemento no cambió esa diferencia.
- El agente `KeyboardDisplay` recibe `RequestPasskey` solo para el peer configurado y espera la entrada local. La negociación fue autenticada. No se recuperaron, reutilizaron ni exportaron las claves del mando físico. `BOND_BONDED` y `HOGP_SUBSCRIBED` son hitos distintos; ninguno prueba que una tecla llegue.
- A las 11:26 se observó pérdida unilateral tras una orden de desconexión de la Pi: Android pasó `12 → 10`; BlueZ siguió vinculado. A las 11:30 se verificaron alta y suscripción en otra ventana, sin enviar teclas. Las variantes solo D-Bus no reprodujeron esa conexión y suscripción.

## Flecha derecha recibida — 27/11/2026, 13:46–13:47

1. En el primer ensayo de la tarde no se completó el alta, así que el emisor no envió nada.
2. En el siguiente hubo vínculo y suscripción, pero la consulta del inventario BlueZ falló: el mapa con nombre usado para exportar GATT no coincide con el tipo exacto que `godbus` decodifica de `a{oa{sa{sv}}}`. Una consulta independiente a BlueZ reprodujo el error y confirmó la lectura con el tipo correcto (`bluezObjects`).
3. Con el binario de laboratorio corregido, a las **13:47:03.146** Android pasó `11 → 12`; BlueZ registró `HOGP_SUBSCRIBED`. Tras verificar que el Xiaomi era el único dispositivo conectado y seguía vinculado, la Pi emitió una flecha derecha y su liberación. `getevent -lt` en Android registró `EV_KEY KEY_RIGHT DOWN` y `UP` en la ventana de emisión. ADB observó: no inyectó ningún evento. Se confirma entrada en Android, no un cambio visible de foco ni la ejecución desde HA.
4. A las 13:47:36.130 Android registró desconexión y a las 13:47:36.772 pasó `12 → 10`. BlueZ conservó el vínculo, pero ya no la conexión. No hubo una orden de desconexión en el lanzador de ese ensayo. Ese ensayo no tenía la sonda HCI necesaria para atribuir el primer cierre a un extremo.

El mapa experimental declara un informe de teclado (ID 1, referencia `0x2908`) y una colección separada de consumo. Se notifican ocho bytes en `0x2A4D`: la flecha derecha usa el HID usage `0x4F`, luego ocho ceros para soltar. No se antepone el ID de informe en la notificación: se identifica por el descriptor. El mando físico presentaba varios informes; la prueba positiva de una flecha no demuestra equivalencia completa.

## Sonda sin teclas — 27/11/2026, 13:57–13:58

Mismo esquema GATT y anuncio conectable en una variante de laboratorio que no envía informes de entrada. No se ordenó desconectar. Se correlacionó `hci0` de la Pi con un conjunto reducido de eventos Android. La sonda solo emite metadatos del enlace del proyector; no serializa paquetes ni datos de autenticación.

| Hora aprox. | Fuente | Hecho |
|---|---|---|
| 13:57:26.435 | Android | Inicio del alta (`10 → 11`). |
| 13:57:30.107 | Pi/HCI | Enlace del Xiaomi observado. |
| 13:57:53.034 | Android | `BOND_BONDED` (`11 → 12`). |
| 13:57:53.846 | Pi/GATT | El Xiaomi leyó la característica PnP ID (`0x2A50`); BlueZ registró también la suscripción HOGP. |
| 13:57:53.847 / .881 | Android | `pid/vid not ready by now`; `hid_info_callback` informó `pid=0x0, vid=0x0`. El mismo callback del mando físico sí informó `pid=0x32b8, vid=0x2717`. |
| 13:58:25.180 / .241 | Pi/HCI | El **host de la Pi** emitió el comando HCI Disconnect con motivo `0x13`. El controlador local reportó cierre `0x16` (terminado por el host local). |
| 13:58:25.833 / .991 | Pi/HCI | Reconexión breve, seguida de cierre `0x13` (terminación remota desde la perspectiva de la Pi), sin otro comando local de desconexión en la captura. |
| alrededor de 13:58:25.96 | Android | Retiró el vínculo y emitió `12 → 10`. La Pi conservó el suyo al terminar. |

El primer cierre empezó unos **31,3 s después de la lectura PnP**. Por tanto, el problema no se explica por «el Xiaomi nunca leyó PnP» ni por el envío de la flecha. La captura atribuye al host de la Pi el primer comando de cierre, pero **no identifica qué componente lo pidió o por qué**. El análisis estático de `Bluetooth.apk` encontró rutas de `removeBond()` en el servicio Xiaomi, incluida una del escáner para un dispositivo ya vinculado; eso no establece qué rama se ejecutó. Tampoco demuestra que el callback HID con IDs a cero causara el cierre. La prueba terminó con Bluetooth activo, no emparejable, sin anuncios activos y con la autorización SSH temporal retirada y su puerto cerrado.

## Cómo interpretar el próximo ensayo

- `PI_PAIRED_PEER` lee el vínculo **local de la Pi**, incluso si el Xiaomi lo olvidó. `BLUEZ_BASELINE_OK` comprueba estado del adaptador, no la persistencia. Un exit 0 indica que terminó el flujo, no que la flecha llegó ni que la pareja persistió.
- `PNP_READ` prueba que el peer configurado pidió `0x2A50`; no prueba que Android trasladó esos valores a su dispositivo HID. `HOGP_SUBSCRIBED` es una señal agregada de BlueZ y no identifica al suscriptor; por eso la flecha exige adicionalmente vínculo y destinatario único. No probar con clientes BLE ajenos conectados.
- `LOCAL_DISCONNECT_COMMAND` correlacionado con un cierre `0x16` permite atribuir la orden al host local, no a un proceso. Para identificarlo, correlacionar eventos del servicio BlueZ y gestión del kernel en la Pi con el monitor y Android, en una ventana sin teclas. Empezar el monitor antes del enlace; filtrar y no guardar volcados crudos de Bluetooth o `logcat` completo. La ausencia de una línea no prueba ausencia de actividad, especialmente tras un cambio de dirección o si el enlace era anterior al monitor.
- Si se repite la divergencia PnP/HID, comparar descubrimiento y registro HID con el mando físico **sin leer su vínculo ni modificarlo**, una diferencia GATT por ensayo. Mantener ADB solo como observador de la entrada y no usar `input keyevent` como evidencia de BLE.
- Después, verificar que el vínculo persiste en **ambos** extremos y que el Xiaomi se reconecta y se suscribe sin PIN nuevo. Solo con esa evidencia tiene sentido exponer una acción a HA y probar Power por separado. Mantener el apagado ADB; no cortar la alimentación.

## Verificación del paquete reproducible

En el Mac pasaron las pruebas del gate, los dos informes HID y el parser HCI con tramas sintéticas; se compiló el binario Linux ARM64 y el ejecutable de pruebas Linux, se ejecutó `go vet` para ese destino y se compiló el diálogo Swift. Pasaron la validación Python y `--check-config` en los tres modos. Una prueba de shell con `bluetoothctl` simulado verificó rechazo antes de cambiar el adaptador en el entorno equivocado, salida sin alterar el vínculo en `pair`, y retirada del binario y de `Pairable` tanto tras una ventana normal como tras un fallo simulado.

Los resultados físicos anteriores corresponden a los binarios de laboratorio. La versión unificada del repositorio no se volvió a ejecutar físicamente; no se volvió a emparejar el proyector para este respaldo. No se publican APK, capturas, registros brutos, direcciones locales, claves ni valores de autenticación.
