# Mando Bluetooth Xiaomi (HOGP)

Add-on experimental para **Home Assistant OS de 64 bits (aarch64)**. Se presenta como un mando BLE HID para el Xiaomi MiProjLAS2 y mantiene el servicio activo en segundo plano. Permite enviar teclas verificadas y abrir una ventana de emparejamiento sin reiniciar Home Assistant.

> **Estado actual:** el add-on se construye y arranca en HAOS. **Validado en campo (29-11):** un emparejamiento fresco completa vínculo, suscripción HID y envío de teclas de extremo a extremo. **Sin confirmar:** la reconexión automática tras un reinicio del add-on (el ADB nativo del contenedor es poco fiable, y reconectar a un bond ya existente sin pasar por «Añadir mando» no restaura la suscripción). El modo `justworks` sigue sin validar.

## Qué ofrece

- **Mando BLE HID:** flechas, selección, volumen y menú.
- **Tres opciones de alta:** `passkey` (código en pantalla), `adb` (lectura automática del código) y `justworks` (sin autenticación; experimental y menos seguro).
- **Funcionamiento continuo:** arranque automático con Home Assistant y anuncio BLE cuando corresponde.
- **API local:** consultar estado, enviar teclas y abrir ventanas de emparejamiento.
- **Protecciones:** no borra vínculos Bluetooth salvo el caso explícito de `auto_rebond` (ver abajo); la tecla de encendido está deshabilitada.

## Requisitos

- Home Assistant OS aarch64 con Bluetooth disponible.
- Dirección Bluetooth del proyector para configurar `peer`.
- Para `adb`: depuración ADB por red, dirección `IP:puerto` y autorización de la clave ADB del add-on. La reconexión ADB automática está pendiente de corrección/validación.

El add-on requiere acceso al bus Bluetooth y permisos elevados en el host. Es software experimental: instálalo solo si confías en el proyecto.

## Instalación y configuración

1. En la tienda de add-ons, añade el repositorio `https://github.com/davogr80/xiaomi-projector-ble-ha`.
2. Instala **Mando Bluetooth Xiaomi (HOGP)**.
3. Configura las opciones:

| Opción | Configuración |
|---|---|
| `peer` | Dirección Bluetooth del proyector (obligatoria). |
| `commission` | Abre una ventana de emparejamiento al iniciar. Déjala desactivada para el uso normal; actívala solo si vas a emparejar al arrancar. |
| `commission_window` | Duración de esa ventana inicial, en minutos (1–60; predeterminado 5). |
| `pairing_method` | `passkey`, `adb` o `justworks`. `passkey` es la opción inicial más prudente; `justworks` no autentica el vínculo. |
| `adb_target` | Dirección `IP:puerto` del proyector, necesaria para `adb` (normalmente puerto 5555). |
| `auto_rebond` | Por defecto `true`. Requiere `adb_target`. Si la reconexión con el vínculo existente entra en un ciclo de varios enlaces cortos seguidos, el daemon borra ese vínculo y vuelve a emparejar solo (lee el PIN por ADB), sin intervención humana. Pon `false` si prefieres que nunca borre un vínculo. |
| `token` | Clave opcional para proteger las peticiones de escritura a la API local. |

**Importante:** `commission: true` abre una ventana de alta en cada arranque del add-on. Déjalo en `commission: false` para el uso normal; usa `POST /commission/start` cuando quieras abrir una ventana puntual sin reiniciar. La configuración activa observada en HA tiene `commission` habilitado y una ventana de 10 minutos; cámbiala desde las opciones del add-on cuando ya no necesites altas automáticas al arrancar.

4. Guarda y arranca. Para el funcionamiento normal se requiere un vínculo BLE existente. Abre una ventana de alta solo cuando vayas a emparejar.

### Métodos de emparejamiento

