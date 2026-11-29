package main

import (
	"os"
	"regexp"
	"testing"
)

// The add-on is a packaging skeleton, but its version and privileges must not
// drift from the daemon it ships. These checks are pure file reads: no Docker,
// no YAML parser, no hardware.

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return string(b)
}

func requireMatch(t *testing.T, text, pattern, what string) {
	t.Helper()
	if !regexp.MustCompile(pattern).MatchString(text) {
		t.Fatalf("%s: no coincide con %q", what, pattern)
	}
}

func TestAddonConfigIsProvisionalAndMatchesDaemon(t *testing.T) {
	cfg := readRepoFile(t, "addon-hogpd/config.yaml")

	// The version must be the same one /state reports, and a valid add-on
	// version (semver only: no "-provisional" suffix).
	requireMatch(t, daemonVersion, `^[0-9]+\.[0-9]+\.[0-9]+$`, "semver del daemon")
	requireMatch(t, cfg, `(?m)^version: "`+regexp.QuoteMeta(daemonVersion)+`"$`, "version del add-on")
	requireMatch(t, cfg, `(?m)^slug: "hogpd"$`, "slug")
	requireMatch(t, cfg, `(?m)^startup: services$`, "startup")
	requireMatch(t, cfg, `(?m)^init: false$`, "s6 debe ser PID 1")
	if regexp.MustCompile(`(?m)^host_pid:\s*true\s*$`).MatchString(cfg) {
		t.Fatal("s6 requiere el espacio de PID privado del contenedor")
	}
	requireMatch(t, cfg, `(?m)^\s+- aarch64$`, "arch")
	// Camino A de Codex: red y D-Bus del host, más privilegios amplios.
	requireMatch(t, cfg, `(?m)^host_network: true$`, "host_network")
	requireMatch(t, cfg, `(?m)^host_dbus: true$`, "host_dbus")
	requireMatch(t, cfg, `(?m)^full_access: true$`, "full_access")
	requireMatch(t, cfg, `(?m)^privileged:\n  - NET_ADMIN\n  - NET_RAW$`, "capacidades de HCI")
	requireMatch(t, cfg, `(?m)^  token: password\?$`, "token opcional en el esquema")
	// Commissioning must stay opt-in and off by default.
	requireMatch(t, cfg, `(?m)^\s+commission: false$`, "commission por defecto")
	requireMatch(t, cfg, `(?m)^  pairing_method: passkey$`, "método de alta predeterminado")
	requireMatch(t, cfg, `(?m)^  pairing_method: list\(passkey\|justworks\|adb\)$`, "métodos de alta admitidos")
	requireMatch(t, cfg, `(?m)^  adb_target: str$`, "destino ADB configurable")
	// Sin `stdin: true` el Supervisor rechaza addon_stdin ("does not support
	// writing to stdin") y el PIN no tiene vía de entrega sin red.
	requireMatch(t, cfg, `(?m)^stdin: true$`, "stdin habilitado para app_stdin")
	if regexp.MustCompile(`(?m)^description: ".*(validado|probado en campo)`).MatchString(cfg) {
		t.Fatal("la descripción no debe afirmar validación en campo")
	}
	requireMatch(t, cfg, `(?i)sin validar en campo`, "descripción honesta")
}

