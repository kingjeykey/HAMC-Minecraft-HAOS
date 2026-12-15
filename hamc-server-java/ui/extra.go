package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

/* ---------- Start eines zusätzlichen Servers ---------- */

// „hamc-ui run-server <id>“ startet einen zusätzlichen Server. Die Startskripte des Basis-Images
// arbeiten fest mit /data. Darum bekommt jeder zusätzliche Server eine Kopie der Skripte, in der
// /data durch den eigenen Ordner ersetzt ist. Danach übernimmt das Startskript diesen Prozess.

// envKeep sind die einzigen Variablen, die vom Add-on übernommen werden. Optionen des
// Hauptservers und das Supervisor-Token gehen so nie an zusätzliche Server.
var envKeep = []string{"PATH", "JAVA_HOME", "JAVA_VERSION", "LANG", "LANGUAGE", "LC_ALL", "TZ", "TERM"}

// envOptions sind die Einstellungen, die das Basis-Image als Umgebungsvariablen kennt.
var envOptions = []string{"SERVER_NAME", "TYPE", "VERSION", "MEMORY", "MODE", "DIFFICULTY", "MOTD", "OPS", "WHITELIST",
	"MAX_PLAYERS", "VIEW_DISTANCE", "ONLINE_MODE", "PVP", "ENABLE_COMMAND_BLOCK", "SERVER_PORT", "RCON_PASSWORD",
	"LEVEL_TYPE", "GENERATOR_SETTINGS", "GENERATE_STRUCTURES", "HARDCORE"}

func randomPassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func envValue(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case int:
		return strconv.Itoa(t)
	}
	return ""
}

