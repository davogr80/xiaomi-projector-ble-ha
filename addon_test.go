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
	if daemonVersion != "0.2.0" {
		t.Fatalf("daemonVersion=%q: actualiza también addon-hogpd/config.yaml y su README", daemonVersion)
	}
	requireMatch(t, cfg, `(?m)^version: "`+regexp.QuoteMeta(daemonVersion)+`"$`, "version del add-on")
	requireMatch(t, cfg, `(?m)^slug: "hogpd"$`, "slug")
	requireMatch(t, cfg, `(?m)^startup: services$`, "startup")
	requireMatch(t, cfg, `(?m)^init: true$`, "init")
	requireMatch(t, cfg, `(?m)^\s+- aarch64$`, "arch")
	// Camino A de Codex: red y D-Bus del host, más privilegios amplios.
	requireMatch(t, cfg, `(?m)^host_network: true$`, "host_network")
	requireMatch(t, cfg, `(?m)^host_dbus: true$`, "host_dbus")
	requireMatch(t, cfg, `(?m)^full_access: true$`, "full_access")
	// Commissioning must stay opt-in and off by default.
	requireMatch(t, cfg, `(?m)^\s+commission: false$`, "commission por defecto")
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
	requireMatch(t, dockerfile, `(?m)^RUN git clone --depth 1 --branch "\$\{REPO_REF\}" "\$\{REPO_URL\}" \.$`, "clonado del repo en el builder")
	requireMatch(t, dockerfile, `(?m)^RUN CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build`, "build arm64 en el builder")
	requireMatch(t, dockerfile, `(?m)^COPY --from=builder /out/hogpd-local-pair /usr/bin/hogpd$`, "COPY del binario compilado")
	requireMatch(t, dockerfile, `(?m)^COPY run\.sh /etc/services\.d/hogpd/run$`, "COPY de run.sh")
	requireMatch(t, dockerfile, `io\.hass\.version="`+regexp.QuoteMeta(daemonVersion)+`"`, "label de versión")
	// La imagen base de HA ya define ENTRYPOINT ["/init"] (s6-overlay). Un
	// CMD/ENTRYPOINT propio aqui pasaria "/init" como ARGUMENTO al /init
	// real, y s6-overlay-suexec revienta con "can only run as pid 1".
	if regexp.MustCompile(`(?m)^(CMD|ENTRYPOINT)\s`).MatchString(dockerfile) {
		t.Fatal("Dockerfile no debe definir CMD/ENTRYPOINT propio: duplica el /init de la imagen base y rompe s6-overlay (can only run as pid 1)")
	}

	run := readRepoFile(t, "addon-hogpd/run.sh")
	requireMatch(t, run, `--mode daemon`, "modo daemon")
	requireMatch(t, run, `--api "\$\{API\}"`, "API desde options")
	// --commission solo puede aparecer dentro del condicional explícito.
	if regexp.MustCompile(`(?m)^\s*exec .*--commission`).MatchString(run) {
		t.Fatal("run.sh no debe activar --commission fuera del condicional")
	}
	requireMatch(t, run, `bashio::var\.true "\$\{COMMISSION\}"`, "commission opt-in")
	requireMatch(t, run, `HOGPD_TOKEN`, "token opcional")
}

func TestAddonBuildScriptMatchesDocumentedBuild(t *testing.T) {
	build := readRepoFile(t, "addon-hogpd/build.sh")
	requireMatch(t, build, `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build`, "build arm64")
	requireMatch(t, build, `-o \.build/hogp-local-pair \.`, "mismo artefacto que README")
	requireMatch(t, build, `cp \.build/hogp-local-pair "\$here/hogpd-local-pair"`, "staging en la carpeta del add-on")

	readme := readRepoFile(t, "addon-hogpd/README.md")
	requireMatch(t, readme, `(?i)sin probar contra hardware real`, "aviso de no probado")
	requireMatch(t, readme, `--check-host`, "Paso 0")
	requireMatch(t, readme, `HOST_MGMT_OK`, "resultado esperado del Paso 0")
}
