package main

import (
	"bytes"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// newFleetEnv: Testumgebung mit Verwaltung für zusätzliche Server.
func newFleetEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, map[string]any{"TYPE": "FABRIC", "VERSION": "26.3", "MODE": "survival", "DIFFICULTY": "normal", "MAX_PLAYERS": 10, "VIEW_DISTANCE": 16, "OPS": "Alice"})
	e.app.cfg.ServersDir = filepath.Join(t.TempDir(), "servers")
	e.app.cfg.CtlDir = t.TempDir()
	e.app.cfg.QuitWait = 300 * time.Millisecond
	t.Cleanup(func() {
		for _, a := range e.app.fleet.all() {
			close(a.stop)
		}
	})
	return e
}

func form(name string) map[string]any {
	return map[string]any{"name": name, "type": "FABRIC", "version": "26.3", "memory": "2g", "mode": "creative", "difficulty": "easy",
		"max_players": 5, "view_distance": 8, "ops": "Alice, Bob", "whitelist": "", "online_mode": true, "pvp": true}
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func mustWrite(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFleetCreateAndIsolation(t *testing.T) {
	e := newFleetEnv(t)
	code, m := e.req("POST", "/api/servers/create", form("Tëst Wörld!"))
	if code != 200 || m["id"] != "t-st-woerld" || m["port"] != float64(25566) {
		t.Fatalf("Anlegen: %d %v", code, m)
	}
	dir := filepath.Join(e.app.root, extraFolder, "t-st-woerld")
	if !exists(dir) {
		t.Fatal("Serverordner fehlt")
	}
	fi, err := os.Stat(e.app.fleet.cfgPath("t-st-woerld"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("Einstellungsdatei: %v %v", fi, err)
	}
	// gleicher Name: neue Kennung und neuer Port
	if code, m = e.req("POST", "/api/servers/create", form("Tëst Wörld!")); code != 200 || m["id"] != "t-st-woerld-2" || m["port"] != float64(25567) {
		t.Fatalf("Zweiter: %d %v", code, m)
	}
	code, m = e.req("GET", "/api/servers", nil)
	list, _ := m["servers"].([]any)
	if code != 200 || len(list) != 3 || list[0].(map[string]any)["id"] != "" || list[1].(map[string]any)["port"] != float64(25566) {
		t.Fatalf("Liste: %d %v", code, m)
	}
	if d := m["defaults"].(map[string]any); d["type"] != "FABRIC" || d["memory"] != "2G" || d["view_distance"] != float64(10) || d["ops"] != "Alice" {
		t.Fatalf("Vorgaben: %v", d)
	}
	set := list[1].(map[string]any)["settings"].(map[string]any)
	if set["memory"] != "2G" || set["ops"] != "Alice,Bob" || set["mode"] != "creative" {
		t.Fatalf("Einstellungen: %v", set)
	}
	raw, _ := e.raw("/api/servers")
	if strings.Contains(raw, "RCON") || strings.Contains(raw, "password") || strings.Contains(raw, "geheim") {
		t.Fatal("Liste verrät Passwörter")
	}

	// Dateien: getrennte Ordner
	mustWrite(t, filepath.Join(dir, "nur-hier.txt"), "x")
	if _, m = e.req("GET", "/api/s/t-st-woerld/files/list?path=", nil); !strings.Contains(toStr(m), "nur-hier.txt") || strings.Contains(toStr(m), "level.dat") {
		t.Fatalf("Dateien des zusätzlichen Servers: %v", m)
	}
	if code, _ = e.req("GET", "/api/s/t-st-woerld/files/read?path=../../server.properties", nil); code == 200 {
		t.Fatal("Ausbruch aus dem Serverordner")
	}
	// Befehle und Whitelist landen nie beim Hauptserver
	if code, _ = e.req("POST", "/api/s/t-st-woerld/console/command", map[string]any{"cmd": "stop"}); code != 502 {
		t.Fatalf("Befehl: %d", code)
	}
	if n := len(e.rcon.commands()); n != 0 {
		t.Fatalf("Hauptserver bekam Befehle: %v", e.rcon.commands())
	}
	if code, _ = e.req("GET", "/api/s/gibtsnicht/stats", nil); code != 404 {
		t.Fatal("unbekannter Server")
	}
	if len(e.sup.postedOptions()) != 0 {
		t.Fatal("Optionen des Hauptservers wurden verändert")
	}

	// Nach einem Neustart der Oberfläche sind die Server wieder da
	f := newFleet(e.app)
	if len(f.extra) != 2 || f.get("t-st-woerld-2") == nil {
		t.Fatalf("Neu geladen: %v", f.extra)
	}
}

func TestFleetValidation(t *testing.T) {
	e := newFleetEnv(t)
	for k, v := range map[string]any{"name": "", "type": "EVIL", "version": "$(id)", "memory": "100M", "mode": "x", "ops": "a;b c", "motd": "a\nb", "max_players": 0} {
		in := form("Ok")
		in[k] = v
		if code, m := e.req("POST", "/api/servers/create", in); code != 400 {
			t.Errorf("%s=%v: %d %v", k, v, code, m)
		}
	}
	for i := 0; i < maxExtra; i++ {
		if code, m := e.req("POST", "/api/servers/create", form("S")); code != 200 {
			t.Fatalf("Server %d: %d %v", i, code, m)
		}
	}
	if code, _ := e.req("POST", "/api/servers/create", form("S")); code != 409 {
		t.Fatal("Obergrenze")
	}
}

func TestFleetUpdateAndRemove(t *testing.T) {
	e := newFleetEnv(t)
	e.req("POST", "/api/servers/create", form("Alpha"))
	in := form("Alpha Neu")
	in["id"], in["memory"] = "alpha", "3G"
	if code, m := e.req("POST", "/api/servers/update", in); code != 200 || m["restart_needed"] != false {
		t.Fatalf("Ändern: %d %v", code, m)
	}
	a := e.app.fleet.get("alpha")
	o, _ := a.store.Options()
	if optStr(o, "MEMORY") != "3G" || optInt(o, "SERVER_PORT") != 25566 || len(optStr(o, "RCON_PASSWORD")) != 32 {
		t.Fatalf("Optionen: %v", o)
	}
	dir := filepath.Join(e.app.root, extraFolder, "alpha")
	mustWrite(t, filepath.Join(dir, "world", "level.dat"), "A")

	// Über die Dateien des Hauptservers geschützt
	for _, p := range []string{extraFolder, extraFolder + "/alpha"} {
		if code, _ := e.req("POST", "/api/files/delete", map[string]any{"path": p}); code != 400 {
			t.Fatalf("Löschen von %s: %d", p, code)
		}
		if code, _ := e.req("POST", "/api/files/rename", map[string]any{"path": p, "name": "weg"}); code != 400 {
			t.Fatalf("Umbenennen von %s: %d", p, code)
		}
	}

	state := filepath.Join(a.cfg.CtlDir, "state")
	mustWrite(t, state, "running\n")
	rm := func(confirm string, files bool) int {
		code, _ := e.req("POST", "/api/servers/remove", map[string]any{"id": "alpha", "confirm": confirm, "files": files})
		return code
	}
	if rm("falsch", true) != 400 || rm("Alpha Neu", true) != 409 || !exists(dir) {
		t.Fatal("Entfernen trotz falschem Namen oder laufendem Server")
	}
	// Wächter antwortet nicht: alles bleibt, wie es war
	mustWrite(t, state, "stopped 0\n")
	if rm("Alpha Neu", true) != 409 || !exists(e.app.fleet.cfgPath("alpha")) || !exists(dir) || exists(filepath.Join(a.cfg.CtlDir, "quit")) {
		t.Fatal("Entfernen ohne Antwort des Wächters")
	}
	os.Remove(state)
	if rm("Alpha Neu", false) != 200 || exists(e.app.fleet.cfgPath("alpha")) || !exists(filepath.Join(dir, "world", "level.dat")) {
		t.Fatal("Entfernen muss die Dateien behalten")
	}
	// Der alte Ordner wird nicht wiederverwendet
	if _, m := e.req("POST", "/api/servers/create", form("Alpha")); m["id"] != "alpha-2" {
		t.Fatalf("Kennung: %v", m)
	}
	mustWrite(t, filepath.Join(e.app.root, extraFolder, "alpha-2", "x"), "x")
	if code, m := e.req("POST", "/api/servers/remove", map[string]any{"id": "alpha-2", "confirm": "Alpha", "files": true}); code != 200 || m["files_error"] != nil {
		t.Fatalf("Entfernen mit Dateien: %d %v", code, m)
	}
	if exists(filepath.Join(e.app.root, extraFolder, "alpha-2")) || !exists(dir) || !exists(filepath.Join(e.app.root, "world", "level.dat")) {
		t.Fatal("Falsche Dateien gelöscht")
	}
	// Auch den Hauptserver kann man so nicht entfernen
	if code, _ := e.req("POST", "/api/servers/remove", map[string]any{"id": "", "confirm": "Hauptserver", "files": true}); code != 404 || !exists(filepath.Join(e.app.root, "world", "level.dat")) {
		t.Fatal("Hauptserver entfernt")
	}
}

func TestFleetCopyAndMemory(t *testing.T) {
	e := newFleetEnv(t)
	mustWrite(t, filepath.Join(e.app.root, "mods", "a.jar"), "JAR")
	mustWrite(t, filepath.Join(e.app.root, "config", "sub", "b.toml"), "B")
	in := form("Kopie")
	in["copy_mods"] = true
	e.req("POST", "/api/servers/create", in)
	a := e.app.fleet.get("kopie")
	waitFor(t, 5*time.Second, "Kopieren", func() bool { return !a.busy.Load() })
	if b, _ := os.ReadFile(filepath.Join(a.root, "config", "sub", "b.toml")); string(b) != "B" || !exists(filepath.Join(a.root, "mods", "a.jar")) || exists(filepath.Join(a.root, "world")) {
		t.Fatalf("Kopie unvollständig: %+v", a.jobs.Snapshot())
	}

	mi := filepath.Join(t.TempDir(), "meminfo")
	old := memInfoPath
	memInfoPath = mi
	defer func() { memInfoPath = old }()
	mustWrite(t, mi, "MemTotal: 12000000 kB\nMemAvailable:    1048576 kB\n")
	mustWrite(t, filepath.Join(a.cfg.CtlDir, "state"), "stopped 0\n")
	start := filepath.Join(a.cfg.CtlDir, "start")
	if code, m := e.req("POST", "/api/s/kopie/server/start", map[string]any{}); code != 409 || m["low_memory"] != true || exists(start) {
		t.Fatalf("Warnung bei wenig Speicher: %d %v", code, m)
	}
	a.col.mu.Lock()
	a.col.snap.Online, a.col.snap.RconOK = true, true // alter Messwert aus dem vorigen Lauf
	a.col.mu.Unlock()
	if code, _ := e.req("POST", "/api/s/kopie/server/start?force=1", map[string]any{}); code != 200 || !exists(start) {
		t.Fatal("Trotzdem starten")
	}
	if s := a.col.Snapshot(); s.Online || s.RconOK {
		t.Fatal("Nach dem Start gilt noch der alte Online-Status")
	}
	if exists(filepath.Join(e.app.cfg.CtlDir, "start")) {
		t.Fatal("Start traf den Hauptserver")
	}
}

func TestRewriteDataPath(t *testing.T) {
	in := `cd /data || exit; rm "/data/x" $A/datapacks /datapacks ${W}/data /data/data -o=/data /data /data/.y '/data'`
	want := `cd /data/s/a || exit; rm "/data/s/a/x" $A/datapacks /datapacks ${W}/data /data/s/a/data -o=/data/s/a /data/s/a /data/s/a/.y '/data/s/a'`
	if got := string(rewriteDataPath([]byte(in), "/data/s/a")); got != want {
		t.Fatalf("\n%s\n%s", got, want)
	}
}

func TestExtraEnv(t *testing.T) {
	t.Setenv("SUPERVISOR_TOKEN", "tok")
	t.Setenv("PLAYIT_SECRET", "geheim")
	t.Setenv("MEMORY", "8G")
	env := strings.Join(extraEnv(map[string]any{"MEMORY": "2G", "SERVER_PORT": float64(25566), "MAX_PLAYERS": float64(5), "PVP": true}, "/d", 1000, 1000), "\n")
	for _, s := range []string{"MEMORY=2G", "SERVER_PORT=25566", "RCON_PORT=25666", "MAX_PLAYERS=5", "PVP=true", "HOME=/d"} {
		if !strings.Contains(env, s) {
			t.Errorf("%s fehlt", s)
		}
	}
	if strings.Contains(env, "tok") || strings.Contains(env, "geheim") || strings.Contains(env, "8G") {
		t.Fatal("Werte des Hauptservers weitergegeben")
	}
}

// Wächter-Skripte mit einem Platzhalter statt Minecraft (nur wenn HAMC_TEST_BIN auf die Skripte zeigt).
func TestSupervisorScripts(t *testing.T) {
	bin := os.Getenv("HAMC_TEST_BIN")
	if bin == "" {
		t.Skip("HAMC_TEST_BIN nicht gesetzt")
	}
	tmp, data, dir, ctl := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	// Platzhalter: läuft bis TERM und „speichert“ dann eine Sekunde lang.
	mustWrite(t, filepath.Join(tmp, "hamc-ui"), "#!/usr/bin/env bash\nid=$2\necho \"$HAMC_CTL_DIR\" > "+tmp+"/ctl-$id\nt() { sleep 1; echo ok > "+tmp+"/saved-$id; exit 0; }\ntrap t TERM\nwhile :; do sleep 0.1; done\n")
	os.Chmod(filepath.Join(tmp, "hamc-ui"), 0o755)
	mustWrite(t, filepath.Join(dir, "auto.json"), `{"AUTOSTART":true}`)
	mustWrite(t, filepath.Join(dir, "hand.json"), `{"AUTOSTART":false}`)
	var out bytes.Buffer
	cmd := exec.Command("bash", filepath.Join(bin, "hamc-servers"))
	cmd.Env = append(os.Environ(), "PATH="+tmp+":"+bin+":"+os.Getenv("PATH"), "HAMC_SERVERS_DIR="+dir, "HAMC_CTL_DIR="+ctl, "HAMC_DATA_DIR="+data)
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	state := func(id string) string {
		b, _ := os.ReadFile(filepath.Join(ctl, "servers", id, "state"))
		return strings.TrimSpace(string(b))
	}
	waitFor(t, 10*time.Second, "Autostart", func() bool { return state("auto") == "running" && state("hand") == "stopped 0" })
	mustWrite(t, filepath.Join(ctl, "servers", "hand", "start"), "x")
	waitFor(t, 10*time.Second, "Start von Hand", func() bool { return state("hand") == "running" && exists(filepath.Join(tmp, "ctl-hand")) })
	if b, _ := os.ReadFile(filepath.Join(tmp, "ctl-hand")); strings.TrimSpace(string(b)) != ctl {
		t.Fatalf("run-server bekommt falschen Steuerordner: %s", b)
	}
	// Neuer Server im laufenden Betrieb, danach wieder entfernen
	mustWrite(t, filepath.Join(dir, "neu.json"), `{"AUTOSTART":true}`)
	waitFor(t, 10*time.Second, "neuer Server", func() bool { return state("neu") == "stopped 0" })
	os.Remove(filepath.Join(dir, "neu.json"))
	mustWrite(t, filepath.Join(ctl, "servers", "neu", "quit"), "x")
	waitFor(t, 10*time.Second, "Wächter beendet", func() bool { return !exists(filepath.Join(ctl, "servers", "neu")) })
	// Stoppsignal: beide Server dürfen fertig speichern, bevor sich das Skript beendet
	_ = cmd.Process.Signal(os.Interrupt)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("Ende: %v\n%s", err, out.String())
	}
	if !exists(filepath.Join(tmp, "saved-auto")) || !exists(filepath.Join(tmp, "saved-hand")) {
		t.Fatalf("Beendet, bevor gespeichert wurde\n%s", out.String())
	}
}

func (e *env) raw(p string) (string, int) {
	resp, err := http.Get(e.srv.URL + p)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	return b.String(), resp.StatusCode
}

func toStr(m map[string]any) string {
	var b bytes.Buffer
	for k, v := range m {
		b.WriteString(k)
		b.WriteString(envDump(v))
	}
	return b.String()
}

func envDump(v any) string {
	switch t := v.(type) {
	case string:
		return t + " "
	case []any:
		s := ""
		for _, x := range t {
			s += envDump(x)
		}
		return s
	case map[string]any:
		return toStr(t)
	}
	return ""
}

func TestWorldOptions(t *testing.T) {
	e := newFleetEnv(t)
	in := form("Flach")
	in["level_type"], in["structures"] = "flat", false
	if code, m := e.req("POST", "/api/servers/create", in); code != 200 {
		t.Fatalf("Anlegen: %d %v", code, m)
	}
	a := e.app.fleet.get("flach")
	envOf := func() string {
		o, _ := a.store.Options()
		return "\n" + strings.Join(extraEnv(o, "/d", 1, 1), "\n") + "\n"
	}
	for _, s := range []string{"\nLEVEL_TYPE=flat\n", "\nLEVEL=world\n", "\nGENERATE_STRUCTURES=false\n", "\nSEED=\n", "minecraft:grass_block"} {
		if !strings.Contains(envOf(), s) {
			t.Errorf("%q fehlt in %s", s, envOf())
		}
	}
	// ohne vorhandene Welt bleibt der Ordner, danach wechselt er und die alte Welt bleibt liegen
	in["id"], in["new_world"], in["level_type"] = "flach", true, "normal"
	e.req("POST", "/api/servers/update", in)
	if !strings.Contains(envOf(), "\nLEVEL=world\n") || !strings.Contains(envOf(), "\nGENERATOR_SETTINGS={}\n") {
		t.Fatal(envOf())
	}
	mustWrite(t, filepath.Join(a.root, "world", "level.dat"), "alt")
	mustWrite(t, filepath.Join(a.root, "world-2", "level.dat"), "alt")
	e.req("POST", "/api/servers/update", in)
	if !strings.Contains(envOf(), "\nLEVEL=world-3\n") || !exists(filepath.Join(a.root, "world", "level.dat")) {
		t.Fatal(envOf())
	}
	in["new_world"] = false
	e.req("POST", "/api/servers/update", in)
	if !strings.Contains(envOf(), "\nLEVEL=world-3\n") {
		t.Fatal("Weltordner ging beim Speichern verloren")
	}
	in["level_type"] = "boese"
	if code, _ := e.req("POST", "/api/servers/update", in); code != 400 {
		t.Fatal("ungültiger Welttyp")
	}
	// Server aus 1.9.0 ohne Weltoptionen
	if f := formFrom("x", map[string]any{}); f.LevelType != "normal" || !f.Structures {
		t.Fatalf("Vorgaben: %+v", f)
	}
}
