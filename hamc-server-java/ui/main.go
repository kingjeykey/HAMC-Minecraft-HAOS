// hamc-ui: Web-Oberfläche (Ingress) für das HAMC-Minecraft-Add-on.
// Übersicht, Konsole, Whitelist, Dateien und MQTT-Entitäten laufen in diesem einen Programm.
package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

//go:embed web/*
var webFS embed.FS

type Config struct {
	DataDir       string
	Listen        string
	MCAddr        string
	RconAddr      string
	OptionsPaths  []string
	RconPassFile  string
	CtlDir        string
	SupervisorURL string
	ServersDir    string        // Einstellungen der zusätzlichen Server, leer = nur Hauptserver
	ScriptsDir    string        // Startskripte des Basis-Images
	QuitWait      time.Duration // Wartezeit auf das Ende des Wächters beim Entfernen
	AllowAll      bool
	UID, GID      int
}

type App struct {
	id     string // leer = Hauptserver
	parent *App   // Hauptserver, nur bei zusätzlichen Servern
	fleet  *Fleet // nur beim Hauptserver
	store  optStore
	stop   chan struct{} // nil = läuft bis zum Ende des Add-ons
	busy   atomic.Bool   // Dateien werden gerade kopiert

	cfg  Config
	opts map[string]any
	root string
	sup  *Supervisor
	rcon *RCON
	col  *Collector
	jobs *Jobs
	wl   *WhitelistSync
	mq   *MQTTPublisher
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil && v > 0 {
		return v
	}
	return d
}

func loadConfig() Config {
	return Config{
		DataDir:       envOr("HAMC_DATA_DIR", "/data"),
		Listen:        envOr("HAMC_LISTEN", ":8099"),
		MCAddr:        envOr("HAMC_MC_ADDR", "127.0.0.1:25565"),
		RconAddr:      envOr("HAMC_RCON_ADDR", "127.0.0.1:25575"),
		OptionsPaths:  strings.Split(envOr("HAMC_OPTIONS", "/hassio_data/options.json,/data/options.json"), ","),
		RconPassFile:  envOr("HAMC_RCON_PASS_FILE", "/hassio_data/rcon_password"),
		CtlDir:        envOr("HAMC_CTL_DIR", "/run/hamc"),
		SupervisorURL: envOr("HAMC_SUPERVISOR_URL", "http://supervisor"),
		ServersDir:    envOr("HAMC_SERVERS_DIR", "/hassio_data/servers"),
		ScriptsDir:    envOr("HAMC_SCRIPTS_DIR", "/image/scripts"),
		QuitWait:      10 * time.Second,
		AllowAll:      os.Getenv("HAMC_ALLOW_ALL") == "1",
		UID:           envInt("UID", 1000),
		GID:           envInt("GID", 1000),
	}
}

func readOptions(paths []string) map[string]any {
	for _, p := range paths {
		if b, err := os.ReadFile(p); err == nil {
			m := map[string]any{}
			if json.Unmarshal(b, &m) == nil {
				return m
			}
		}
	}
	return map[string]any{}
}

func newApp(cfg Config) *App {
	if v := os.Getenv("HAMC_MODRINTH_API"); v != "" {
		modrinthAPI = strings.TrimRight(v, "/")
	}
	a := &App{cfg: cfg, jobs: &Jobs{}}
	a.opts = readOptions(cfg.OptionsPaths)
	if r, err := filepath.EvalSymlinks(cfg.DataDir); err == nil {
		a.root = r
	} else {
		a.root = filepath.Clean(cfg.DataDir)
	}
	a.sup = newSupervisor(cfg.SupervisorURL)
	a.store = supStore{a.sup}
	a.rcon = newRCON(cfg.RconAddr, a.rconPassword)
	a.col = newCollector(a)
	a.wl = newWhitelistSync(a)
	a.mq = newMQTT(a)
	a.fleet = newFleet(a)
	return a
}

func (a *App) rconPassword() string {
	if v, ok := a.opts["RCON_PASSWORD"].(string); ok && v != "" {
		return v
	}
	if b, err := os.ReadFile(a.cfg.RconPassFile); err == nil {
		return strings.TrimSpace(string(b))
	}
	return ""
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func httpErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]any{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		httpErr(w, 400, "Ungültige Anfrage")
		return false
	}
	return true
}

func (a *App) apiHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.col.History())
}

func (a *App) apiJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.jobs.Snapshot())
}

