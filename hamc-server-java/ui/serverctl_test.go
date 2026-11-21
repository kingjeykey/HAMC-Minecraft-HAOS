package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerControl(t *testing.T) {
	e := newEnv(t, map[string]any{})
	ctl := t.TempDir()
	e.app.cfg.CtlDir = ctl
	state := func(s string) { _ = os.WriteFile(filepath.Join(ctl, "state"), []byte(s+"\n"), 0o644) }
	has := func(n string) bool { _, err := os.Stat(filepath.Join(ctl, n)); return err == nil }
	hasCmd := func(c string) bool {
		for _, x := range e.rcon.commands() {
			if x == c {
				return true
			}
		}
		return false
	}

	// ohne Wrapper: Zustand unbekannt, Start nicht möglich
	if code, m := e.req("GET", "/api/stats", nil); code != 200 || m["process"] != "unknown" {
		t.Fatalf("stats ohne Wrapper: %d %v", code, m)
	}
	if code, _ := e.req("POST", "/api/server/start", map[string]any{}); code != 409 {
		t.Fatal("Start ohne Wrapper muss abgelehnt werden")
	}

	// läuft: Start verweigert, Stopp per RCON
	state("running")
	e.app.col.collect(true)
	if code, m := e.req("GET", "/api/stats", nil); code != 200 || m["process"] != "running" || m["online"] != true {
		t.Fatalf("stats running: %d %v", code, m)
	}
	if code, _ := e.req("POST", "/api/server/start", map[string]any{}); code != 409 || has("start") {
		t.Fatal("Start bei laufendem Server")
	}
	if code, _ := e.req("POST", "/api/server/stop", map[string]any{}); code != 200 || !hasCmd("stop") {
		t.Fatal("Stopp muss per RCON „stop“ senden")
	}

	// Neustart: Start-Datei plus stop
	e.rcon.mu.Lock()
	e.rcon.cmds = nil
	e.rcon.mu.Unlock()
	if code, _ := e.req("POST", "/api/server/restart", map[string]any{}); code != 200 || !has("start") || !hasCmd("stop") {
		t.Fatal("Neustart")
	}
	os.Remove(filepath.Join(ctl, "start"))

	// gestoppt: online=false, Exit-Code, Start legt Datei an, Stopp/Neustart abgelehnt
	state("stopped 3")
	code, m := e.req("GET", "/api/stats", nil)
	if code != 200 || m["process"] != "stopped" || m["online"] != false || m["exit_code"] != float64(3) {
		t.Fatalf("stats stopped: %d %v", code, m)
	}
	if code, _ := e.req("POST", "/api/server/stop", map[string]any{}); code != 409 {
		t.Fatal("Stopp bei gestopptem Server")
	}
	if code, _ := e.req("POST", "/api/server/restart", map[string]any{}); code != 409 || has("start") {
		t.Fatal("Neustart bei gestopptem Server")
	}
	if code, _ := e.req("POST", "/api/server/start", map[string]any{}); code != 200 || !has("start") {
		t.Fatal("Start muss die Start-Datei anlegen")
	}
}
