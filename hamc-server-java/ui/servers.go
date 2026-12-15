package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Zusätzliche Server neben dem Hauptserver. Der Hauptserver (id "") läuft wie bisher über
// /start im Ordner /data. Jeder weitere Server hat
//   - eine Einstellungsdatei <ServersDir>/<id>.json (gleiche Schlüssel wie die Add-on-Optionen),
//   - einen eigenen Ordner /data/hamc-servers/<id>,
//   - einen eigenen Steuerordner <CtlDir>/servers/<id> für hamc-supervise.
//
// Die Prozesse startet das Skript hamc-servers, nicht diese Oberfläche.
const (
	extraFolder   = "hamc-servers"
	firstPort     = 25566 // muss zu den ports in config.yaml passen
	maxExtra      = 5
	rconPortShift = 100 // RCON nur intern im Container: Spielport + 100
	startLogName  = "hamc-start.log"
)

var (
	reServerID   = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)
	reVersionOpt = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	reMemory     = regexp.MustCompile(`^([1-9][0-9]{0,5})([MG])$`)
	serverTypes  = []string{"VANILLA", "FABRIC", "BUKKIT", "SPIGOT", "FORGE", "NEOFORGE", "PAPER", "QUILT", "MAGMA", "MAGMA_MAINTAINED", "KETTING", "MOHIST", "CATSERVER"}
)

/* ---------- Ablage der Einstellungen ---------- */

// optStore liest und schreibt die Einstellungen eines Servers.
type optStore interface {
	Options() (map[string]any, error)
	// Save übernimmt opts, keys nennt die geänderten Schlüssel.
	Save(opts map[string]any, keys ...string) error
}

// supStore: Hauptserver, die Einstellungen liegen in der Add-on-Konfiguration.
type supStore struct{ sup *Supervisor }

func (s supStore) Options() (map[string]any, error) {
	if !s.sup.Available() {
		return nil, errors.New("kein Supervisor-Zugriff (hassio_api)")
	}
	info, err := s.sup.Info()
	if err != nil {
		return nil, err
	}
	if info.Options == nil {
		return nil, errors.New("Supervisor lieferte keine Optionen")
	}
	// Schutz: Würden Passwörter maskiert geliefert, dürfen wir sie nicht zurückschreiben.
	for k, v := range info.Options {
		if t, ok := v.(string); ok && t != "" && strings.Trim(t, "*") == "" {
			return nil, fmt.Errorf("Option %s wird maskiert geliefert, Änderung abgebrochen", k)
		}
	}
	return info.Options, nil
}

func (s supStore) Save(opts map[string]any, _ ...string) error { return s.sup.SetOptions(opts) }

// fileStore: zusätzlicher Server, die Einstellungen liegen in einer eigenen JSON-Datei.
type fileStore struct {
	path string
	mu   sync.Mutex
}

func (f *fileStore) read() (map[string]any, error) {
	b, err := os.ReadFile(f.path)
	if err != nil {
		return nil, err
	}
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s ist beschädigt: %w", filepath.Base(f.path), err)
	}
	return m, nil
}

func (f *fileStore) Options() (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.read()
}

func (f *fileStore) Save(opts map[string]any, keys ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, err := f.read()
	if err != nil {
		return err // Datei fehlt: Der Server wurde entfernt, nicht wieder anlegen.
	}
	for _, k := range keys {
		cur[k] = opts[k]
	}
	return writeFileAtomic(f.path, cur)
}