func (a *App) apiDiag(w http.ResponseWriter, r *http.Request) {
	d := a.col.Diag()
	d["supervisor_token"] = a.sup.Available()
	if a.mq != nil {
		d["mqtt"] = a.mq.Status()
	}
	d["whitelist_sync"] = a.wl.Status()
	d["rcon_password_set"] = a.rconPassword() != ""
	d["data_dir"] = a.root
	writeJSON(w, 200, d)
}

func (a *App) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !a.cfg.AllowAll {
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			// Nur der Ingress-Proxy des Supervisors (und lokale Prozesse) dürfen zugreifen.
			if host != "172.30.32.2" && host != "127.0.0.1" && host != "::1" {
				httpErr(w, 403, "Zugriff nur über Home Assistant")
				return
			}
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Header.Get("X-Requested-With") != "hamc" {
			httpErr(w, 403, "Ungültige Anfrage")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) handler() http.Handler {
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})
	mux.Handle("/api/", a.apiMux())
	mux.HandleFunc("/api/s/", a.fleet.dispatch)
	route := router(mux)
	route(http.MethodGet, "/api/servers", a.fleet.list)
	route(http.MethodPost, "/api/servers/create", a.fleet.create)
	route(http.MethodPost, "/api/servers/update", a.fleet.update)
	route(http.MethodPost, "/api/servers/remove", a.fleet.remove)
	return a.guard(mux)
}

func router(mux *http.ServeMux) func(method, pattern string, h http.HandlerFunc) {
	return func(method, pattern string, h http.HandlerFunc) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != method {
				httpErr(w, 405, "Methode nicht erlaubt")
				return
			}
			h(w, r)
		})
	}
}

// apiMux enthält die Schnittstelle eines einzelnen Servers (Haupt- oder zusätzlicher Server).
func (a *App) apiMux() *http.ServeMux {
	mux := http.NewServeMux()
	route := router(mux)
	get, post := http.MethodGet, http.MethodPost
	route(get, "/api/stats", a.apiStats)
	route(post, "/api/server/start", a.serverStart)
	route(post, "/api/server/stop", a.serverStop)
	route(post, "/api/server/restart", a.serverRestart)
	route(get, "/api/history", a.apiHistory)
	route(get, "/api/diag", a.apiDiag)
	route(get, "/api/jobs", a.apiJobs)
	route(get, "/api/console/stream", a.consoleStream)
	route(post, "/api/console/command", a.consoleCommand)
	route(get, "/api/whitelist", a.wlGet)
	route(post, "/api/whitelist/add", a.wlAdd)
	route(post, "/api/whitelist/remove", a.wlRemove)
	route(post, "/api/whitelist/toggle", a.wlToggle)
	route(post, "/api/whitelist/reload", a.wlReload)
	route(get, "/api/files/list", a.filesList)
	route(get, "/api/files/download", a.filesDownload)
	route(get, "/api/files/read", a.filesRead)
	route(post, "/api/files/upload", a.filesUpload)
	route(post, "/api/files/mkdir", a.filesMkdir)
	route(post, "/api/files/rename", a.filesRename)
	route(post, "/api/files/delete", a.filesDelete)
	route(post, "/api/files/write", a.filesWrite)
	route(post, "/api/files/unzip", a.filesUnzip)
	route(get, "/api/mods/info", a.modInfoH)
	route(get, "/api/mods/list", a.modList)
	route(get, "/api/mods/search", a.modSearch)
	route(post, "/api/mods/toggle", a.modToggle)
	route(post, "/api/mods/delete", a.modDelete)
	route(post, "/api/mods/install", a.modInstall)
	route(post, "/api/mods/updates", a.modUpdates)
	route(post, "/api/mods/update", a.modUpdate)
	route(post, "/api/mrpack/inspect", a.mrInspect)
	route(post, "/api/mrpack/install", a.mrInstall)
	route(post, "/api/files/fetch", a.filesFetch)
	return mux
}

func main() {
	log.SetFlags(log.LstdFlags)
	cfg := loadConfig()
	if len(os.Args) == 3 && os.Args[1] == "run-server" {
		log.Fatalf("Server %s: %v", os.Args[2], runServer(cfg, os.Args[2])) // kehrt nur bei Fehlern zurück
	}
	app := newApp(cfg)
	log.Printf("hamc-ui startet auf %s (Datenordner %s, Supervisor-Token: %v)", cfg.Listen, app.root, app.sup.Available())
	app.background()
	app.fleet.start()
	go app.mq.run()
	srv := &http.Server{Addr: cfg.Listen, Handler: app.handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
