# Xiaomi MiProjLAS2 como receptor de un segundo mando BLE

Copia técnica del experimento con una Raspberry Pi 5 (HAOS / BlueZ) y un Xiaomi MiProjLAS2 (Android 6.0.1). La Pi se empareja **con su propia dirección Bluetooth y con el código que muestra el Xiaomi**. El mando físico se conserva. No usar esta herramienta sobre dispositivos ajenos ni sobre una pareja que ya funciona.

## Estado comprobado

- El Xiaomi descubre la Pi como mando y se conecta por BLE. En el montaje probado, un anuncio conectable cada 40 ms permitió que pasase el filtro de proximidad. Se conservó el perfil GATT de prueba.
- Un agente temporal BlueZ `KeyboardDisplay` recibe `RequestPasskey`. Al mantener la solicitud abierta, el Xiaomi muestra el código. El operador lo introduce en una ventana local enmascarada del Mac; el código viaja por la entrada estándar de SSH y no queda en argumentos, ficheros ni logs.
- En la prueba del 27 de noviembre de 2026, Android confirmó `BOND_BONDED` y BlueZ siguió mostrando el Xiaomi en `bluetoothctl devices Paired` después de terminar el agente. El operador vio los dos dispositivos conectados en el menú del Xiaomi. Es evidencia de emparejamiento, no de que Android acepte eventos HID de la Pi.
- Este repositorio conserva una variante parametrizada del agente y del diálogo que se usaron en la prueba. La preparación del acceso administrativo y la apertura de la pantalla de emparejamiento se hacen aparte. No contiene el vínculo, códigos, claves, firmware, capturas, registros brutos ni la lógica de encendido experimental.

## Compilar

Requisitos: Go 1.26.4, macOS con herramientas Swift, Python 3.9+, y una Pi ARM64 con BlueZ y adaptador integrado `hci0`. Para el ensayo hace falta acceso SSH administrativo previamente autorizado **al host que puede registrar GATT y anuncios en BlueZ**, no a cualquier contenedor. El proyecto no abre SSH ni instala servicios.

```sh
mkdir -p .build
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o .build/hogp-local-pair .
swiftc mac/XiaomiPairPrompt.swift -o .build/XiaomiPairPrompt
```

| Variable | Uso |
|---|---|
| `XIAOMI_BLE_PEER` | Dirección Bluetooth del **proyector**, confirmada localmente. No confundir con su IP, la MAC de la Pi o la del mando original. |
| `PI_SSH_TARGET` | Alias SSH ya configurado por el operador, con host verificado y una identidad autorizada. |

Copia `.env.example` a `.env`, sustituye ambos valores y conserva ese fichero solo en local. La herramienta no lee archivos de claves ni modifica `known_hosts`.

```sh
set -a; . ./.env; set +a
python3 mac/pair.py --check-config
```

## Ensayo opcional de emparejamiento

Solo si no existe ya el vínculo. En el Xiaomi, abre **Añadir mando**. En el Mac, ejecuta `python3 mac/pair.py` y pulsa **Empezar**. Escribe el código del intento activo cuando aparezca el diálogo del Mac. No pegues códigos en el chat, terminal, `.env` o capturas. Si no aparece, cancela en lugar de adivinar. El agente acepta una sola solicitud del proyector indicado; no se relaja el método de autenticación.

`PI_PAIRED_PEER` significa que BlueZ ve el equipo emparejado. Confirma en el Xiaomi que aparece la Pi junto al mando original. Tras el ensayo, comprueba `Powered: yes`, `Pairable: no`, y cero anuncios de prueba; no elimines el vínculo ni reinicies el Bluetooth para verificarlo. El puerto de depuración del host debe quedar cerrado si se abrió por separado para esta sesión.

## Siguiente objetivo: controlar el proyector desde Home Assistant

1. Reusar el vínculo sin volver a emparejar: servir GATT con el mismo adaptador y la misma identidad; observar reconexión, cifrado y suscripción al informe HID. Confirmar que Android registra la Pi como entrada.
2. Enviar una sola pulsación inocua, por ejemplo una flecha en el menú, seguida de su liberación. Verificar el evento de entrada y el cambio visible sin usar ADB para simular esa tecla. Si Android no suscribe, resolver primero el mapa y las referencias de informe.
3. Solo tras probar la tecla, exponer un servicio local y acotado a HA. Validar una acción desde HA de extremo a extremo antes de probar Power. Mantener el apagado ADB como alternativa y no tocar el enchufe.

El encendido BLE existente es un flujo separado del control HID. El apagado BLE y las teclas desde HA todavía no están implementados ni verificados.