func writeFileAtomic(p string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

/* ---------- Verwaltung ---------- */

// Fleet verwaltet die zusätzlichen Server.
type Fleet struct {
	main   *App
	mu     sync.Mutex // Anlegen, Ändern und Entfernen laufen nacheinander.
	listMu sync.RWMutex
	extra  map[string]*App
}

func newFleet(main *App) *Fleet {
	f := &Fleet{main: main, extra: map[string]*App{}}
	if main.cfg.ServersDir == "" {
		return f
	}
	files, _ := filepath.Glob(filepath.Join(main.cfg.ServersDir, "*.json"))
	for _, p := range files {
		id := strings.TrimSuffix(filepath.Base(p), ".json")
		if !reServerID.MatchString(id) {
			continue
		}
		a, err := f.open(id)
		if err != nil {
			log.Printf("Server %s kann nicht geladen werden: %v", id, err)
			continue
		}
		f.extra[id] = a
	}
	return f
}

func (f *Fleet) cfgPath(id string) string  { return filepath.Join(f.main.cfg.ServersDir, id+".json") }
func (f *Fleet) dataPath(id string) string { return filepath.Join(f.main.root, extraFolder, id) }

func (f *Fleet) get(id string) *App {
	f.listMu.RLock()
	defer f.listMu.RUnlock()
	return f.extra[id]
}

func (f *Fleet) all() []*App {
	f.listMu.RLock()
	defer f.listMu.RUnlock()
	out := make([]*App, 0, len(f.extra))
	for _, a := range f.extra {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return optInt(out[i].opts, "SERVER_PORT") < optInt(out[j].opts, "SERVER_PORT") })
	return out
}