func TestAddonDockerfileAndRunScript(t *testing.T) {
	dockerfile := readRepoFile(t, "addon-hogpd/Dockerfile")
	// El Dockerfile es multi-stage: el contexto de build de Supervisor es
	// addon-hogpd/ (sin go.mod ni *.go), así que el stage builder clona el
	// propio repo de GitHub y compila ahí, en vez de depender de un COPY
	// local de un binario pre-compilado.
	requireMatch(t, dockerfile, `git fetch --depth 1 "\$\{REPO_URL\}" "\$\{REPO_REF\}"`, "checkout remoto en el builder")
	requireMatch(t, dockerfile, `git checkout --detach FETCH_HEAD`, "checkout de la referencia solicitada")
	requireMatch(t, dockerfile, `(?m)^ARG BUILD_VERSION=`+regexp.QuoteMeta(daemonVersion)+`$`, "versión por defecto para Docker")
	requireMatch(t, dockerfile, `grep -Fxq "const daemonVersion = \\"\$\{BUILD_VERSION\}\\"" daemon_runtime\.go`, "versión del código remoto")
	requireMatch(t, dockerfile, `(?m)^RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build`, "build arm64 en el builder")
	requireMatch(t, dockerfile, `(?m)^# android-tools.*retirado`, "nota de retirada del binario adb (sustituido por el cliente nativo en Go)")
	if regexp.MustCompile(`(?m)^RUN apk add --no-cache android-tools$`).MatchString(dockerfile) {
		t.Fatal("android-tools ya no debe instalarse: el cliente ADB es nativo en Go (adb_native.go)")
	}
	requireMatch(t, dockerfile, `(?m)^COPY --from=builder /out/hogpd-local-pair /usr/bin/hogpd$`, "COPY del binario compilado")
	requireMatch(t, dockerfile, `(?m)^COPY run\.sh /etc/services\.d/hogpd/run$`, "COPY de run.sh")
	requireMatch(t, dockerfile, `(?m)^COPY finish\.sh /etc/services\.d/hogpd/finish$`, "COPY de finish.sh")
	requireMatch(t, dockerfile, `(?m)^RUN chmod 0755 /usr/bin/hogpd /etc/services\.d/hogpd/run /etc/services\.d/hogpd/finish$`, "permisos de ejecución en la imagen")
	requireMatch(t, dockerfile, `(?m)^ENV DBUS_SYSTEM_BUS_ADDRESS=unix:path=/run/dbus/system_bus_socket$`, "bus del host")
	requireMatch(t, dockerfile, `io\.hass\.version="\$\{BUILD_VERSION\}"`, "label de versión")
	// La imagen base de HA ya define ENTRYPOINT ["/init"] (s6-overlay). Un
	// CMD/ENTRYPOINT propio aqui pasaria "/init" como ARGUMENTO al /init
	// real, y s6-overlay-suexec revienta con "can only run as pid 1".
	if regexp.MustCompile(`(?m)^(CMD|ENTRYPOINT)\s`).MatchString(dockerfile) {
		t.Fatal("Dockerfile no debe definir CMD/ENTRYPOINT propio: duplica el /init de la imagen base y rompe s6-overlay (can only run as pid 1)")
	}

	run := readRepoFile(t, "addon-hogpd/run.sh")
	requireMatch(t, run, `^#!/command/with-contenv bashio\n`, "intérprete s6 con Bashio")
	requireMatch(t, run, `bashio::config\.require 'peer'`, "peer obligatorio")
	// --passkey-fifo siempre se pasa al daemon para que POST /commission/start
	// en caliente con pairing_method="passkey" o "adb" pueda crear el FIFO 0600
	// aunque el add-on arrancara con commission: false.
	requireMatch(t, run, `--mode daemon --ha-addon --api "\$\{API\}" --passkey-fifo /run/hogpd-passkey\.fifo`, "FIFO disponible también para ventanas en caliente")
	// --commission solo puede aparecer dentro del condicional explícito.
	if regexp.MustCompile(`(?m)^\s*exec .*--commission`).MatchString(run) {
		t.Fatal("run.sh no debe activar --commission fuera del condicional")
	}
	requireMatch(t, run, `bashio::config\.true 'commission'`, "commission opt-in")
	requireMatch(t, run, `(?m)^if bashio::config\.true 'commission'; then
(?: {4}[^
]*
)* {4}set -- "\$@" --commission --pairing-method="\$\{PAIRING_METHOD:-passkey\}"`, "selector dentro de commissioning")
	requireMatch(t, run, `bashio::config 'pairing_method'`, "método de alta desde options")
	requireMatch(t, run, `bashio::config 'adb_target'`, "destino ADB desde options")
	requireMatch(t, run, `export HOME=/data`, "clave ADB persistente bajo HOME del add-on")
	requireMatch(t, run, `--adb-target="\$\{ADB_TARGET\}"`, "destino ADB enviado al daemon")
	requireMatch(t, run, `(?m)^if bashio::config\.has_value 'adb_target'; then\n(?: {4}[^\n]*\n)* {4}set -- "\$@" --adb-target="\$\{ADB_TARGET\}"\n(?: {4}[^\n]*\n)*fi\nif bashio::config\.true 'commission'; then`, "adb_target disponible aunque commission:false para POST /commission/start")
	requireMatch(t, run, `bashio::config\.true 'auto_rebond'`, "auto_rebond opt-in")
	requireMatch(t, run, `(?m)^ {4}if bashio::config\.true 'auto_rebond'; then\n {8}set -- "\$@" --auto-rebond\n`, "auto-rebond dentro del bloque adb_target (requiere ADB para leer el PIN solo)")
	requireMatch(t, run, `if bashio::config\.has_value 'token'; then`, "token opcional")
	// s6 da /dev/null al servicio. Reabrir /proc/1/fd/0 para recuperar el
	// stdin del contenedor no está probado dentro de HAOS y añade una vía de
	// entrega más; el PIN automático (ADB) y la FIFO/API no dependen de él,
	// así que el daemon se queda con el stdin que herede, como antes.
	requireMatch(t, run, `(?m)^exec /usr/bin/hogpd "\$@"$`, "daemon supervisado en primer plano")

	finish := readRepoFile(t, "addon-hogpd/finish.sh")
	requireMatch(t, finish, `> /run/s6-linux-init-container-results/exitcode`, "s6 conserva el estado de salida")
	requireMatch(t, finish, `(?m)^exec /run/s6/basedir/bin/halt$`, "s6 para el contenedor al salir el daemon")

	linux := readRepoFile(t, "hci_linux.go")
	requireMatch(t, linux, `if \*haAddon && \(\*mode != "daemon" \|\| \*checkBlueZ \|\| \*checkConfig\)`, "la excepción de PID solo vale para el daemon del add-on")
	requireMatch(t, linux, `if \(\*checkHost \|\| \*haAddon\)[^\n]+\{(?s:.*?)err := probeManagementSocket\(\)`, "sondeo de MGMT antes de arrancar")
	requireMatch(t, linux, `func probeManagementSocket\(\) error \{(?s:.*?)\.Effective&\(1<<unix\.CAP_NET_ADMIN\)(?s:.*?)fd, err := managementSocket\(\)`, "capacidad efectiva y apertura del socket MGMT")
	requireMatch(t, linux, `if !\*checkBlueZ && !\*haAddon \{\s*if err := requireHost\(\)`, "protección de PID para el resto de modos")
}

func TestAddonBuildScriptMatchesDocumentedBuild(t *testing.T) {
	build := readRepoFile(t, "addon-hogpd/build.sh")
	requireMatch(t, build, `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build`, "build arm64")
	requireMatch(t, build, `-o \.build/hogp-local-pair \.`, "mismo artefacto que README")
	requireMatch(t, build, `cp \.build/hogp-local-pair "\$here/hogpd-local-pair"`, "staging en la carpeta del add-on")

	readme := readRepoFile(t, "addon-hogpd/README.md")
	requireMatch(t, readme, `(?i)(sin probar contra hardware real|no se ha probado en (el )?hardware real)`, "aviso de métodos sin validación de campo")
	requireMatch(t, readme, `(?i)commission: false`, "uso normal sin ventana de alta al arrancar")
	requireMatch(t, readme, `(?i)commission: true`, "ventana de alta al arrancar")
	requireMatch(t, readme, `POST /commission/start`, "ventana de alta en caliente")
	requireMatch(t, readme, `POST /key`, "API de teclas")
	requireMatch(t, readme, `adb_target`, "configuración de ADB")
	requireMatch(t, readme, `(?i)mando.*lovelace|lovelace.*mando`, "nota sobre el mando de HA")
}
