# Recuperación independiente del vínculo BLE — MiProjLAS2

Estado revisado: 2026-11-28. Procedimiento separado del ensayo físico; leerlo y ejecutar pruebas offline no inicia Bluetooth, no llama servicios de Home Assistant y no borra vínculos.

## Alcance y límites de seguridad

- El peer de interés es el segundo mando BLE presentado por la Raspberry Pi. El mando Xiaomi original queda fuera de alcance: no leer, modificar ni retirar su vínculo.
- El usuario confirma que actualmente no hay vínculo en el proyector. En la comprobación de solo lectura de hoy, `media_player.android_tv_192_168_1_199` estaba `idle`, con respuesta ADB disponible; el texto de `dumpsys bluetooth_manager` (1.839 caracteres) no contenía líneas coincidentes con el peer. La ausencia en ese volcado, por sí sola, no prueba ausencia de todos los bonds: no se debe usar como única evidencia.
- El arnés vuelca la pantalla a un fichero temporal en el proyector y extrae del nodo del diálogo un único PIN de seis dígitos. El comando borra el fichero al salir y devuelve solo los dígitos. Cuando se usa Home Assistant, el wrapper sobrescribe `adb_response` con `echo CLEARED` tras leerlo. La sobrescritura del atributo no borra el historial que ya haya registrado Recorder.
- `xiaomi_pair_local.py` elimina automáticamente antes de emparejar la entrada previa del peer del lado BlueZ de la Pi (`bluetoothctl remove <peer>`), si aparece como `Paired`. David autorizó esta retirada; la MAC se valida con regex y solo se toca esa dirección. Nunca amplíes la limpieza a otros peers.
- Este runbook no ordena emparejar, enviar teclas ni actuar sobre la alimentación. El ensayo de Power es una prueba diferente y queda fuera del procedimiento de recuperación.

## Estado técnico conocido

El alta automática se probó previamente: el 2026-11-27 el asistente leyó el PIN de la pantalla y lo entregó al proceso local; en una prueba posterior se completó la suscripción HOGP y se recibió una tecla real en Android. Eso no prueba que el vínculo actual exista ni que el flujo del add-on actual complete el alta. El intento mediante `hassio.app_stdin` devolvió HTTP 200, pero después el daemon registró `HOGPD_PASSKEY_NOT_SUBMITTED`; por tanto, la recepción del PIN por ese camino no está demostrada. La lectura automática del PIN desde ADB del propio daemon también sigue sin verificarse de extremo a extremo.

La última revisión local de la configuración no encontró `.env` en el repositorio ni las variables requeridas en `~/.hermes/.env`: `PI_LAN_HOST`, `PI_BLE_ADDR`, `XIAOMI_BLE_PEER`, `ANDROID_ADB_TARGET` y `PI_SSH_KEY`. La conexión ADB directa desde el Mac se había observado `offline`; el acceso ADB fiable era a través de la integración Android TV de Home Assistant. El arnés local actual no es ejecutable hasta reponer sus prerrequisitos de forma segura y resolver esa ruta ADB. No pegues valores secretos en el repositorio o en el chat.

## 1. Pruebas offline (sin dispositivos)

Desde la raíz del repositorio:

```sh
python3 -S -m unittest -v test_xiaomi_pin
python3 -m unittest -v test_xiaomi_pin test_xiaomi_bond_state test_xiaomi_pair_safety \
  test_xiaomi_restart_recovery test_xiaomi_trial test_xiaomi_pair_power test_artifact_check
```

La primera orden ejecuta el filtro de pantalla con un `uiautomator` simulado. Cubre códigos con espacios, ceros iniciales, candidatos ambiguos, el descarte de nodos ajenos al diálogo y el borrado del fichero temporal tras un fallo. La segunda incluye el parseo de `dumpsys`, la barrera de vínculo sin efectos en el dispositivo, la ausencia de llamadas Binder privilegiadas, el flujo del ensayo y los artefactos. Las pruebas Go son otra suite offline (`go test -race ./...` desde la raíz del módulo).

## 2. Preflight de solo lectura para un futuro ensayo físico

Antes de ejecutar el pairing, deben cumplirse todos estos puntos:

1. La retirada del vínculo obsoleto del peer en la Pi está autorizada y es automática; sigue siendo obligatorio no tocar otros peers ni el mando original.
2. Confirmar la identidad del proyector (`MiProjLAS2`), el peer exacto de la Pi y el estado de Bluetooth del host mediante una comprobación de solo lectura. No inferir el estado del proyector a partir de `Bonded: yes` en la Pi: son almacenes distintos.
3. Disponer del artefacto `.build/hogp-local-pair` generado desde el código revisado y de su validación ELF/hash. Usar acceso administrativo SSH ya autorizado y verificado con `StrictHostKeyChecking=yes`; no importar claves ni abrir servicios temporales como parte de un preflight.
4. Confirmar una ruta ADB fresca para el proyector. El dato de `adb_response` debe corresponder a una consulta nueva, no a una respuesta almacenada tras abrir el diálogo. No asumir que `adb connect` desde el Mac funciona mientras figure `offline`.
5. Comprobar `Powered: yes`, `Pairable: no`, que no haya anuncios de prueba activos y que no haya clientes BLE ajenos usando el adaptador de la Pi. Mantener intacto el mando original.