// open erzeugt die App-Instanz zu einer vorhandenen Einstellungsdatei.
func (f *Fleet) open(id string) (*App, error) {
	st := &fileStore{path: f.cfgPath(id)}
	opts, err := st.Options()
	if err != nil {
		return nil, err
	}
	port := optInt(opts, "SERVER_PORT")
	if port < firstPort || port >= firstPort+maxExtra {
		return nil, fmt.Errorf("ungültiger Port %d", port)
	}
	m, dir := f.main, f.dataPath(id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	m.chown(filepath.Dir(dir))
	m.chown(dir)
	cfg := m.cfg
	cfg.DataDir = dir
	cfg.MCAddr = fmt.Sprintf("127.0.0.1:%d", port)
	cfg.RconAddr = fmt.Sprintf("127.0.0.1:%d", port+rconPortShift)
	cfg.OptionsPaths = []string{f.cfgPath(id)}
	cfg.RconPassFile = ""
	cfg.CtlDir = filepath.Join(m.cfg.CtlDir, "servers", id)
	a := &App{id: id, cfg: cfg, root: dir, opts: opts, jobs: &Jobs{}, sup: m.sup, store: st, parent: m, stop: make(chan struct{})}
	a.rcon = newRCON(cfg.RconAddr, a.rconPassword)
	a.col = newCollector(a)
	a.wl = newWhitelistSync(a)
	return a, nil
}

func (a *App) background() {
	go a.col.run()
	go a.wl.loop()
}

func (f *Fleet) start() {
	for _, a := range f.all() {
		a.background()
	}
}

func optStr(m map[string]any, k string) string { s, _ := m[k].(string); return s }
func optBool(m map[string]any, k string) bool  { b, _ := m[k].(bool); return b }
func optInt(m map[string]any, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// slugify macht aus dem Namen eine Kennung, die als Ordnername taugt.
func slugify(name string) string {
	s := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss").Replace(strings.ToLower(name))
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	out := b.String()
	if len(out) > 24 {
		out = out[:24]
	}
	if out = strings.Trim(out, "-"); out == "" {
		out = "server"
	}
	return out
}

/* ---------- Eingaben ---------- */

// serverForm sind die Felder der Dialoge „Neuer Server“ und „Einstellungen“.
type serverForm struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Type         string `json:"type"`
	Version      string `json:"version"`
	Memory       string `json:"memory"`
	Mode         string `json:"mode"`
	Difficulty   string `json:"difficulty"`
	Motd         string `json:"motd"`
	Seed         string `json:"seed"`
	Ops          string `json:"ops"`
	Whitelist    string `json:"whitelist"`
	MaxPlayers   int    `json:"max_players"`
	ViewDistance int    `json:"view_distance"`
	OnlineMode   bool   `json:"online_mode"`
	PVP          bool   `json:"pvp"`
	CommandBlock bool   `json:"command_block"`
	Autostart    bool   `json:"autostart"`
	LevelType    string `json:"level_type"`
	FlatPreset   string `json:"flat_preset"`
	Structures   bool   `json:"structures"`
	Hardcore     bool   `json:"hardcore"`
	CopyMods     bool   `json:"copy_mods,omitempty"`
	NewWorld     bool   `json:"new_world,omitempty"`
}

// flatPresets sind die Schichten für den Welttyp „flat“ (von unten nach oben).
var flatPresets = map[string]string{
	"classic": `{"biome":"minecraft:plains","layers":[{"block":"minecraft:bedrock","height":1},{"block":"minecraft:dirt","height":2},{"block":"minecraft:grass_block","height":1}]}`,
	"deep":    `{"biome":"minecraft:plains","layers":[{"block":"minecraft:bedrock","height":1},{"block":"minecraft:stone","height":59},{"block":"minecraft:dirt","height":3},{"block":"minecraft:grass_block","height":1}]}`,
	"void":    `{"biome":"minecraft:the_void","features":true,"layers":[{"block":"minecraft:air","height":1}]}`,
}

func oneOf(v string, list ...string) bool {
	for _, x := range list {
		if v == x {
			return true
		}
	}
	return false
}

func cleanLine(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > max {
		return "", false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return s, true
}

func cleanNames(s string) (string, error) {
	l := parseNames(s)
	for _, n := range l {
		if !reWLName.MatchString(n) {
			return "", fmt.Errorf("Ungültiger Spielername: %s", n)
		}
	}
	return strings.Join(l, ","), nil
}

// options prüft die Eingaben und übersetzt sie in Optionsschlüssel (ohne Port und Passwort).
func (in serverForm) options() (map[string]any, error) {
	name, ok := cleanLine(in.Name, 40)
	if !ok || name == "" {
		return nil, errors.New("Der Name muss 1 bis 40 Zeichen lang sein")
	}
	if !oneOf(in.Type, serverTypes...) {
		return nil, errors.New("Unbekannter Servertyp")
	}
	version := strings.TrimSpace(in.Version)
	if !reVersionOpt.MatchString(version) {
		return nil, errors.New("Ungültige Version, zum Beispiel 26.3 oder LATEST")
	}
	memory := strings.ToUpper(strings.TrimSpace(in.Memory))
	if mb := memMB(memory); mb < 512 || mb > 65536 {
		return nil, errors.New("Arbeitsspeicher bitte zwischen 512M und 64G angeben, zum Beispiel 2G")
	}
	if !oneOf(in.Mode, "survival", "creative", "adventure", "spectator") {
		return nil, errors.New("Ungültiger Spielmodus")
	}
	if !oneOf(in.Difficulty, "peaceful", "easy", "normal", "hard") {
		return nil, errors.New("Ungültige Schwierigkeit")
	}
	if in.MaxPlayers < 1 || in.MaxPlayers > 1000 {
		return nil, errors.New("Maximale Spieler: 1 bis 1000")
	}
	if in.ViewDistance < 2 || in.ViewDistance > 32 {
		return nil, errors.New("Sichtweite: 2 bis 32")
	}
	motd, ok := cleanLine(in.Motd, 120)
	if !ok {
		return nil, errors.New("Die Beschreibung (MOTD) ist zu lang oder enthält ungültige Zeichen")
	}
	if motd == "" {
		motd = name
	}
	seed, ok := cleanLine(in.Seed, 64)
	if !ok {
		return nil, errors.New("Der Seed ist zu lang oder enthält ungültige Zeichen")
	}
	ops, err := cleanNames(in.Ops)
	if err != nil {
		return nil, err
	}
	wl, err := cleanNames(in.Whitelist)
	if err != nil {
		return nil, err
	}
	// Ältere Aufrufe ohne Weltoptionen bekommen eine normale Welt.
	if in.LevelType == "" {
		in.LevelType = "normal"
	}
	if in.FlatPreset == "" {
		in.FlatPreset = "classic"
	}
	if !oneOf(in.LevelType, "normal", "flat", "large_biomes", "amplified") {
		return nil, errors.New("Unbekannter Welttyp")
	}
	gen := "{}"
	if flatPresets[in.FlatPreset] == "" {
		return nil, errors.New("Unbekannte Flachwelt-Vorlage")
	}
	if in.LevelType == "flat" {
		gen = flatPresets[in.FlatPreset]
	}
	return map[string]any{
		"LEVEL_TYPE": in.LevelType, "FLAT_PRESET": in.FlatPreset, "GENERATOR_SETTINGS": gen,
		"GENERATE_STRUCTURES": in.Structures, "HARDCORE": in.Hardcore,
		"SERVER_NAME": name, "TYPE": in.Type, "VERSION": version, "MEMORY": memory,
		"MODE": in.Mode, "DIFFICULTY": in.Difficulty, "MOTD": motd, "SEED": seed, "OPS": ops, "WHITELIST": wl,
		"MAX_PLAYERS": in.MaxPlayers, "VIEW_DISTANCE": in.ViewDistance, "ONLINE_MODE": in.OnlineMode, "PVP": in.PVP,
		"ENABLE_COMMAND_BLOCK": in.CommandBlock, "AUTOSTART": in.Autostart,
	}, nil
}

// levelName ist der Ordner der aktuellen Welt.
func levelName(o map[string]any) string {
	if s := optStr(o, "LEVEL"); s != "" {
		return s
	}
	return "world"
}

func worldExists(dir, level string) bool {
	_, err := os.Lstat(filepath.Join(dir, level))
	return err == nil
}

// nextLevel liefert einen freien Ordnernamen, damit die bisherige Welt erhalten bleibt.
func nextLevel(dir, current string) string {
	for i := 2; ; i++ {
		if l := fmt.Sprintf("world-%d", i); l != current && !worldExists(dir, l) {
			return l
		}
	}
}

func optOr(o map[string]any, k, def string) string {
	if s := optStr(o, k); s != "" {
		return s
	}
	return def
}

func formFrom(id string, o map[string]any) serverForm {
	structures := true
	if b, ok := o["GENERATE_STRUCTURES"].(bool); ok {
		structures = b
	}
	return serverForm{LevelType: optOr(o, "LEVEL_TYPE", "normal"), FlatPreset: optOr(o, "FLAT_PRESET", "classic"), Structures: structures, Hardcore: optBool(o, "HARDCORE"),
		ID: id, Name: optStr(o, "SERVER_NAME"), Type: optStr(o, "TYPE"), Version: optStr(o, "VERSION"), Memory: optStr(o, "MEMORY"),
		Mode: optStr(o, "MODE"), Difficulty: optStr(o, "DIFFICULTY"), Motd: optStr(o, "MOTD"), Seed: optStr(o, "SEED"),
		Ops: optStr(o, "OPS"), Whitelist: optStr(o, "WHITELIST"), MaxPlayers: optInt(o, "MAX_PLAYERS"), ViewDistance: optInt(o, "VIEW_DISTANCE"),
		OnlineMode: optBool(o, "ONLINE_MODE"), PVP: optBool(o, "PVP"), CommandBlock: optBool(o, "ENABLE_COMMAND_BLOCK"), Autostart: optBool(o, "AUTOSTART")}
}

/* ---------- API ---------- */

type serverOut struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Port     int         `json:"port"`
	Process  string      `json:"process"`
	Online   bool        `json:"online"`
	Players  int         `json:"players"`
	Busy     bool        `json:"busy"`
	HasWorld bool        `json:"has_world,omitempty"`
	Settings *serverForm `json:"settings,omitempty"`
}

func (a *App) summary() serverOut {
	st, _ := a.processState()
	s := a.col.Snapshot()
	out := serverOut{ID: a.id, Process: st, Online: s.Online && st != "stopped", Busy: a.busy.Load()}
	if out.Online {
		out.Players = s.PlayersOnline
	}
	return out
}

func (f *Fleet) list(w http.ResponseWriter, r *http.Request) {
	m := f.main.summary()
	m.Name, m.Port = "Hauptserver", 25565
	out := []serverOut{m}
	for _, a := range f.all() {
		o, err := a.store.Options()
		if err != nil {
			continue
		}
		s, set := a.summary(), formFrom(a.id, o)
		s.Name, s.Port, s.Settings = set.Name, optInt(o, "SERVER_PORT"), &set
		s.HasWorld = worldExists(a.root, levelName(o))
		out = append(out, s)
	}
	// Vorgaben für einen neuen Server: wie der Hauptserver, aber sparsam.
	def := formFrom("", readOptions(f.main.cfg.OptionsPaths))
	def.Name, def.Memory, def.Motd, def.Seed, def.Autostart, def.Hardcore = "", "2G", "", "", false, false
	if def.ViewDistance < 2 || def.ViewDistance > 10 {
		def.ViewDistance = 10
	}
	if def.MaxPlayers < 1 {
		def.MaxPlayers = 10
	}
	writeJSON(w, 200, map[string]any{
		"servers": out, "defaults": def, "types": serverTypes, "max": maxExtra,
		"can_create": f.main.cfg.ServersDir != "" && len(out) <= maxExtra, "mem_available_mb": memAvailableMB(),
	})
}

func (f *Fleet) freePort() int {
	used := map[int]bool{}
	for _, a := range f.all() {
		used[optInt(a.opts, "SERVER_PORT")] = true
	}
	for p := firstPort; p < firstPort+maxExtra; p++ {
		if !used[p] {
			return p
		}
	}
	return 0
}

func (f *Fleet) freeID(name string) string {
	base := slugify(name)
	for i := 1; ; i++ {
		id := base
		if i > 1 {
			id = fmt.Sprintf("%s-%d", base, i)
		}
		_, e1 := os.Lstat(f.cfgPath(id))
		_, e2 := os.Lstat(f.dataPath(id)) // Den Ordner eines entfernten Servers nie wiederverwenden.
		if errors.Is(e1, fs.ErrNotExist) && errors.Is(e2, fs.ErrNotExist) {
			return id
		}
	}
}

func (f *Fleet) create(w http.ResponseWriter, r *http.Request) {
	var in serverForm
	if !readJSON(w, r, &in) {
		return
	}
	opts, err := in.options()
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	if f.main.cfg.ServersDir == "" {
		httpErr(w, 409, "Weitere Server sind hier nicht verfügbar")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	port := f.freePort()
	if port == 0 {
		httpErr(w, 409, fmt.Sprintf("Es sind höchstens %d zusätzliche Server möglich", maxExtra))
		return
	}
	pw, err := randomPassword()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	opts["SERVER_PORT"], opts["RCON_PASSWORD"] = port, pw
	if err := os.MkdirAll(f.main.cfg.ServersDir, 0o700); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	id := f.freeID(in.Name)
	if err := writeFileAtomic(f.cfgPath(id), opts); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	a, err := f.open(id)
	if err != nil {
		os.Remove(f.cfgPath(id))
		httpErr(w, 500, err.Error())
		return
	}
	if in.CopyMods {
		a.busy.Store(true)
		a.jobs.Start("Mods und Konfiguration kopieren", func(p func(int64, int64)) error {
			defer a.busy.Store(false)
			return a.copyFromMain(p)
		})
	}
	f.listMu.Lock()
	f.extra[id] = a
	f.listMu.Unlock()
	a.background()
	log.Printf("Server angelegt: %s (Port %d)", id, port)
	writeJSON(w, 200, map[string]any{"id": id, "port": port})
}

func (f *Fleet) update(w http.ResponseWriter, r *http.Request) {
	var in serverForm
	if !readJSON(w, r, &in) {
		return
	}
	opts, err := in.options()
	if err != nil {
		httpErr(w, 400, err.Error())
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.get(in.ID)
	if a == nil {
		httpErr(w, 404, "Server nicht gefunden")
		return
	}
	old, err := a.store.Options()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	// Neue Welt: nur der Ordnername wechselt, die bisherige Welt bleibt liegen.
	if level := levelName(old); in.NewWorld && worldExists(a.root, level) {
		opts["LEVEL"] = nextLevel(a.root, level)
	}
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	if err := a.store.Save(opts, keys...); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	st, _ := a.processState()
	writeJSON(w, 200, map[string]any{"ok": true, "restart_needed": st == "running"})
}

func (f *Fleet) remove(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string `json:"id"`
		Confirm string `json:"confirm"`
		Files   bool   `json:"files"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.get(in.ID)
	if a == nil {
		httpErr(w, 404, "Server nicht gefunden")
		return
	}
	o, err := a.store.Options()
	if err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if strings.TrimSpace(in.Confirm) != optStr(o, "SERVER_NAME") {
		httpErr(w, 400, "Der eingegebene Name stimmt nicht")
		return
	}
	if a.busy.Load() {
		httpErr(w, 409, "Es werden noch Dateien kopiert")
		return
	}
	if st, _ := a.processState(); st == "running" {
		httpErr(w, 409, "Stoppe den Server zuerst")
		return
	}
	// Erst die Einstellungen wegnehmen (dann startet hamc-servers den Wächter nicht neu), dann den Wächter beenden.
	cfgFile := f.cfgPath(a.id)
	parked := cfgFile + ".removed"
	if err := os.Rename(cfgFile, parked); err != nil {
		httpErr(w, 500, err.Error())
		return
	}
	if err := a.quitSupervisor(f.main.cfg.QuitWait); err != nil {
		_ = os.Rename(parked, cfgFile)
		httpErr(w, 409, err.Error())
		return
	}
	close(a.stop)
	a.rcon.Close()
	f.listMu.Lock()
	delete(f.extra, a.id)
	f.listMu.Unlock()
	_ = os.Remove(parked)
	resp := map[string]any{"ok": true}
	if in.Files {
		if err := f.removeData(a.id); err != nil {
			resp["files_error"] = err.Error()
		}
	}
	log.Printf("Server entfernt: %s (Dateien gelöscht: %v)", a.id, in.Files)
	writeJSON(w, 200, resp)
}

// removeData löscht ausschließlich /data/hamc-servers/<id>.
func (f *Fleet) removeData(id string) error {
	if !reServerID.MatchString(id) {
		return errors.New("ungültige Server-Kennung")
	}
	dir := f.dataPath(id)
	for _, p := range []string{filepath.Dir(dir), dir} {
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !fi.IsDir() { // lehnt auch Symlinks ab
			return errors.New("Der Serverordner ist kein normaler Ordner")
		}
	}
	return os.RemoveAll(dir)
}

func (a *App) quitSupervisor(wait time.Duration) error {
	state := filepath.Join(a.cfg.CtlDir, "state")
	if _, err := os.Stat(state); err != nil {
		return nil // Der Wächter läuft (noch) nicht.
	}
	quit := filepath.Join(a.cfg.CtlDir, "quit")
	if err := os.WriteFile(quit, []byte("quit\n"), 0o644); err != nil {
		return err
	}
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if _, err := os.Stat(state); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	os.Remove(quit)
	return errors.New("Der Server reagiert nicht, versuche es gleich noch einmal")
}

// dispatch leitet /api/s/<id>/… an den zusätzlichen Server weiter.
func (f *Fleet) dispatch(w http.ResponseWriter, r *http.Request) {
	id, rest, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/s/"), "/")
	a := f.get(id)
	if !ok || a == nil {
		httpErr(w, 404, "Server nicht gefunden")
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path, r2.URL.RawPath = "/api/"+rest, ""
	a.apiMux().ServeHTTP(w, r2)
}

// memMB rechnet „2G“ oder „1536M“ in MB um (0 = ungültig).
func memMB(s string) int {
	m := reMemory.FindStringSubmatch(s)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	if m[2] == "G" {
		n *= 1024
	}
	return n
}
