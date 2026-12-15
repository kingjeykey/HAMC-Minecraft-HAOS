package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Steuerung des Serverprozesses. Der Wrapper hamc-supervise schreibt den Zustand nach
// <CtlDir>/state und startet den Server neu, sobald die Datei <CtlDir>/start existiert.

// processState liefert "running", "stopped" oder "unknown" (kein Wrapper, z. B. älteres Add-on) sowie den Exit-Code.
func (a *App) processState() (string, int) {
	if a.cfg.CtlDir == "" {
		return "unknown", 0
	}
	b, err := os.ReadFile(filepath.Join(a.cfg.CtlDir, "state"))
	if err != nil {
		return "unknown", 0
	}
	f := strings.Fields(string(b))
	switch {
	case len(f) >= 1 && f[0] == "running":
		return "running", 0
	case len(f) >= 1 && f[0] == "stopped":
		code := 0
		if len(f) >= 2 {
			code, _ = strconv.Atoi(f[1])
		}
		return "stopped", code
	}
	return "unknown", 0
}

type statsOut struct {
	Snapshot
	Process  string `json:"process"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

func (a *App) apiStats(w http.ResponseWriter, r *http.Request) {
	out := statsOut{Snapshot: a.col.Snapshot()}
	st, code := a.processState()
	out.Process = st
	if st == "stopped" {
		out.ExitCode = &code
		out.Online = false
		out.PlayersOnline, out.Players = 0, nil
	}
	writeJSON(w, 200, out)
}

func (a *App) serverStart(w http.ResponseWriter, r *http.Request) {
	switch st, _ := a.processState(); st {
	case "stopped":
		if a.busy.Load() {
			httpErr(w, 409, "Es werden noch Dateien kopiert, starte den Server danach")
			return
		}
		if r.URL.Query().Get("force") != "1" {
			if msg := a.memoryProblem(); msg != "" {
				writeJSON(w, 409, map[string]any{"error": msg, "low_memory": true})
				return
			}
		}
		a.col.reset()
		if err := os.WriteFile(filepath.Join(a.cfg.CtlDir, "start"), []byte("start\n"), 0o644); err != nil {
			httpErr(w, 500, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	case "running":
		httpErr(w, 409, "Der Server läuft bereits")
	default:
		httpErr(w, 409, "Die Server-Steuerung ist nicht verfügbar. Aktualisiere das Add-on und starte es neu.")
	}
}

// sendStop schickt „stop“ per RCON. Der Server kappt dabei oft die Verbindung, ein Fehler danach ist normal.
func (a *App) sendStop() error {
	if st, _ := a.processState(); st != "running" {
		return errNotRunning
	}
	if !a.col.Snapshot().RconOK {
		if a.id != "" {
			return a.terminate()
		}
		return errNoRcon
	}
	if _, err := a.rcon.Exec("stop"); errors.Is(err, syscall.ECONNREFUSED) {
		return errNoRcon // Befehl kam nie an, der Server startet gerade oder beendet sich
	} else if err != nil {
		log.Printf("Server stoppen: %v (wird bei getrennter Verbindung ignoriert)", err)
	}
	return nil
}

type ctlError string

func (e ctlError) Error() string { return string(e) }

const (
	errNotRunning ctlError = "Der Server läuft nicht"
	errNoRcon     ctlError = "Der Server nimmt gerade keine Befehle an, zum Beispiel weil er noch startet. Versuche es gleich noch einmal."
)

func (a *App) serverStop(w http.ResponseWriter, r *http.Request) {
	if err := a.sendStop(); err != nil {
		httpErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) serverRestart(w http.ResponseWriter, r *http.Request) {
	st, _ := a.processState()
	if st != "running" {
		httpErr(w, 409, errNotRunning.Error())
		return
	}
	if !a.col.Snapshot().RconOK {
		httpErr(w, 409, errNoRcon.Error())
		return
	}
	// Start-Datei zuerst: der Wrapper startet den Server nach dem Beenden sofort wieder.
	startFile := filepath.Join(a.cfg.CtlDir, "start")
	if err := os.WriteFile(startFile, []byte("restart\n"), 0o644); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if err := a.sendStop(); err != nil {
		os.Remove(startFile)
		httpErr(w, 409, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
