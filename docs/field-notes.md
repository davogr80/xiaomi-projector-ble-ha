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

## Ensayo ATT después de una nueva alta — 27/11/2026

- Las primeras repeticiones activaron `RequestPasskey` pero no recibieron entrada válida en la ventana; Android pasó `10 → 11 → 10`. No fueron pérdidas de un vínculo completado.
- Tras un alta válida y sin enviar teclas se vieron `BOND_BONDED`, lectura PnP y suscripción HOGP. Android volvió a notificar VID/PID iguales a cero. No se observó un cierre HCI ni una orden MGMT de desconexión durante el ensayo, por lo que esos identificadores a cero no bastan para explicar la pérdida.
- Con metadatos ATT del peer y el mismo reloj de la Pi: indicación TX `0x1D`, confirmación RX `0x1E` **29,954 s** después. [BlueZ 5.86 espera 30 s antes de cerrar el socket por una operación pendiente](https://github.com/bluez/bluez/blob/5.86/src/shared/att.c#L474-L509). La proximidad al límite apoya la hipótesis de un timeout intermitente; no demuestra que causara el cierre anterior. No se guardó ni la característica concreta ni el contenido. Se observó otra indicación al cerrar el servidor GATT; su confirmación quedó fuera de la captura.
- Ambos conservaron el vínculo y BlueZ seguía conectado más de dos minutos después del alta y en una lectura aproximadamente una hora después. Android no listaba a la Pi como cliente GATT en la lectura tardía. Esto no prueba continuidad ni reconexión HOGP; vínculo, enlace BLE y suscripción son tres hechos distintos.
- La sonda ahora muestra solo dirección/opcode en ATT fijo y orden MGMT del peer, además de conexión y cierre. Ignora contenido ATT, notificaciones de tecla, SMP y tráfico de otros peers. Las pruebas sintéticas cubren filtrado y tamaños. No captura todos los canales ni atribuye al proceso que emitió el comando de gestión.

[La guía oficial de Xiaomi](https://www.mi.com/global/support/article/KA-13048/) describe alta del mando físico por proximidad y combinación de botones, sin entrada manual de PIN. La traza del mando físico fue una reconexión, no permite identificar su método de alta. *Just Works* es una explicación estándar posible, no demostrada para ese mando. La Pi sí observó `KeyboardDisplay`, `OOB=0` y `RequestPasskey` en su propia alta. No hay evidencia de que el proyector reenvíe su PIN al mando original. El mando físico no se borró ni se modificó para investigarlo.

## Intento del ciclo de reposo y despertar por BLE

**Resultado: no se envió Power, no se inició la espera y no se llamó al encendido**. El proyector estaba `Awake` y con pantalla `ON`, y ambos extremos conservaban el vínculo. BlueZ veía la conexión LE, pero Android no mostraba la Pi como cliente GATT. Se registró el servicio experimental y el host aceptó el anuncio MGMT; en la ventana de 65 s no apareció `HOGP_SUBSCRIBED`. El ensayo terminó en `POWER_NOT_SENT_NO_ELIGIBLE_SUBSCRIPTION`. No equivale a que Android haya recibido o rechazado Power: no llegó a emitirse. No se abrió el asistente, no se habilitó `Pairable`, no se forzó desconectar ni se pidió un PIN.

Al finalizar y en una lectura independiente el Xiaomi seguía despierto y con pantalla encendida. Android conservaba ambos vínculos y BlueZ `LE.Bonded: yes`, `LE.Connected: yes`; el registro GATT de Android seguía sin mostrar la Pi. Se retiró la autorización SSH temporal y se comprobó el cierre del puerto; el adaptador quedó encendido, no emparejable y con cero anuncios. El enchufe siguió alimentado. ADB se limitó a lecturas y observación; no se llamó al apagado por ADB ni se modificaron Home Assistant o el mando físico.

El informe experimental de Power usa el teclado HID (`0x66`, pulsación y liberación). El descriptor del mando original incluye ese uso y su mapa Android asigna el evento Linux 116 a `POWER`; esto no identifica la notificación específica que transmite el mando físico ni garantiza que el ensayo entre en reposo. La prueba unitaria verifica los dos informes y la puerta de entrega. Para completar el ciclo hace falta primero reactivar la suscripción HID **sin** una nueva alta; luego confirmar apagado, esperar 120 s en reposo y usar el encendido BLE ya instalado. Este último cambia temporalmente la configuración del adaptador, por lo que cualquier prueba de reconexión debe considerar también ese cambio.

## Verificación del paquete reproducible

En el Mac pasaron las pruebas del gate, los dos informes HID y el parser HCI con tramas sintéticas; se compiló el binario Linux ARM64 y el ejecutable de pruebas Linux, se ejecutó `go vet` para ese destino y se compiló el diálogo Swift. Pasaron la validación Python y `--check-config` en los tres modos. Una prueba de shell con `bluetoothctl` simulado verificó rechazo antes de cambiar el adaptador en el entorno equivocado, salida sin alterar el vínculo en `pair`, y retirada del binario y de `Pairable` tanto tras una ventana normal como tras un fallo simulado.

Los resultados físicos anteriores corresponden a los binarios de laboratorio. La versión unificada del repositorio no se volvió a ejecutar físicamente; no se volvió a emparejar el proyector para este respaldo. No se publican APK, capturas, registros brutos, direcciones locales, claves ni valores de autenticación.

## Ciclo completo cerrado: alta → suscripción → apagado real → encendido → vínculo persistente

Primer ensayo que completó todo el recorrido sin perder el vínculo. Secuencia que funcionó, en un único proceso, sin fases separadas por una desconexión:

1. Se borró solo la entrada obsoleta del Xiaomi **en la Pi** (nunca el mando original) y se abrió `com.xiaomi.mitv.settings.ADD_REMOTE` por ADB.
2. El agente Go registró HID (`0x1812`) y DIS (`0x180a`) **antes** del anuncio BLE, con el mismo anuncio MGMT de 40 ms verificado en ensayos previos.
3. El PIN se leyó de la pantalla del proyector (`uiautomator dump`, patrón de 6 dígitos), nunca de un diálogo del Mac ni impreso en ningún log; se pasó al agente por la entrada estándar de SSH.
4. Android completó el alta, leyó PnP ID (`PNP_READ`) y se suscribió al informe HID (`HOGP_SUBSCRIBED`) **sin que se forzara ninguna desconexión** entre el alta y la suscripción. El tráfico ATT mostró el patrón normal de descubrimiento de servicios (lecturas `0x08`/`0x04` en bucle) antes de suscribirse.
5. Tras esperar unos segundos a que se estabilizara, la Pi emitió Power (`0x66`, pulsación y liberación). Diez segundos después, el enlace BLE se cerró con `reason=0x08` (supervision timeout) y ADB perdió la conexión de red al proyector en el mismo instante: confirma apagado real, no solo señal BLE.
6. El script de encendido BLE ya existente reencendió el proyector en segundos.
7. **Verificación de persistencia:** en los dos lados, el vínculo Pi–Xiaomi siguió `Bonded: yes` tras todo el ciclo, sin ninguna línea `BondStateMachine`/`removeBond` en el log de Android desde el apagado. Es la primera vez que el vínculo sobrevive a un apagado real completo.

**Qué cambió respecto a los ensayos anteriores con pérdida de vínculo:** en los intentos previos, el servicio HID se registraba o bien después de que Android ya hubiera conectado, o bien en una sesión separada de una desconexión forzada para "probar" la suscripción. Eso dejaba una ventana en la que el mando quedaba vinculado pero sin servicio activo, y Android terminaba retirando el vínculo. Registrar el servicio antes del anuncio, en el mismo proceso que el alta, evitó esa ventana.

No se tocaron el mando físico, el enchufe, el apagado por ADB ni ninguna clave de vinculación de otro dispositivo. Pendiente: envolver esto en una acción de Home Assistant que reutilice el vínculo existente sin repetir el alta (el PIN solo debería hacer falta si el vínculo se pierde, algo que ya no se espera en uso normal), y repetir el ciclo unas veces más antes de considerarlo estable para producción.

## Botones (flechas y aceptar) verificados en Android

Mismo patrón de alta (agente Go modo `pair-keys`, `xiaomi_pair_keys.py`), enviando cinco teclas de teclado HID (`0x4F` derecha, `0x50` izquierda, `0x51` abajo, `0x52` arriba, `0x28` aceptar) en lugar de Power tras la suscripción. `getevent -lt` capturó las diez transiciones (`KEY_RIGHT/LEFT/DOWN/UP/ENTER`, cada una `DOWN`+`UP`) exactamente en el orden enviado, en `/dev/input/event5`. ADB solo observó, sin inyectar nada. Vínculo intacto en ambos lados al terminar.

**Reconexión sin repetir el alta — no funciona todavía.** Con el vínculo ya existente y sin forzar desemparejamiento: anunciar y esperar a que Android reconecte solo (lo hace: `LINK ... CONNECTED` y descubre todos los servicios) pero no se suscribe al canal HID en 45 s. Abrir «Añadir mando» sobre ese vínculo ya existente, sin desemparejar primero, produce un bucle de conectar/desconectar (`reason=0x13` repetido) en vez de ayudar a reconectar; no se recomienda repetir esa combinación. La única vía que logró suscripción, tanto para Power como para los botones, fue repetir el ciclo completo de alta con PIN nuevo. Queda pendiente encontrar una reconexión limpia que no exija repetir el PIN en cada uso.

## Volumen verificado; Home/Menú intentado y revertido

**Volumen +/−:** añadidos los códigos de teclado HID estándar `0x80`/`0x81` (dentro del rango 0x28–0xFE que ya acepta el array de la misma característica verificada) a la secuencia de `pair-keys`. `getevent` capturó `KEY_VOLUMEUP`/`KEY_VOLUMEDOWN` con `DOWN`/`UP`, sin tocar el mapa HID ni añadir ninguna característica GATT.

**Home/Menú — no logrado todavía.** El mapa HID ya anunciado por la Pi declara un segundo informe (Report ID `0xF1`, página Consumer, 24 bits) que incluye `AC Home` (`0x0223`) y otros códigos, pero no había ninguna característica GATT conectada a ese Report ID — solo al Report ID 1 (teclado). Se intentó registrar una segunda característica `2a4d` con su `Report Reference` (`0xF1`, Input) para habilitarlo. Resultado: Android entró en un bucle de conectar/desconectar (`reason=0x13` repetido) durante el emparejamiento sin llegar a pedir PIN, y la Pi quedó sin vínculo (recuperable; no afectó al mando original ni al proyector). Se revirtió el cambio inmediatamente; el repositorio no incluye esa variante. No se llegó a probar `0x76` (Keyboard Menu) por la misma razón. Pendiente: averiguar por qué una segunda característica con el mismo UUID pero distinto Report Reference desestabiliza el emparejamiento, antes de reintentarlo.

## Revisión de robustez estática P0 — 27/11/2026

Codex detectó defectos de seguridad en el camino de envío; se aplicaron los siguientes cambios en la copia local del repositorio, **sin prueba física**:

- El observador HCI ya no infiere suscripción desde ATT en bruto; `arrowReport.subscribed` refleja el estado de notificación de BlueZ y el parser ATT se usa solo para diagnóstico, con offset del atributo corregido (`p[9:11]`).
- Cada evento `CONNECTED` del peer incrementa un contador atómico `generation`. Antes de emitir y antes de cada tecla de la secuencia se comprueba que el enlace continúa y que la generación no cambió desde que se observó la suscripción. Esto impide que una suscripción antigua sobreviva lógicamente a una reconexión. Una caída corta la secuencia; no se envían teclas posteriores.
- El lanzador Python separa tres resultados: apagado confirmado, fallo reintentable antes de cualquier pulsación, y resultado ambiguo después de emitir Power. Solo reintenta si no emitió tecla alguna. Si ya se envió Power y no se confirma el apagado, se detiene: repetir una tecla de alternancia a ciegas podría volver a encender el proyector.
- `POWER_SIGNAL_EMITTED` significa únicamente que el emisor local aceptó el informe, nunca que el proyector se apagó; el apagado real se verifica aparte mediante pérdida de ADB. No se cambió el mando original, sus claves, el vínculo instalado, los scripts de HA ni se hizo pairing.
- DeepSeek/OpenCode Go: error del agente “This OpenCode Go model is hosted outside Europe and the United States. Select Global … /settings/privacy#regions to use it.” Indica restricción de región del proveedor, no un fallo del código del proyecto. Solución sugerida por el mensaje: abrir `https://opencode.ai/settings/privacy#regions`, cambiar la preferencia a `Global` si la cuenta lo permite y guardar; repetir primero una solicitud inocua. Si la región no aparece o el error continúa, verificar si la cuenta está en la región admitida y si el modelo está habilitado para ese plan, con soporte de OpenCode. No he cambiado ni comprobado la cuenta; por tanto `Global` es una recomendación no verificada, no una garantía.

## Segundo intento de Home — longitud corregida, sigue fallando

Se añadió `--check-gatt` (registra el servicio HID por D-Bus, lee ambas características y desregistra; no anuncia ni empareja, no toca el vínculo) y confirmó un fallo real de longitud: `ReadValue` de la segunda característica devolvía 8 bytes en vez de los 3 que declara el mapa HID para `0xF1`. Se corrigió (`length` parametrizable) y `--check-gatt` confirmó `keyboard_report_len=8 consumer_report_len=3` sin tocar el radio. Con la longitud ya corregida, se repitió el ciclo completo con el proyector real: **mismo bucle de conectar/desconectar** (`reason=0x13`, una vez `reason=0x3e`), sin pedir PIN; la Pi volvió a perder el vínculo. Se revirtió el cambio por completo y se restauró el vínculo con el ciclo `pair-keys` ya probado.

Conclusión: la longitud de informe no era la única causa, o no era la causa. Hipótesis sin confirmar: la caché GATT de Android, que reutiliza el mapa de atributos del primer emparejamiento (un solo informe) en vez de redescubrir el nuevo mapa de dos informes, produciendo un desajuste de *handles*.

## Menú: el mando original necesita pulsación larga (1-2 s) — probado con el canal ya verificado

Dato aportado por el operador: en el mando físico, Menú requiere mantener pulsado 1-2 s. Se probó lo mismo por el canal de teclado ya verificado (sin tocar el mapa HID ni añadir ninguna característica), usando `0x76` ("Keyboard Menu") con una espera de 1,5 s entre pulsación y liberación, en la misma corrida que las flechas/Aceptar/Volumen.

`getevent` capturó `KEY_PROPS DOWN` a `1848.108 s` y `KEY_PROPS UP` a `1849.593 s` — **1,485 s de sujeción, coincide con lo pedido**. El transporte BLE funcionó exactamente como se esperaba. El problema es la traducción: el núcleo de Linux/Android mapea el uso HID `0x76` a `KEY_PROPS`, no a `KEY_MENU` (código evdev distinto); es poco probable que el lanzador de Android TV trate `KEY_PROPS` como «abrir menú», así que probablemente no tuvo efecto visible aunque llegó. Pendiente: encontrar el código HID real que el mando original usa para Menú (revisar su mapa HID o observar su tráfico con `getevent` mientras se pulsa el botón físico), en vez de adivinar con `0x76`.

## Menú resuelto: KEY_COMPOSE (HID 0x65), confirmado en el proyector real

Captura del mando original con `getevent -lt` (sin tocar la Pi): pulsando Menú 1-2 s, Android registró `KEY_COMPOSE` en `/dev/input/event10` con ~1,1 s de sujeción — no `KEY_MENU`. `KEY_COMPOSE` es el mapeo del kernel para el uso HID `0x65` ("Keyboard Application"), distinto del `0x76` probado antes.

Se cambió `MENU_LONG` a `0x65` en la misma secuencia ya verificada, sin tocar el mapa HID ni añadir nada. `getevent` capturó `KEY_COMPOSE DOWN`→`UP` con 1,485 s de sujeción, idéntico al código del mando físico, y **David confirmó visualmente que el menú se abrió en el proyector real**. Botones verificados hasta ahora, todos por el mismo canal GATT único: flechas, Aceptar, Volumen +/−, Power (apagado real) y Menú (efecto visible real). Pendiente: Home, que necesitaría resolver el problema de la segunda característica GATT documentado arriba, o encontrar si tiene también un código de teclado equivalente como pasó con Menú.

## Reconexión sin PIN — cerrado sin éxito

Se extendió la espera de suscripción del modo `keys` de 45 s a 160 s, sin agente de emparejamiento ni asistente «Añadir mando» (modo no destructivo, ya verificado que no desempareja). Resultado peor que el intento anterior con esta misma vía: Android entró en un bucle continuo de conectar/desconectar (`reason=0x13`, una vez `reason=0x3e`) durante toda la ventana, sin completar ni un descubrimiento de servicios, mucho menos suscribirse. El vínculo sobrevivió intacto y el proyector no se vio afectado.

Hipótesis de por qué empeoró respecto al intento anterior (donde al menos completaba un descubrimiento limpio): los ensayos de Home dejaron probablemente la caché GATT de Android en un estado inconsistente para la dirección de la Pi. No se puede confirmar sin tocar los ajustes de Bluetooth de Android, lo que no se ha autorizado.

**Conclusión:** reconectar sin repetir el PIN no es viable con el conocimiento actual. La vía recomendada para una acción de HA es repetir el ciclo completo de alta cada vez (PIN leído de pantalla automáticamente, sin intervención humana), que tarda 15-25 s de extremo a extremo. No se sigue investigando esta vía por ahora.

## Hipótesis de la caché descartada — problema estructural, no residuo

Comprobación clave: en ese momento Android ya había soltado el vínculo por su cuenta (`state=0` en `dumpsys bluetooth_manager`), mientras BlueZ en la Pi seguía marcándolo vinculado — la misma asimetría observada desde el inicio del proyecto. Se limpió el lado de la Pi, se repitió el ciclo completo de alta (éxito total, los ocho botones funcionaron) y, con el vínculo confirmado fresco en **ambos** lados, se repitió de inmediato la prueba de reconexión sin PIN: **mismo resultado exacto**, bucle de conectar/desconectar durante toda la ventana, sin suscripción.

Esto descarta la hipótesis de la caché sucia por los experimentos de Home. El problema es estructural: Android solo acepta la conexión GATT/HOGP de este periférico cuando la pantalla «Añadir mando» está abierta dirigiendo activamente el proceso; una reconexión espontánea en segundo plano se rechaza siempre con `reason=0x13`, sin importar cuán limpio esté el vínculo. Vínculo y proyector quedaron intactos. Cierre definitivo de esta vía; vía no explorada para otra sesión: abrir «Añadir mando» por ADB *antes* de anunciar en una reconexión (no después, que es lo que causó el bucle en un intento anterior).

## Endurecimiento P0 del camino Power — segunda pasada, 27/11/2026 (sin hardware)

Continuación de la revisión estática anterior, **sin prueba física**: no se anunció, no se emparejó, no se envió ninguna tecla y no se tocó el proyector ni el mando original. Todo lo de abajo es código y pruebas offline.

- **Lectura coherente del enlace.** `linkObserver` pasa a exponer `snapshot()`, que toma `handle`, `tracked`, `generation` y `monitorOK` bajo el mismo mutex. Antes `tracked` y `generation` se leían por separado y podían provenir de instantes distintos. `linkOK()` exige las cuatro condiciones a la vez: suscripción vigente, monitor vivo, enlace seguido y generación idéntica a la capturada al suscribirse. Los tres puntos de envío (Power, secuencia de teclas y comprobación previa por tecla) usan ya esa única puerta.
- **Monitor HCI a prueba de fallos.** El bucle pasa de `read()` bloqueante a `poll()`; `POLLERR`/`POLLHUP`/`POLLNVAL`, error de `poll` o error de lectura marcan `monitorFailed` y emiten `HCI_MONITOR_FAILED`. Un monitor muerto ya no puede aparentar un enlace sano: `linkOK()` falla en cerrado y no se emite nada.
- **Pulsación aceptada, no solo intentada.** `keyboardReportTracked` invoca un callback únicamente cuando la emisión de la pulsación devuelve `nil`; el agente imprime `POWER_PRESS_ACCEPTED gen=N` antes de soltar. Un fallo al soltar no borra el hecho de que la pulsación salió (cubierto por test). `POWER_PRESS_ATTEMPTED` sigue imprimiéndose antes del envío, pero por sí solo nunca se interpreta como éxito.
- **Secuencia de teclas más estricta.** Se elimina `BACK` (candidato `0x29` no verificado) de la secuencia automática. Un cambio de enlace o la pérdida de suscripción ahora `return` en vez de `break`, y el primer error de emisión detiene la secuencia en lugar de continuar con la siguiente tecla.
- **Clasificación pura y testeable.** Nuevo `power_outcome.py`, sin dependencias de dispositivo: `classify_attempt()` solo devuelve `retryable` si el remoto terminó con código 0 **y** hay un aborto explícito previo a la pulsación (`POWER_PROBE_NO_SUBSCRIPTION`, `POWER_PROBE_LINK_DOWN`, `POWER_LINK_DROPPED_BEFORE_SEND`). Cualquier marca de pulsación, `POWER_SIGNAL_EMITTED`, un código de salida distinto de cero o un estado desconocido se clasifican como `ambiguous`/`error`; nunca como apagado.
- **Confirmación de apagado con dos señales.** `real_power_off()` exige ahora un `DISCONNECTED`/`MGMT_DISCONNECT` HCI **posterior** a la pulsación (`can_confirm_power_off`) además de la pérdida sostenida de ADB (dos fallos consecutivos, con 1,5 s de gracia tras la pulsación). La pérdida de ADB sola ya no basta: un corte de red o un reinicio de adbd no demuestra que Power cambiara el estado. Si falta la correlación HCI, se declara ambiguo y no se reintenta.
- **Control positivo y no repetir a ciegas.** Antes de cada intento se comprueba que ADB responde (`shell true`, `check=True`); si no, el lanzador termina con código 4 sin enviar nada. Entre intentos se vuelve a leer `dumpsys power`: si el proyector ya no está `Awake`, se para con `ESTADO_NO_AWAKE` (código 5). Solo se repite el ciclo cuando consta que ninguna pulsación llegó a aceptarse.
- **Trazabilidad del remoto.** El shell remoto imprime `REMOTE_EXIT=<código>` y el lanzador lo captura junto a `AGENTE_SALIDA`; antes solo se registraba el código del agente local. Los eventos `POWER_*`, `REMOTE_EXIT=` y `LINK ` se acumulan para la clasificación final.

**Verificación ejecutada (real, no descrita):**

| Comprobación | Resultado |
|---|---|
| `GOOS=linux GOARCH=arm64 go vet ./...` | limpio (el paquete solo compila para Linux: usa `AF_BLUETOOTH`) |
| `GOOS=linux GOARCH=arm64 go test` (binario ejecutado en Linux arm64) | 11 tests de nivel superior, todos `PASS`; repetido con `-test.count=20`, `PASS` (incluye `TestConcurrentAcceptAndSnapshot`, 10 000 operaciones concurrentes) |
| `go test -race arrow_gate.go arrow_gate_test.go link_metadata.go link_metadata_test.go` (macOS) | `ok` (suite portable de puertas/snapshot/concurrencia) |
| `gofmt -l .` | sin salida |
| `GOOS=linux GOARCH=arm64 go build` | OK, binario `.build/hogp-local-pair` generado |
| `python3 -m unittest -v test_xiaomi_pair_power` | 8 tests, `OK` |
| `python3 -m py_compile xiaomi_pair_power.py power_outcome.py` | OK |

**Límites de esta verificación:** la suite portable se ejecutó con `-race`; la compilación cruzada Linux/arm64 no se ejecutó con `-race` (CGO/cross-compiler), aunque sí se verificó el binario de tests en Linux arm64. No hubo ensayo físico. `runPowerWindow` (función legacy no llamada actualmente por `main`) también emite `POWER_PRESS_ATTEMPTED` y `POWER_PRESS_ACCEPTED` según el resultado del envío; sigue sin usar la puerta HCI de `pair-power` y no auto-confirma apagado. El motivo de `reason=0x08` tras emitir Power sigue sin explicar.

## Contrato del artefacto corregido — 27/11/2026 (sin hardware)

Defecto de integración detectado en revisión independiente: `xiaomi_pair_power.py` declaraba `BINARY = DIR / 'pi-pair-power'`, pero llamaba al `preflight()` compartido de `xiaomi_pair_local.py`, que exigía `DIR / 'hogp-local-pair'` en la raíz — mientras el README compila `.build/hogp-local-pair`. Resultado: o el lanzador fallaba antes de uso, o pasaba un preflight que validaba un fichero distinto del que después copiaba. El mismo desajuste existía en el resto: `xiaomi_pair_local.py` subía `DIR/'hogp-local-pair'` (y su comprobación terminaba en un `or False` muerto), `xiaomi_pair_keys.py` usaba `DIR/'pi-pair-keys'`, y `xiaomi_att_host_trial.py` buscaba `DIR/'hogp-att-host-trial'` y `DIR/'XiaomiPairPrompt'` aunque el prompt se compila en `.build/`.

Contrato corregido:

- Nuevo `artifact_check.py`, sin entorno ni dispositivo: `agent_path(root, name)` fija `.build/<name>`, `inspect_artifact()` rechaza ausente, directorio, fichero vacío/truncado o no-ELF, y devuelve tamaño, bits, máquina ELF y `sha256`. `require_artifact()` lanza `RuntimeError` con la orden de compilación exacta.
- Un solo artefacto para todos los modos: `.build/hogp-local-pair`; el modo va en `--mode`. `xiaomi_pair_local.py`, `xiaomi_pair_keys.py` y `xiaomi_pair_power.py` usan `agent_path(DIR)`. El ensayo ATT antiguo conserva `.build/hogp-att-host-trial` y `.build/XiaomiPairPrompt`.
- La verificación ocurre **antes de cualquier acceso ADB o SSH**: `require_artifact()` es lo primero en `main()` de los lanzadores y lo primero dentro de `preflight()`, que ahora acepta la ruta exacta del artefacto que se va a copiar. Se imprime `ARTIFACT_OK path=… bytes=… bits=… machine=… sha256=…` (16 hex) para trazabilidad.
- El prompt local solo se exige en el ensayo ATT (`preflight(prompt=True)`), no en los caminos de teclas o Power, que no lo usan.
- README corregido: se elimina el inexistente `--mode power-trial`; el camino real es `.build/hogp-local-pair --mode pair-power` (o el lanzador `xiaomi_pair_power.py`), y se documenta el binario opcional `.build/hogp-att-host-trial` y la verificación previa del artefacto.

**Verificación ejecutada:** `python3 -m unittest test_artifact_check test_xiaomi_pair_power` → 19 tests, `OK` (11 nuevos de artefacto/contrato y 8 de resultado). `python3 -m py_compile` de los cinco lanzadores y los dos módulos puros → OK. `go test -race` de la suite portable en macOS → `ok`. `GOOS=linux GOARCH=arm64 go vet ./...` → limpio; binario de tests ejecutado en Linux arm64 real → `PASS`. Sobre el artefacto real recién compilado: `ARTIFACT_OK … bytes=5343118 bits=64 machine=183 sha256=d17a7541…` (ELF aarch64; `machine=183`). Los tests de contrato leen el código fuente de los lanzadores y fallan si vuelve a aparecer `DIR / 'pi-pair…'`, `DIR / 'hogp…'` o si `require_artifact` deja de ejecutarse antes de `preflight`/ADB.

**Límites:** sin ensayo físico, sin emparejamiento y sin envío de Power. La verificación cubre el contrato del fichero y el orden de las llamadas, no que un binario concreto funcione contra el proyector.


## Daemon HOGP persistente — prototipo offline (rama `feat/hogpd-persistente`)

Base `d56b6fd0c2cb36439e90f79bf8c570dedbd0daab` (`fix/p0-robustez`), rama nueva
sin reescribir historia. Rollback intacto: tag `pre-fix-20261127-f5f571f`
(`f5f571f39bbefe5390f5b78379edae2b6fc9fbaf`). Sin push, sin instalación, sin
SSH/ADB, sin dispositivos, sin leer claves ni tocar el mando original.

**Implementado** en Go (mismo binario, `--mode daemon` e `--mode inspect`):

- `--mode daemon` exige `Device1.Bonded` antes de registrar nada; sin vínculo
  imprime `HOGPD_BOND_REQUIRED` y sale con código 3 sin anunciar. Nunca registra
  agente, nunca pone `Pairable`, nunca llama a `remove` ni desconecta.
- Registra HID `0x1812` + DIS `0x180a` una sola vez y no lo desregistra hasta
  la parada ordenada (SIGINT/SIGTERM). Anuncio MGMT instancia 1, conectable,
  `Timeout=0` con el bit 13 de flags activado; se retira al conectar y se
  reinstala al desconectar o tras un reinicio del controlador.
- API loopback `127.0.0.1:8765`: `GET /state` y `POST /key` con lista blanca
  (`right,left,down,up,select,volume_up,volume_down,menu`); `power` → 403; sin
  vínculo/suscripción → 409; generación cambiada → 503; sin encolado.
- `--mode inspect`: solo lectura de BlueZ (Appearance, Class, UUIDs, Modalias,
  estado) para el diagnóstico del icono; no anuncia ni registra GATT.
- `--hogp-extra` añade `2A4C`/`2A4E` (opt-in, no probado en físico).

**Claims del informe contrastados con fuente:**

- El temporizador de 30 s de `src/shared/att.c` existe, pero la causalidad del
  cierre observado sigue sin probar (también hay supervisión del kernel y
  `reason=0x08`/`0x13`). No se afirma como causa.
- HOGP 1.0 §3.3.2: para *Report Host*, HID Control Point es C.1 (solo con
  suspend) y Protocol Mode es O; la tabla del HID Service sí las marca M/C.4.
  Faltan en el perfil verificado, pero no está demostrado que causen el fallo.
- Orden de handles: godbus v5.2.0 codifica mapas con `MapKeys()` (orden no
  especificado) y BlueZ registra en el orden de llegada de la respuesta
  (`gdbus/client.c` → `gatt-database.c`). La relación con la caché de Android es
  hipótesis; el daemon registra `HOGPD_LAYOUT fingerprint=…` y compara arranques
  con `--layout-file`, sin prometer estabilidad.
- CCC: BlueZ solo persiste el de *Service Changed*; el resto vive en el estado
  ATT de la conexión. Que Android lo reescriba al reconectar está por medir.
- **Corrección:** el anuncio anterior rellenaba el campo Timeout pero no ponía
  el bit 13 de flags, así que el kernel lo ignoraba (valor por defecto: sin
  caducidad). No hay evidencia de caducidad automática; sí de retirada explícita
  y de invalidación al apagar el controlador.

**Icono del mando (observación de David):** el Xiaomi muestra icono para el
mando original y no para la Pi. No se ha cambiado la apariencia. Hipótesis
separadas y no concluyentes: Appearance GAP `0x2A01` (el AD verificado no lleva
`0x19`; BlueZ deriva `0x2A01` de la clase del adaptador), Class of Device,
UUIDs anunciados, desajuste del Report Map (ID `0xF1` sin característica) y
VID/PID vistos a cero por Android pese al PnP correcto. Datos a comparar sin
modificar nada en `docs/daemon.md` §6; `--mode inspect` cubre el lado BlueZ.

**Verificación offline ejecutada:**

```sh
go test -race -count=1 gatt_layout.go advertising.go daemon_state.go \
  daemon_keys.go daemon_api.go gatt_layout_test.go advertising_test.go \
  daemon_state_test.go daemon_api_test.go        # 22 tests, PASS
go test -race arrow_gate.go arrow_gate_test.go link_metadata.go link_metadata_test.go   # ok
GOOS=linux GOARCH=arm64 go vet ./...                                        # limpio
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -buildvcs=false -o hogpd-arm64 .   # OK
GOOS=linux GOARCH=arm64 go test -c -o daemon-tests-arm64 <ficheros>         # ELF aarch64
python3 -m unittest test_artifact_check test_xiaomi_pair_power              # 19 tests OK
gofmt -l . ; git diff --check                                               # sin salida
```

Artefacto: `hogpd-arm64`, 10 996 523 bytes, ELF64 aarch64, SHA-256
`fa066b84ee6275c1510e66f4b4d811d9364bd8733acea9343ef4bc573161840b`,
compilado con `-buildvcs=false` desde el árbol de esta rama (ver `git log -1`).
`--mode inspect` requiere D-Bus; `--mode daemon` requiere además HCI del host.
Los permisos/root en HAOS y la persistencia de systemd siguen sin verificar.

**Límites:** sin ensayo físico, sin anuncio real, sin pairing, sin Power. No se
ha demostrado reconexión sin PIN, suscripción tras reconexión ni que el icono
sea solo UI. El primer hito físico sigue siendo una flecha con el vínculo
existente; el plan reversible está en `docs/daemon.md` §7.


### Followup revisión independiente — B1/B2 y ciclo (mismo día, offline)

Revisión del commit `9e9506b` marcó NO-GO antes de hardware. Reproducido en rojo
y corregido en la misma rama:

**B1 — doble unlock en `refresh` (fatal).** `daemon_monitor.go` tomaba
`d.mu.Lock()` con `defer d.mu.Unlock()` y además hacía `Unlock()` explícito.
El test `TestRefreshDoesNotDoubleUnlock`, con D-Bus inyectado (sin hardware),
falló primero con:

```
fatal error: sync: unlock of unlocked mutex
... (*daemon).refresh ... daemon_monitor.go:58
```

Corregido: un solo `Unlock()` explícito, sin `defer`. El mismo test pasa y
ejercita el `refresh` real (hechos inyectados, observer y report reales).

**B2 — enlace preexistente con generación 0.** `observeLink` marcaba
`tracked=true` sin evento `CONNECTED`; `advanceCapture` usaba `capture==0` como
centinela, así que la suscripción nunca se consideraba capturada y `refresh`
dejaba `blocked=not_subscribed` (y `SendKey` quedaba inconsistente). Rojo:

```
HOGPD_BLOCKED reason=not_subscribed
--- FAIL: TestPreexistingLinkGenerationZero
    enlace preexistente bloqueado: "not_subscribed"
```

Corregido: flag `captured` separado del número de generación (0 es válido para
un enlace ya existente), `gateReason` exige `Captured`, y `observeLink` siembra
la generación del enlace preexistente en 1. Regresión: `refresh` real +
`SendKey` con emisión inyectada, sin D-Bus ni radio.

**Ciclo de vida.** Añadido sin ampliar el alcance funcional:

- Cambio de owner D-Bus de `org.bluez` (reinicio de `bluetoothd`): `refresh`
  compara el owner capturado al arrancar; si cambia o falla la lectura, marca
  `bluez_restarted`, bloquea teclas y retira el anuncio. No se re-registra GATT
  ni se renueva el `sender`: **sin recuperación automática**; hay que reiniciar
  el daemon. Documentado como fuera del primer ensayo.
- Monitor HCI muerto: se limpia la captura, `blocked=monitor_down` y
  `wantAdvertising()` devuelve false; el supervisor retira la instancia. No se
  finge un reanuncio operativo. Tampoco hay recuperación automática.

**GAP.** Corregido el texto: en BlueZ 5.86 `0x2A01` se sirve desde
`btd_adapter_get_class` (`gap_appearance_read_cb`); el comando MGMT Set
Appearance figura en la documentación pero no se localizó manejador en esta
versión. No se propone cambiar apariencia/clase y sigue sin demostrarse que el
icono ausente sea solo UI o que afecte a la reconexión.

**Verificación final:**

- Suite portable nueva con `-race`: 29 tests, PASS. Incluye `refresh` real con
  doble-unlock, generación 0, cambio de owner, error de owner y monitor caído.
- `go test -race` de `arrow_gate`/`link_metadata`: `ok`.
- `GOOS=linux GOARCH=arm64 go vet ./...`: limpio.
- Build ARM64: `-trimpath -buildvcs=false`, 10 999 021 bytes, SHA-256
  `c9868cb26dd37afb4d1e4d24d9b704f15cc6fea03482948f5ef1bac0366dab4c`.
- 19 tests Python: OK. `gofmt`/`git diff --check`: limpios.

**Límites**: sigue sin haber hardware, pairing, anuncio real ni despliegue. El
rollback `pre-fix-20261127-f5f571f` y la rama `fix/p0-robustez` no se tocan. No
se despliega hasta la revisión del padre.

## Alta `adb` fallida — 28/11/2026: el log descarta la hipótesis de IO capability

Log real de un intento con `pairing_method=adb`: `LINK CONNECTED` →
`SMP direction=RX opcode=0x01 PAIRING_REQUEST` → `HOGPD_PASSKEY_REQUIRED
timeout_seconds=60` → `HOGPD_ADVERTISING_OFF` → `HOGPD_BLOCKED
reason=not_subscribed` → (≈18 s) `SMP direction=RX opcode=0x05 PAIRING_FAILED`
→ `LOCAL_DISCONNECT_COMMAND reason=0x05` → `HOGPD_COMMISSION_CANCELLED` →
`HOGPD_PASSKEY_NOT_SUBMITTED` → `DISCONNECTED reason=0x16`.

- `HOGPD_PASSKEY_REQUIRED` solo se imprime dentro de `RequestPasskey`
  (`daemon_commission.go`), y BlueZ solo llega ahí **después** de aceptar el
  intercambio de IO capability y elegir Passkey Entry. Es decir, el 0x05 no es
  un rechazo de nuestra `KeyboardOnly` durante el intercambio: llega 18 s más
  tarde, mientras el agente espera un PIN que nunca apareció en pantalla (el
  lector ADB no encontró ningún texto de seis dígitos en ese intervalo).
- Por eso **no se cambió `pairingCapability`**. `NoInputNoOutput` en modo `adb`
  habría degradado el alta a JustWorks sin autenticación, y
  `DisplayYesNo`/`KeyboardDisplay` habrían hecho que BlueZ pidiera
  confirmación en vez de `RequestPasskey`. Ninguna de las dos cosas está
  respaldada por el log.
- Tampoco existe en el repo un ajuste de AuthReq/IOCapability a nivel HCI/MGMT:
  `hci_linux.go` solo abre el socket MGMT para anunciar (`0x0054`/`0x0055`) y
  consultar el controlador; BlueZ deriva el IO capability del nombre del agente
  registrado por D-Bus y el kernel compone `AuthReq` a partir de él.
- Se añadieron al log los parámetros públicos del Pairing Request recibido
  (`io_cap`, `oob`, `auth_req`, `bonding`, `mitm`, `sc`, `key_size`) y el
  `reason` del Pairing Failed, para medir la negociación en el próximo intento
  en vez de suponerla. Sin material de clave.
- **Pendiente, fuera de este repo:** capturar `btmon`/`hcidump` de la ventana
  completa (petición **y** respuesta SMP) y `logcat -b all` del proyector. Si su
  Pairing Request trae `mitm=0`/`bonding=0`, o su UI no abre el diálogo de PIN,
  el fallo está en el lado del proyector (no bondable / asistente sin primer
  plano) y hay que corregir cómo se dispara el alta, no nuestra capability.

## Alta automática en el add-on: lectura y entrega del PIN — 28/11/2026 (offline)

Objetivo: ejecutar el mismo camino que ya llega a mostrar el PIN (el daemon del
add-on con `--commission`, donde el proyector abre el diálogo), y completar solo
lo que falta: leer el PIN y entregarlo al agente. Sin despliegue, sin tocar el
proyector, sin `git commit`.

**Qué empaqueta hoy la imagen.** `addon-hogpd/Dockerfile` fija
`REPO_REF=c7f8111e…` y `BUILD_VERSION=0.2.7`; ese árbol **sí** contiene
`daemon_adb.go` (modo `pairing_method=adb`), el lector de stdin de `c7f8111` y
`config.yaml` con `stdin: true` (solo `addon-hogpd/config.yaml` y el
`REPO_REF` cambiaron desde `c7f8111` hasta HEAD). No faltaba la implementación:
faltaba que sirviera en este firmware.

**Tres defectos concretos, no de configuración:**

1. `readPasskeyADB` volcaba con `uiautomator dump /dev/stdout`. En el MiProjLAS2
   (`Android 6.0.1`) ese volcado no devuelve nada útil: `uiautomator` escribe en
   un fichero y luego el proceso muere (`Killed`, salida ≠ 0). Es el mismo
   defecto que obligó a reescribir `xiaomi_pin.py` a fichero + `awk` y el que
   explica el intento del 28-11 con `pairing_method=adb`: el log muestra
   `HOGPD_PASSKEY_REQUIRED` y ningún PIN leído.
2. En modo `adb`, `startCommission` ponía `fifo=""` y `RequestPasskey` usaba
   **solo** ADB. Con `adb connect` offline en campo, ni el FIFO ni stdin podían
   entregar el PIN que la pantalla ya mostraba, y `POST /commission/pin`
   respondía `409 no_passkey_pending` por diseño.
3. La entrega por `addon_stdin` no estaba probada de extremo a extremo: medido
   el 28-11, el Supervisor contestó 200/`[]` y el daemon siguió en
   `HOGPD_PASSKEY_NOT_SUBMITTED`. Un 200 no es evidencia de entrega. Además un
   servicio de `s6` no hereda el stdin del contenedor, así que `os.Stdin` puede
   ser `/dev/null` y el lector cerrarse al instante.

**Cambios locales (árbol sucio, sin commit):**

- `daemon_adb.go`: el volcado pasa a
  `mktemp` + `umask 077` + `trap 'rm -f' EXIT` + `trap 'exit 1' HUP INT TERM`,
  `uiautomator dump <tmp> ; cat <tmp>` con `exit 0` forzado; el fichero es
  0600, se vacía antes del volcado y se borra también si `adb` agota su tiempo
  (el shell del dispositivo recibe `SIGHUP`). Si llegó XML, el estado de salida
  deja de importar (el búfer se analiza y se borra igual). `runADB` devuelve
  ahora el stdout parcial junto al error: antes lo descartaba y el volcado de
  Android 6 era inservible fuera del stub.
- El parser prefiere el nodo del diálogo (`resource-id` con
  `pairing_key|pairing_code|pairing_pin|passkey|pin_code`) y, si no lo hay,
  exige un único código de seis dígitos en pantalla; es el mismo criterio del
  arnés probado en campo, y acepta la forma real con espacio (`"482 019"`).
- `daemon_commission.go`: en modo `adb` compiten ADB y el FIFO 0600, y se
  registra qué vía ganó (`HOGPD_PASSKEY_SOURCE source=adb|fifo`). Los
  perdedores se cancelan y se drenan antes de responder. El FIFO es
  best-effort: si no se puede crear, la ventana sigue viva y ADB sigue
  sondeando (`HOGPD_PASSKEY_FIFO_UNAVAILABLE`). El stdin **no** se añade al
  modo `adb`; sigue siendo la vía del modo `passkey`, donde ya existía.
- `addon-hogpd/run.sh`: sin cambios. Se descartó reabrir `/proc/1/fd/0`: no
  está medido bajo `s6-overlay`/HAOS y ampliaba stdin sin ser necesario para la
  lectura automática. El daemon sigue con el stdin que herede (en s6,
  `/dev/null`), y un EOF se diagnostica una vez
  (`HOGPD_STDIN_UNAVAILABLE reason=eof`).

**Verificación ejecutada (real, sin hardware):**

| Comprobación | Resultado |
|---|---|
| `go test -race -count=1 ./...` | `ok` (incluye los tests nuevos) |
| Tests nuevos repetidos (`-count=3`/`-count=5`) | `PASS` |
| `GOOS=linux GOARCH=arm64 go vet ./...` | limpio |
| `GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build` | ELF64 aarch64 |
| `gofmt -l .`, `git diff --check`, `bash -n addon-hogpd/run.sh` | sin salida |
| `python3 -m unittest discover -p 'test_*.py'` | 89 tests, `OK` |

Tests añadidos: volcado por fichero y no por `/dev/stdout`, con `mktemp`,
`umask 077` y `trap` de limpieza; `runADB` conserva el stdout parcial de una
salida ≠ 0 y el parser obtiene el PIN de ahí; jerarquía con la forma real del
volcado (`"482 019"`); el nodo del diálogo gana sobre otro código en pantalla y
dos códigos del diálogo siguen siendo ambiguos; en modo `adb` con ADB caído el
PIN entregado por FIFO completa `RequestPasskey` y una línea de stdin no se
consume; `SubmitPasskey` (la ruta que responde 200) solo se da por buena si el
valor sale de `RequestPasskey`; política del FIFO por método; stdin cerrado se
diagnostica una vez.

**Método nativo frente a puente HA.** La ruta prioritaria es la nativa (ADB
desde el add-on): es la única que lee el PIN sin intervención. En campo su
`adb connect` quedó offline, así que la ventana mantiene además el FIFO 0600
que ya usaba el modo `passkey` (`POST /commission/pin`), sin añadir stdin al
modo `adb`. La sesión ADB que sí funciona en HA es la de la integración
`androidtv`; un puente "HA lee la pantalla y entrega el PIN" necesitaría el
stdin del contenedor, y esa reapertura de `/proc/1/fd/0` se descartó por no
estar medida en HAOS.

**Límites.** No se construyó la imagen Docker, no se desplegó, no se reinició el
add-on, no se abrió ninguna ventana de alta y no se tocó el proyector ni el
mando. Tampoco se ejecutó `adb connect`, `uiautomator` ni ninguna lectura real
del PIN. Para desplegar hay que subir `REPO_REF` al commit que incluya estos
cambios; el `REPO_REF` actual (`c7f8111`) no los tiene, pero existe y coincide
con `BUILD_VERSION=0.2.7`, así que el build actual sigue siendo válido.

## Lanzador alternativo: misma ruta de alta con PIN, sin add-on — 28/11/2026 (offline)

El lanzador `xiaomi_pair_local.py` (`--mode pair`) es independiente del add-on:
mantiene su GATT, su anuncio MGMT, su sesión SSH temporal y su lectura del PIN
por ADB/uiautomator. Se le aplicó el núcleo de alta del daemon sin copiar solo
el extractor de PIN y sin tocar `addon-hogpd/`:

- **Capacidad del agente.** `pair`, `pair-power` y `pair-keys` registran ahora
  `KeyboardOnly`, el mismo valor que `pairingCapability` da a la ventana
  `--commission`. Antes registraban `KeyboardDisplay`, con el que BlueZ puede
  elegir confirmación/visualización en vez de `RequestPasskey`. `arrow` y
  `observe` conservan la capacidad heredada.
- **Espera del PIN.** Se eliminó el tope fijo de 29 s y el `sync.Once` que
  atendía un solo intento. La espera usa `passkeyWaitRemaining`: nunca pasa del
  fin de la ventana ni de 60 s, igual que `daemon.passkeyWait`. Un segundo
  `RequestPasskey` dentro de la misma ventana se responde (el proyector puede
  reintentar tras un fallo SMP).
- **Lector único.** `passkeyFeed` arranca un solo `stdinReaderLoop` y cada
  intento consume de esa cola; ya no se crea un `bufio.Scanner(os.Stdin)` por
  llamada que podía robar la línea siguiente y quedar bloqueado.
- **Ciclo de vínculo.** `pairWindowWithBond` reutiliza `commissionOutcome` con
  `bondedAtStart`: solo informa `PAIR_COMMISSION_BOND observed_bond=true` si
  esta ventana envió el PIN y el vínculo no existía antes. No cierra la ventana
  antes de tiempo: el GATT sigue registrado para PnP y la suscripción HOGP,
  como en el ciclo validado el 27/11.
- **Entrega Python.** `deliver_passkey` lee el PIN con `screen_pin` (el comando
  ADB existente, ahora con 45 s de sondeo dentro de los 60 s del agente), lo
  escribe en la entrada estándar del proceso remoto y **no** imprime el valor.
  Ya no cierra stdin tras el primer intento: el reintento de Android puede
  entregarse. El asistente sigue abriéndose solo tras `Anuncio y scan response
  aceptados`.

**Diferencias que se conservan deliberadamente:** `Pairable` lo activa el RUN
remoto con `bluetoothctl` antes de lanzar el binario (el daemon lo activa por
D-Bus en `startCommission`); el cierre de ventana y la retirada de `Pairable`
siguen en el `trap` del RUN y en `cleanup_trial`, con la limpieza SSH intacta.
No se añadió API, FIFO ni listener; no se borran vínculos desde Go; no se
reinicia Bluetooth; no se envían teclas.

**Pruebas offline ejecutadas:** `go test -race ./...` (incluye capacidad,
presupuesto de espera, segundo `RequestPasskey`, decisión de vínculo y orden
GATT→agente→anuncio); `GOOS=linux GOARCH=arm64 go vet ./...`; build ARM64;
`python3 -m unittest discover -p 'test_*.py'` (94 tests), con el recorrido
completo simulado en `test_xiaomi_pair_commission.py`: anuncio → asistente →
`LOCAL_PASSKEY_REQUIRED` → lectura ADB → entrega por stdin → vínculo Android
`BONDED`. **Límites:** sin dispositivo, sin SSH ni ADB reales, sin ensayo
físico; no se ha demostrado que este firmware elija Passkey Entry con
`KeyboardOnly` en esta ventana concreta ni que el PIN aparezca siempre dentro
de los 45 s.

## §8 — Primer emparejamiento real confirmado en campo, 29/11/2026

**Resultado confirmado con bond fresco: `bonded=true connected=true
subscribed=true`, tecla `up` enviada y aceptada
(`press_accepted=true release_accepted=true`) desde el mando Lovelace de HA.**
Documentado aquí por si el ciclo vuelve a fallar.

**Causa raíz real del fallo de ADB automático del add-on — SIN confirmar
arreglada.** El cliente `adb` nativo (paquete `android-tools` de Alpine)
dentro del contenedor es poco fiable contra este proyector concreto: el
`connect` se cuelga 5s completos y expira (`context deadline exceeded`),
aunque el puerto TCP 5555 esté abierto y alcanzable (confirmado con `nc`).
Se probó la hipótesis de que el servidor local `adb` (127.0.0.1:5037) no
persistía entre llamadas (`daemon not running; starting now` en casi cada
intento) y que el deadline del daemon mataba también al servidor recién
arrancado; **se añadió `adb start-server` en `run.sh` (v0.3.0) pero el
colgado persistió igual tras el fix**, así que esa no era la causa completa.
Descartado también: presión de memoria del host (6 GB libres, `free -m`
verificado). La diferencia observada es que la integración `androidtv`
nativa de HA (biblioteca Python `adb-shell`, sin binario `adb` nativo ni
servidor local) **sí completa el handshake de forma fiable** contra el mismo
dispositivo — apunta a un problema del propio binario `android-tools`/Alpine
en este entorno, no de la lógica de orquestación del daemon. Una solución
robusta probablemente requiere sustituir las llamadas al binario `adb` por
una implementación nativa en Go del protocolo ADB (trabajo pendiente, fuera
de alcance de esta sesión).

## §9 — Cliente ADB nativo en Go (v0.3.1), 29/11/2026

El cliente `adb` de Alpine (android-tools) se retira por completo. Nuevo
`adb_native.go`: implementación directa en Go del protocolo wire de ADB
(CNXN → AUTH RSA-SIGN(PKCS#1v1.5, SHA1) → OPEN "shell:<cmd>" →
WRTE/OKAY* → CLSE), sin subproceso, sin servidor `adb` local, una conexión
TCP fresca por llamada. Lee la clave ya autorizada en
`/data/.android/adbkey` (la misma que el binario CLI usaba); no genera
claves nuevas. `run.sh` ya no instala ni arranca nada relacionado con `adb`.

**Por qué:** el binario nativo seguía colgándose tras el fix de
`adb start-server` (§8) incluso con el servidor local ya corriendo —
descartada presión de memoria. La integración `androidtv` de HA (biblioteca
Python `adb-shell`, mismo protocolo, sin binario) nunca tuvo ese problema;
esto confirma que el fallo estaba en el binario/empaquetado `android-tools`
de este Alpine concreto, no en la lógica de reconexión del daemon.

**Validado offline:** `adb_native_test.go` levanta un adbd simulado en TCP
local (`127.0.0.1:0`) que ejercita el protocolo real de extremo a extremo
(CNXN/AUTH/OPEN/WRTE/CLSE) contra una clave RSA de usar y tirar, sin
verificar la firma (eso ya lo cubre la librería estándar de Go). Cubre: el
camino feliz, salida parcial antes de CLSE (el caso real de uiautomator
muriendo tras escribir el XML) y fallo de *handshake* reportado como
"device offline" para no romper el reintento `adbReconnect` existente.
**Sin verificar aún:** el cliente real contra el proyector físico — no se
ha reconstruido ni desplegado esta versión en HAOS todavía.

## §9.1 — Desplegado y probado contra el proyector real, 29/11/2026 (v0.3.2)

**El cliente nativo SÍ conecta y hace el handshake** (confirmado: subió
`adbCommandLimit` de 5s a 10s tras ver `read tcp ... i/o timeout` en los
primeros intentos a 5s; con 10s el patrón de fallo desapareció de los logs).
**No se pudo demostrar que el ADB nativo complete un alta de extremo a
extremo contra hardware real en esta sesión** porque, mientras se
diagnosticaba, la suscripción BLE (`subscribed`) empezó a **oscilar sola**
entre `true` y `false` en segundos, sin ninguna llamada ADB de por medio
(los logs no mostraban ninguna línea `HOGPD_ADB_*` durante esos ciclos).
Esto es un problema **distinto y más profundo** que el del cliente ADB:
parece ser el mismo `peer_rebond_suspected`/inestabilidad de suscripción ya
apuntada en otras partes de este documento (reconexiones BLE que no se
asientan). Se probó desactivar la integración `androidtv` nativa de HA
(para descartar de una vez el conflicto de sesión concurrente con ADB) y en
un momento se vio `HOGPD_HOGP_SUBSCRIBED`+`HOGPD_READY_FOR_KEYS`, pero
`subscribed` volvió a `false` segundos después sin reconexión ni comando
ADB visible en los logs — no es un efecto estable ni reproducible a
voluntad, y no se puede concluir que desactivar `androidtv` sea la causa
ni la cura. `androidtv` se reactivó al terminar la sesión.

**Estado honesto de cierre:** el transporte ADB nativo (§9) es código
correcto y probado offline, y en producción ya no se cuelga indefinidamente
(el ajuste de timeout bastó para eso). Pero el objetivo final —mando
estable y operable desde HA sin intervención— **sigue sin demostrarse
sostenido en el tiempo**: la suscripción BLE se cae por sí sola de forma
intermitente, con o sin ADB de por medio. Este es el próximo problema a
investigar, y es de BlueZ/GATT/Android, no del transporte ADB.

## §9.2 — Causa de la inestabilidad de suscripción: aislada, no es del daemon (29/11/2026)

**Hipótesis descartada con prueba limpia:** la integración `bluetooth`
nativa de Home Assistant (`config_entry 01KD3ZCQQ0A95JX51GA4CXXFHA`, mismo
adaptador `hci0`) se desactivó por completo durante 83 s de observación
continua: cero desconexiones, generación de enlace estable. Parecía
confirmar el conflicto de recursos... pero el siguiente ciclo de prueba reveló
el error de interpretación: el `MGMT_DISCONNECT`/`LOCAL_DISCONNECT_COMMAND`
que parecía venir de un tercero era en realidad **mi propio comando manual
`bluetoothctl disconnect`** emitido para forzar una reconexión de prueba —
no un proceso externo. `bluetooth` se reactivó al no encontrar más evidencia
que la respaldara.

**Causa real observada:** tras ese `bluetoothctl disconnect` manual +
reapertura de «Añadir mando», Android entró en un ciclo rápido de
`LINK CONNECTED → SMP PAIRING_REQUEST → DISCONNECTED reason=0x13` repetido
varias veces en segundos (generación 3→4→5→6) antes de **rendirse y dejar
de reintentar** (quedó en `connected=false` estable, sin más intentos, el
resto de la ventana de observación). Esto coincide con lo que §7.9 y otras
partes de este documento ya apuntaban: el re-pairing de Android sobre un
bond ya existente, disparado por «Añadir mando», es intrínsecamente
inestable en este firmware concreto (Android 6.0.1, MiProjLAS2) —
**no es un bug del daemon ni del transporte ADB**, es un comportamiento del
propio Android/BlueZ reconectando.

**No verificado en esta sesión (requiere intervención visual del
proyector, pospuesto sin respuesta del usuario):** si un **reemparejamiento
completo desde cero** (`bluetoothctl remove` + nuevo PIN) con todos los
fixes de esta sesión ya desplegados (ADB nativo + timeout 10s + fixes de
ventana) es consistentemente estable, tal como lo fue una vez al principio
de la sesión. Es la prueba pendiente más informativa para la próxima vez.

**Recomendación práctica para David:** si el mando deja de responder
(`subscribed: false` persistente), **no intentes forzar una reconexión
repetida con «Añadir mando»** sobre el bond existente — parece empeorarlo
(ciclo de pairing que acaba rindiéndose). En su lugar: `bluetoothctl remove
44:D5:F2:45:05:98` en la Pi y reemparejar de cero con `POST
/commission/start` (`pairing_method: adb` o `passkey`) + el PIN que
aparezca en pantalla (vía `POST /commission/pin` si el ADB nativo no lo
captura solo). El bond fresco demostró funcionar de extremo a extremo
sin intervención manual, como se vio al principio de esta sesión.

## §9.3 — Recuperación automática del vínculo (v0.4.0), 29/11/2026

A petición explícita: la recomendación manual de §9.2 ("borra el vínculo y
reempareja de cero") se automatizó por completo. `daemon_autorebond.go`
añade `maybeAutoRecoverStaleBond`, que corre en el supervisor de 1s junto a
`maybeStartAddRemote` y reutiliza el detector de *reconnect-storm* que ya
existía (`observability().storm`, antes solo pausaba el anuncio). Cuando
dispara con un bond existente, `adb_target` configurado, sin ventana de alta
abierta y respetando un cooldown de 5 minutos: borra el vínculo
(`org.bluez.Adapter1.RemoveDevice`, equivalente a `bluetoothctl remove`,
único lugar del código que lo hace) y abre una ventana ADB nueva —
`startCommission`/`StartCommission` ya leen el PIN solos vía el cliente ADB
nativo, cerrando el ciclo sin ningún humano de por medio.

Es la **única excepción deliberada** a la regla "nunca se borran vínculos
desde Go" que gobierna el resto del código; está detrás de un flag opt-in
(`--auto-rebond`, expuesto como `auto_rebond: true` por defecto en
`config.yaml`, solo activo si `adb_target` está configurado) para que quien
no lo quiera pueda desactivarlo con una opción, no editando código.

**Probado:** la lógica de activación (9 tests en
`daemon_autorebond_test.go`: opt-out, sin `adb_target`, sin storm, sin bond,
ventana ya abierta, cooldown respetado/expirado, fallo de borrado no abre
ventana, éxito limpia el historial de storm antes de comisionar). **Sin
probar aún:** el ciclo completo contra el proyector real (requiere que la
suscripción vuelva a oscilar de forma natural, o forzarlo con
`bluetoothctl disconnect` + «Añadir mando» repetido, que es precisamente lo
que se evitó hacer al cierre de la sesión anterior por falta de confirmación
del usuario). Próxima sesión: desplegar v0.4.0 y, la próxima vez que el
mando se quede en `subscribed: false` sostenido, confirmar en los logs que
`HOGPD_AUTO_RECOVERY_START` → `HOGPD_BOND_REMOVED` →
`HOGPD_AUTO_RECOVERY_COMMISSION_STARTED` aparecen solos, sin intervención.

**Vía de emergencia que sigue disponible si el cliente nativo también
fallara:** usar la integración `androidtv` ya existente para (a) disparar
`am start -a com.xiaomi.mitv.settings.ADD_REMOTE` vía
`androidtv.adb_command`, (b) leer el PIN en pantalla con el mismo
`adbDumpCommand` de uiautomator que usa el daemon, y (c) entregarlo vía
`POST /commission/pin` (`rest_command.hogpd_commission_pin`).

**Reconexión a un bond ya existente sin pasar por «Añadir mando»: no
subscribe.** Tras reiniciar el add-on con un bond ya existente, BlueZ
reconecta (`connected=true`) pero Android no vuelve a escribir el CCCD de
suscripción del informe HID (`subscribed` se queda en `false`
indefinidamente) salvo que se abra «Añadir mando» de nuevo. Cada reinicio del
add-on recrea el servidor GATT en memoria desde cero, reseteando el estado
del CCCD a "no suscrito"; Android, que recuerda el bond, no repite la
escritura de suscripción por sí solo sin el asistente de alta. Pendiente:
decidir si esto requiere reemparejar siempre tras cada reinicio del add-on,
o si hay una forma de forzar la resuscripción (p. ej. indicación
`Service Changed`).

**Hallazgo colateral:** `hassio.addon_stdin` **no llega** al daemon en este
add-on (s6 no hereda el stdin del contenedor al servicio `legacy-services`),
confirmando lo que ya advertía este documento como "no verificado dentro de
HAOS". `POST /commission/pin` es la vía fiable para entregar el PIN desde
HA Core.

**Vínculo asimétrico observado una vez:** tras un primer intento de PIN que
pudo llegar tarde a una ventana ya cerrada, nuevas conexiones se cortaban
inmediatamente (`LINK DISCONNECTED reason=0x13`) sin siquiera pedir PIN. Se
resolvió con `bluetoothctl remove <peer>` en la Pi (sin tocar nada en el
proyector) y reemparejando de cero.

## 10. ADB por HA: adbd de una sola sesión (2026-12-12, 0.4.3)

El adbd del MiProjLAS2 (Android 6.0.1) atiende una sola sesión TCP. La
integración `androidtv` de HA la mantiene siempre, así que el cliente nativo
de hogpd recibía `device offline ... i/o timeout` y nunca leía el PIN.
Comprobado: con la integración descargada el CNXN respondía `AUTH` al
instante; con ella cargada no respondía.

Arreglo: opción `ha_adb_entity` (p. ej. `media_player.android_tv_192_168_1_199`).
Los comandos shell se retransmiten por `androidtv.adb_command` (Supervisor
proxy, requiere `homeassistant_api: true`). Validado en campo: ADDREMOTE_OK al
primer intento, PASSKEY_FOUND en ~3,5 s, bond y suscripción HOGP completados.

## §10.1 — Pérdida de vínculo por agotamiento de instancias de advertising (12/12/2026, 17:29 CET)

**Síntoma:** el mando dejaba de responder teclas; `GET /state` mostraba `connected: false, subscribed: false, blocked: "link_not_tracked"` con el bond intacto (`bonded: true`, confirmado también con `bluetoothctl info` → `Bonded: yes`).

**Causa real (confirmada en logs, no especulación):** `ha apps logs a8434a44_hogpd` mostraba, en bucle:
```
HOGPD_ADVERTISING_FLAGS_FALLBACK reason= cannot allocate memory
HOGPD_ADVERTISING_FAILED cannot allocate memory
HOGPD_BLOCKED reason=not_subscribed
HOGPD_SUBSCRIPTION_STALE
```
intercalado con el proyector mandando `SMP PAIRING_REQUEST` repetidos (io_cap=KeyboardDisplay, bonding=1) en vez de reconectar directo al bond existente, cada uno cortado en milisegundos (`DISCONNECTED reason=0x13`). `free -m` en el host mostraba RAM de sobra (3.3GB libres): el "cannot allocate memory" no es RAM del sistema, es `MGMT_STATUS_NO_RESOURCES` del controlador Bluetooth al pedir Add Advertising (opcode 0x0054) mientras la instancia de advertising previa seguía reservada — probablemente porque el Remove Advertising del ciclo anterior no había drenado a tiempo en medio del churn de reconexión que el propio proyector generaba.

**Arreglo de campo inmediato:** `ha apps restart a8434a44_hogpd` (solo el add-on, nunca `bluetooth.service` ni HAOS). Verificado: bond conservado, reconexión y suscripción en ~10s, tecla real aceptada.

**Arreglo de código (0.4.14):** `addAdvertising` en `hogpd.go` ahora reintenta una vez: si el primer Add Advertising falla (con o sin el fallback de flags legacy), emite un Remove Advertising (0x003f) sobre la misma instancia para soltar lo que el controlador tuviera retenido, y vuelve a intentar el Add una sola vez antes de rendirse y loguear `HOGPD_ADVERTISING_FAILED` como antes. Nuevo log intermedio: `HOGPD_ADVERTISING_RETRY reason=...`. Cubierto por `TestAddAdvertisingRetriesOnceAfterStuckInstance` y `TestAddAdvertisingGivesUpAfterOneRetry` en `daemon_advertising_retry_test.go`, usando el nuevo hook de test `addAdvertisingAttempt` (mismo patrón que `withdrawAdvertising`) para no requerir una toma HCI real. No reintenta más de una vez: un controlador genuinamente sin recursos debe seguir fallando visible, no entrar en un bucle silencioso.

**Sin resolver (pendiente):** por qué el proyector manda `PAIRING_REQUEST` repetidos en vez de reconectar directo — puede ser el origen real de la cascada. Si vuelve a ocurrir con 0.4.14 instalada, comprobar primero si el nuevo retry evitó el bloqueo (buscar `HOGPD_ADVERTISING_RETRY` seguido de `HOGPD_ADVERTISING_ON` en los logs) antes de reiniciar el add-on a mano.


## §10.2 — Recuperación más rápida: actuar en el fallo de SMP, no esperar al storm completo (0.4.15, 13/12/2026)

Con el proyector rooteado (TWRP/Magisk, confirmado por David) se extrajo `/data/misc/bluedroid/bt_config.xml` y la captura `btsnoop_hci_last.cfa` (vía `su -c gzip|base64` a través de `androidtv.adb_command` de HA, sin necesitar un ADB nuevo autorizado desde fuera). Decodificada con `tshark`, la secuencia exacta del fallo es:

```
Pi → Proyector:  Security Request (Bonding, MITM, SecureConnection)
Proyector → Pi:  Pairing Request   (pide emparejar de cero)
Pi → Proyector:  Pairing Failed: Pairing Not Supported
```

Confirma de forma definitiva (no por inferencia) que el lado que pierde la clave es siempre el **proyector**: la Pi reutiliza correctamente su LTK con un `Security Request` normal; el proyector, en vez de cifrar con la suya, pide un `Pairing Request` nuevo — señal de que su copia de la clave ya no es válida; la Pi rechaza ese intento porque considera el vínculo vigente. No se encontró el disparador exacto de por qué el proyector pierde su LTK (los tombstones de ese día eran solo `ip`/`grep` con SIGPIPE de comandos de diagnóstico propios, no crashes de Bluetooth reales).

Como el disparador en el proyector sigue sin poder arreglarse (firmware sin soporte, sin OTA disponible), el margen de mejora real está en **la velocidad de reacción de la Pi**: antes, `maybeAutoRecoverStaleBond` solo actuaba cuando el detector de storm completaba `stormWindow` (3) ciclos completos de conexión/desconexión corta + `stormCooldown` (30s) — en el incidente real tardó varios minutos en dispararse. La captura HCI confirma que la señal `peer_rebond_suspected` (ya expuesta en `GET /state`: `recentSMP>=2` SMP events sin llegar a suscribirse) es la MISMA evidencia, pero disponible mucho antes.

0.4.15 añade esa vía rápida en `maybeAutoRecoverStaleBond`: actúa también con `recentSMP>=4` (dos ciclos completos Request+Failed, el doble del umbral informativo de `GET /state`, precisamente porque aquí la acción es borrar el vínculo de forma automática e irreversible — un solo intercambio fallido no es evidencia suficiente, igual que ya exigía el detector de storm). Log nuevo: `HOGPD_AUTO_RECOVERY_START reason=peer_rebond_suspected` (antes solo `reason=reconnect_storm`). Cubierto por tests nuevos en `daemon_autorebond_test.go` (`TestMaybeAutoRecoverStaleBondActsOnPeerRebondSuspectedBeforeFullStorm`, `TestMaybeAutoRecoverStaleBondIgnoresSingleSMPRoundTrip`, `TestMaybeAutoRecoverStaleBondIgnoresSMPAfterSubscription`).

**Resultado esperado:** la recuperación automática debería notarse en segundos/menos de un minuto en vez de varios minutos, sin ningún cambio de comportamiento para el usuario (apagar/encender sigue exactamente igual) ni riesgo nuevo (mismo umbral de evidencia que ya usa el storm, solo una vía de detección más rápida para el mismo tipo de evidencia).