func extraEnv(opts map[string]any, dir string, uid, gid int) []string {
	var env []string
	for _, k := range envKeep {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	for _, k := range envOptions {
		if v := envValue(opts[k]); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return append(env, "EULA=TRUE", "LEVEL="+levelName(opts), "SEED="+envValue(opts["SEED"]), "ENABLE_RCON=true", "HOME="+dir,
		"RCON_PORT="+strconv.Itoa(optInt(opts, "SERVER_PORT")+rconPortShift),
		"UID="+strconv.Itoa(uid), "GID="+strconv.Itoa(gid))
}

func isPathChar(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z'
}

// rewriteDataPath ersetzt den festen Ordner /data durch dir, aber nicht /datapacks oder ${X}/data.
// Es wird nur der Originaltext geprüft, denn dir liegt selbst unter /data.
func rewriteDataPath(b []byte, dir string) []byte {
	const old = "/data"
	var out bytes.Buffer
	pos := 0
	for {
		i := bytes.Index(b[pos:], []byte(old))
		if i < 0 {
			out.Write(b[pos:])
			return out.Bytes()
		}
		start := pos + i
		end := start + len(old)
		before := start == 0 || !(isPathChar(b[start-1]) || b[start-1] == '}' || b[start-1] == '.')
		after := end == len(b) || !(isPathChar(b[end]) || b[end] == '-')
		out.Write(b[pos:start])
		if before && after {
			out.WriteString(dir)
		} else {
			out.WriteString(old)
		}
		pos = end
	}
}

func prepareScripts(src, dst, dir string) error {
	if err := os.RemoveAll(dst); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(to, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(to, rewriteDataPath(b, dir), 0o755)
	})
}

func runServer(cfg Config, id string) error {
	if !reServerID.MatchString(id) {
		return errors.New("ungültige Server-Kennung")
	}
	opts, err := (&fileStore{path: filepath.Join(cfg.ServersDir, id+".json")}).Options()
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(cfg.DataDir)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, extraFolder, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	_ = os.Lchown(dir, cfg.UID, cfg.GID)

	// Die Ausgabe geht in eine eigene Datei, damit das Protokoll des Hauptservers sauber bleibt.
	lf, err := os.OpenFile(filepath.Join(dir, startLogName), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|os.O_APPEND|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_ = lf.Chown(cfg.UID, cfg.GID)
	for _, fd := range []int{1, 2} {
		if err := syscall.Dup3(int(lf.Fd()), fd, 0); err != nil {
			return err
		}
	}

	scripts := filepath.Join(cfg.CtlDir, "scripts", id)
	if err := prepareScripts(cfg.ScriptsDir, scripts, dir); err != nil {
		return fmt.Errorf("Startskripte vorbereiten: %w", err)
	}
	// Der Hauptserver hat Vorrang: weniger Rechenzeit für diesen Server, und bei vollem
	// Arbeitsspeicher beendet der Kernel zuerst ihn. Beides vererbt sich an Java.
	if err := os.WriteFile("/proc/self/oom_score_adj", []byte("900"), 0o644); err != nil {
		fmt.Println("[hamc] Hinweis: oom_score_adj nicht gesetzt:", err)
	}
	if err := syscall.Setpriority(syscall.PRIO_PROCESS, 0, 5); err != nil {
		fmt.Println("[hamc] Hinweis: Priorität nicht gesetzt:", err)
	}
	if err := os.Chdir(dir); err != nil {
		return err
	}
	start := filepath.Join(scripts, "start")
	return syscall.Exec(start, []string{start}, extraEnv(opts, dir, cfg.UID, cfg.GID))
}

/* ---------- Hilfen für die Oberfläche ---------- */

// protectedPath: Die Ordner der zusätzlichen Server lassen sich nicht über die Dateien des
// Hauptservers löschen oder umbenennen, dafür gibt es „Server entfernen“.
func (a *App) protectedPath(abs string) bool {
	if a.id != "" {
		return false
	}
	base := filepath.Join(a.root, extraFolder)
	if abs == base {
		_, err := os.Lstat(base)
		return err == nil
	}
	return filepath.Dir(abs) == base && a.fleet != nil && a.fleet.get(filepath.Base(abs)) != nil
}

func (a *App) consoleLog() string {
	if a.id != "" {
		return filepath.Join(a.root, startLogName) // zeigt auch die Installation beim ersten Start
	}
	return filepath.Join(a.root, "logs", "latest.log")
}

// copyFromMain übernimmt Mods, Plugins und Konfiguration des Hauptservers, nie die Welt.
func (a *App) copyFromMain(progress func(done, total int64)) error {
	src := a.parent.root
	type item struct{ from, to string }
	var files []item
	var total, done int64
	for _, top := range []string{"mods", "plugins", "config"} {
		base := filepath.Join(src, top)
		if fi, err := os.Lstat(base); err != nil || !fi.IsDir() {
			continue
		}
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(src, p)
			if err != nil {
				return err
			}
			to := filepath.Join(a.root, rel)
			if d.IsDir() {
				return os.MkdirAll(to, 0o755)
			}
			if !d.Type().IsRegular() {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				return err
			}
			files = append(files, item{p, to})
			total += fi.Size()
			return nil
		})
		if err != nil {
			return err
		}
	}
	if total+(1<<30) > a.diskFree() {
		return errors.New("Zu wenig freier Speicherplatz")
	}
	for _, it := range files {
		n, err := copyFile(it.from, it.to)
		if err != nil {
			return err
		}
		done += n
		progress(done, total)
	}
	a.chownTree(a.root)
	return nil
}

func copyFile(from, to string) (int64, error) {
	in, err := os.Open(from)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
}

var memInfoPath = "/proc/meminfo"

// memAvailableMB liefert den freien Arbeitsspeicher des Rechners (0 = unbekannt).
func memAvailableMB() int {
	b, err := os.ReadFile(memInfoPath)
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemAvailable:" {
			kb, _ := strconv.Atoi(f[1])
			return kb / 1024
		}
	}
	return 0
}

// memoryProblem meldet, wenn der Start eines zusätzlichen Servers den Arbeitsspeicher füllen könnte.
func (a *App) memoryProblem() string {
	if a.id == "" {
		return ""
	}
	o, err := a.store.Options()
	if err != nil {
		return ""
	}
	need, free := memMB(optStr(o, "MEMORY"))+512, memAvailableMB()
	if free == 0 || free >= need {
		return ""
	}
	return fmt.Sprintf("Es sind nur %d MB Arbeitsspeicher frei, der Server braucht bis zu %d MB.", free, need)
}

// terminate beendet einen zusätzlichen Server, der per RCON (noch) nicht erreichbar ist.
func (a *App) terminate() error {
	b, err := os.ReadFile(filepath.Join(a.cfg.CtlDir, "pid"))
	if err != nil {
		return errNoRcon
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return errNoRcon
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}