Si cualquier precondición falla o la identidad de un peer no es inequívoca, detenerse sin retirar bonds ni probar un método alternativo a ciegas.

### Reinicio manual de Bluetooth (única vía disponible)

En este firmware (MiProjLAS2, Android 6.0.1) los métodos Binder que usa `service call bluetooth_manager` para desactivar y activar el adaptador exigen el permiso `BLUETOOTH_ADMIN`; el UID del shell no lo tiene y `BluetoothManagerService` deniega la llamada. Por eso el arnés ya no intenta el ciclo automático (se eliminaron `restart_android_bluetooth` y sus ayudas) y `XIAOMI_BT_RESTART` solo provoca `BT_RESTART_AUTOMATIC_UNAVAILABLE`. Un `BT_RESTART_DENIED` no era recuperable y el intento podía dejar el adaptador apagado.

Recuperación manual, sin ADB ni scripts:

1. En el proyector, Ajustes → Bluetooth: desactivar y volver a activar. No emparejar desde ahí.
2. Volver a «Añadir mando» y esperar a que la pantalla quede lista.
3. Repetir `python3 xiaomi_pair_local.py`; el preflight (`ANDROID_BOND_BEFORE`) debe dejar de mostrar `IN_PROGRESS`.

Si el estado sigue siendo `IN_PROGRESS`, no se reintenta automáticamente: el arnés imprime `BT_RESTART_MANUAL_REQUIRED` (salida 16) para pedir un ciclo manual en Ajustes → Bluetooth. El ciclo no borra bonds; un estado `STALE` no se soluciona apagando/encendiendo el adaptador y requiere eliminar el vínculo obsoleto concreto en la configuración Bluetooth del proyector. Si el stack está BUSY sin conexiones LE, imprime la misma guía manual (salida 19); si el recuento LE final no se pudo observar, informa `LE_ACTIVITY_UNKNOWN` (salida 24) en vez de asumir cero. Un fallo terminal de `createBond` sin BUSY se informa aparte como `ANDROID_CREATEBOND_FAIL_NO_BUSY` (salida 25) y no se confunde con `ANUNCIO_NO_CONFIRMADO` (salida 3).

## 3. Ensayo físico de pairing (separado, no ejecutado en esta revisión)

El procedimiento soportado en el checkout es `python3 xiaomi_pair_local.py`, con el artefacto de pairing compilado y su configuración local segura completa. Este flujo abre el asistente «Añadir mando», lee el código mostrado mediante ADB y lo entrega al proceso; no debe imprimirlo. El lanzador hace comprobaciones previas y retira en la Pi solo la entrada previa del peer exacto antes de volver a emparejar; el vínculo de Android se comprueba con un `dumpsys bluetooth_manager` de solo lectura antes de tocar BlueZ. No hay reinicio automático de Bluetooth: `XIAOMI_BT_RESTART=1` se ignora y solo imprime `BT_RESTART_AUTOMATIC_UNAVAILABLE` (ver §2).

**Criterio de éxito:** verificar por separado el nuevo bond en Android y en BlueZ, y la suscripción HOGP cuando proceda. Un exit code cero, una respuesta HTTP 200, `Bonded: yes` solo en la Pi o `HOGP_SUBSCRIBED` por sí solos no demuestran que ambos extremos compartan el vínculo ni que Android reciba teclas. No enviar Power para validar pairing; la tecla de prueba solo se considera recibida cuando Android registra el evento BLE correspondiente. Si el objetivo es recuperación del vínculo únicamente, parar tras confirmar bond bilateral y suscripción, sin iniciar una prueba de alimentación.

Este ensayo no se ha ejecutado en la revisión actual. La revisión fue documental y de solo lectura: no se llamó a `hassio.app_stdin`, no se reinició el add-on, no se modificó el estado Bluetooth y no se borraron vínculos.

## Pendientes que no deben confundirse con un éxito

- Verificar el estado del bond del lado Android con una consulta completa y actual, no solo por ausencia del peer en un volcado de `dumpsys`. El arnés solo acepta como estado actual lo que diga ese volcado; si no es concluyente informa `UNKNOWN` y no usa transiciones de logcat, porque pueden ser antiguas o haber perdido la retirada en el buffer circular.
- Resolver prerrequisitos locales faltantes y el acceso ADB fresco antes del siguiente ensayo físico.
- Verificar de extremo a extremo el suministro del PIN por `app_stdin` o por lectura directa del daemon; HTTP 200 no es prueba de aceptación.
- Investigar el bloqueo `HOGPD_BLOCKED reason=bluez_restarted` y el fallo de suscripción/advertising antes de atribuir el problema a un bond inexistente.
- No publicar ni subir cambios del repositorio sin autorización expresa.