- **Passkey:** el proyector muestra un código que una persona debe entregar al daemon cuando se solicite. Es autenticado, pero requiere intervención humana en cada solicitud.
- **ADB:** abre «Añadir mando» (solo mientras una ventana de alta esté activa) y lee el código de la pantalla con un **cliente ADB nativo en Go** (sin binario `adb`, sin servidor local — ver `docs/field-notes.md` §9). Requiere que Android confíe en la clave ADB ya persistida en `/data/.android/adbkey`. **El emparejamiento fresco se validó en campo el 29-11-2026 con el binario `adb` de Alpine** (bond+suscripción+teclas de extremo a extremo); el cliente nativo que lo sustituye **aún no se ha probado contra el proyector real**, solo con un adbd simulado en tests. Si falla, el PIN se puede leer y entregar manualmente vía `androidtv.adb_command` + `POST /commission/pin` — ver `docs/field-notes.md` §8.
- **Just Works:** no usa código y crea un vínculo sin autenticación. Su funcionamiento depende de la negociación Bluetooth del proyector; no se ha probado en el hardware real. No usar como método habitual.

## API local

La API escucha en `127.0.0.1:8765`; no expongas ese puerto a la red. Si configuras `token`, incluye la cabecera `X-Hogpd-Token` en las peticiones de escritura.

| Ruta | Función |
|---|---|
| `GET /state` | Consultar el estado del mando y el enlace. |
| `POST /key` | Enviar `right`, `left`, `up`, `down`, `select`, `volume_up`, `volume_down` o `menu`. |
| `POST /commission/start` | Abrir una ventana de alta eligiendo `pairing_method`; duración opcional de 1–3600 segundos (predeterminada 300). |
| `POST /commission/pin` | Entregar el código de Passkey mientras el daemon lo solicita. |
| `POST /quiet` | Pausar temporalmente el anuncio BLE. |

`POST /commission/start` activa temporalmente el modo de emparejamiento. Úsalo solo cuando quieras iniciar una prueba de alta.

## Limitaciones

- El build y el arranque del add-on están verificados; eso no prueba que el proyector se reconecte automáticamente tras reiniciarse.
- ADB no encontró el dispositivo durante el último intento de autoapertura de «Añadir mando».
- `justworks` tiene cobertura de código, pero no una prueba real con el proyector.
- Encendido y apagado no están disponibles como teclas del mando.

Para el historial y las pruebas de campo, consulta [`docs/field-notes.md`](../docs/field-notes.md) y [`docs/pairing-recovery.md`](../docs/pairing-recovery.md).

## Recuperación automática (`auto_rebond`)

Si el proyector deja de responder (`subscribed: false` sostenido) por un
ciclo de reconexión inestable con el vínculo existente, el daemon ya no
requiere que un humano borre el vínculo a mano: detecta el mismo patrón que
ya usaba para pausar el anuncio (`reconnect-storm`: varios enlaces de menos
de 2s seguidos) y, si `auto_rebond: true` (por defecto) y `adb_target` está
configurado, borra el vínculo (`org.bluez.Adapter1.RemoveDevice`, igual que
`bluetoothctl remove`) y abre una ventana de alta ADB nueva, leyendo el PIN
de la pantalla él mismo. Logs: `HOGPD_AUTO_RECOVERY_START`,
`HOGPD_BOND_REMOVED`, `HOGPD_AUTO_RECOVERY_COMMISSION_STARTED` (o
`_FAILED`/`_REMOVE_FAILED` si algo no sale bien). Un cooldown de 5 minutos
entre intentos evita un bucle si el proyector está simplemente apagado o
inalcanzable. **Sin verificar aún contra el proyector real** — ver
`docs/field-notes.md` §9.3.

## Mando en Home Assistant (Lovelace)

El ejemplo [`ha-remote.example.yaml`](ha-remote.example.yaml) crea un `script.proyector_mando` con las teclas BLE verificadas (`up`, `down`, `left`, `right`, `select`, `menu`, `volume_up`, `volume_down`), reutiliza `script.proyector_encender_ble` (encendido) y `script.proyector_apagar` (apagado ADB), y añade `back`/`home` por ADB directo. Incluye una sección Lovelace tipo grid con un botón por acción. Fusiona sus secciones `rest_command`/`script` con las que ya tengas en `configuration.yaml` y copia `lovelace_section` dentro de una vista de tu dashboard.

**Reconexión sin vínculo:** si `/key` devuelve `bond_missing`/`not_subscribed`, el mando no puede enviar teclas hasta que exista un vínculo activo: usa `POST /commission/start` (o `pairing_method: adb` con una ventana de alta activa) para que el daemon vuelva a abrir «Añadir mando» y complete el alta. No hay reconexión instantánea sin PIN: ver `docs/field-notes.md` § «Reconexión sin PIN».
