// Package bundle collects what a diagnosis needs from the data location into
// one archive, with secrets masked: what `nestbox diag bundle` writes.
package bundle

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// Fixed values of the diagnostic bundle.
const (
	// LogTail is how much of the end of each log file the bundle keeps.
	LogTail = 1 << 20
	// logFilesMax is how many log files, the newest, the bundle takes.
	logFilesMax = 12
	// eventsTimeout bounds the read of the events.
	eventsTimeout = 10 * time.Second
	// maskedValue stands for a secret's value in the bundle's copy of a
	// settings file.
	maskedValue = "[masked]"
)

// secretKey matches a settings key whose value is a secret.
var secretKey = regexp.MustCompile(`(?i)token|password|secret|authorization|cookie|api[_-]?key|credential`)

// MaskSecrets returns a settings file's text with the value of every key that
// names a secret replaced, a value that runs over several lines included. A
// text it cannot read to the end, or that ends inside a secret's value, is an
// error, so that no part of a secret is kept.
func MaskSecrets(text string) (string, error) {
	var out strings.Builder
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	open, closer := 0, "" // brackets or the quotes left open by a masked multi-line value
	for sc.Scan() {
		line := sc.Text()
		switch {
		case closer != "":
			if strings.Contains(line, closer) {
				closer = ""
			}
			continue
		case open > 0:
			open += bracketBalance(line)
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		trimmed := strings.TrimSpace(key)
		if ok && !strings.HasPrefix(trimmed, "#") && secretKey.MatchString(trimmed) {
			fmt.Fprintf(&out, "%s= %q\n", key, maskedValue)
			v := strings.TrimSpace(val)
			for _, q := range []string{`"""`, `'''`} {
				if strings.HasPrefix(v, q) && !strings.Contains(v[len(q):], q) {
					closer = q
				}
			}
			if bal := bracketBalance(val); closer == "" && bal > 0 {
				open = bal
			}
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if open > 0 || closer != "" {
		return "", errors.New("a secret's value does not end")
	}
	return out.String(), nil
}

// bracketBalance counts the brackets and braces a line opens minus those it
// closes, outside quoted text.
func bracketBalance(s string) int {
	n, quote := 0, rune(0)
	for _, c := range s {
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '[' || c == '{':
			n++
		case c == ']' || c == '}':
			n--
		}
	}
	return n
}

// Entry is one file of the archive.
type Entry struct {
	Name string
	Data []byte
	Mod  time.Time
}

// tailOf is the last max bytes of the file, from the start of a line.
func tailOf(path string, max int64) ([]byte, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, time.Time{}, err
	}
	start := int64(0)
	if fi.Size() > max {
		start = fi.Size() - max
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return nil, time.Time{}, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, time.Time{}, err
	}
	if start > 0 {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b, fi.ModTime(), nil
}

// info is versions.json: what runs and what is installed.
type info struct {
	Nestbox     string   `json:"nestbox"`
	Environment string   `json:"environment"`
	Platform    string   `json:"platform"`
	Link        string   `json:"bin_link"`
	NestboxDirs []string `json:"nestbox_versions"`
	ClaudeDirs  []string `json:"claude_versions"`
	Written     string   `json:"written"`
}

func dirNames(dir string) []string {
	ents, _ := os.ReadDir(dir)
	var out []string
	for _, e := range ents {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

// Source is where a bundle is collected from.
type Source struct {
	Layout  layout.Layout
	Version string   // nestbox's
	Reader  int      // the database format version this program reads
	Logs    []string // the log files
	Clock   clock.Clock
}

// Gather collects what the bundle holds from the data location, with no
// warden, and the notes about what it could not read.
func Gather(src Source) ([]Entry, []string) {
	lay := src.Layout
	now := src.Clock.Now()
	var entries []Entry
	var notes []string
	add := func(name string, data []byte, mod time.Time) {
		entries = append(entries, Entry{Name: name, Data: data, Mod: mod})
	}
	// Recent logs: the newest files' last bytes.
	type stamped struct {
		path string
		mod  time.Time
	}
	var files []stamped
	for _, n := range src.Logs {
		if fi, err := os.Stat(n); err == nil {
			files = append(files, stamped{n, fi.ModTime()})
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > logFilesMax {
		files = files[:logFilesMax]
	}
	for _, f := range files {
		b, mod, err := tailOf(f.path, LogTail)
		if err != nil {
			notes = append(notes, fmt.Sprintf("logs/%s: %v", filepath.Base(f.path), err))
			continue
		}
		add("logs/"+filepath.Base(f.path), b, mod)
	}
	// Status, the keeper's state and the settings, as files.
	file := func(name, path string, mask func([]byte) ([]byte, error)) {
		b, err := os.ReadFile(path)
		switch {
		case os.IsNotExist(err):
			notes = append(notes, name+": not present")
		case err != nil:
			notes = append(notes, fmt.Sprintf("%s: %v", name, err))
		default:
			if mask != nil {
				if b, err = mask(b); err != nil {
					notes = append(notes, fmt.Sprintf("%s: left out, it could not be masked: %v", name, err))
					return
				}
			}
			add(name, b, now)
		}
	}
	settingsMask := func(b []byte) ([]byte, error) { t, err := MaskSecrets(string(b)); return []byte(t), err }
	file("status.json", lay.StatusJSON(), nil)
	file("keeper.json", lay.KeeperFile(), maskEnv)
	if _, err := os.Stat(lay.KeeperState()); err == nil { // of a version before this one's form
		file("keeper-state.json", lay.KeeperState(), maskEnv)
	}
	file("settings/host.toml", lay.HostSettings(), settingsMask)
	file("settings/folders.toml", lay.FolderSettings(), settingsMask)
	file("settings/rules.toml", lay.RulesSettings(), settingsMask)
	// Versions.
	link, _ := os.Readlink(lay.Bin())
	versions := info{Nestbox: src.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH, Link: link,
		NestboxDirs: dirNames(lay.NestboxVersions()), ClaudeDirs: dirNames(lay.ClaudeVersions()), Written: now.UTC().Format(time.RFC3339)}
	if e, err := layout.Detect(runtime.GOOS, os.Getenv, func(p string) bool { _, err := os.Stat(p); return err == nil }); err == nil {
		versions.Environment = e.String()
	}
	b, _ := json.MarshalIndent(versions, "", "  ")
	add("versions.json", b, now)
	// Events, from the database opened for reading only.
	if b, err := readEvents(lay, src.Reader, src.Clock); err != nil {
		notes = append(notes, fmt.Sprintf("events: %v", err))
	} else {
		add("events.json", b, now)
	}
	return entries, notes
}

// maskEnv masks the value of every variable in the launch specs' "env"
// lists of the keeper's state: they come from the login shell and may hold
// tokens. The names stay, since they are what a diagnosis needs.
func maskEnv(b []byte) ([]byte, error) {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return nil, err
	}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for k, val := range t {
				if list, ok := val.([]any); ok && k == "env" {
					for i, e := range list {
						if s, ok := e.(string); ok {
							if name, value, found := strings.Cut(s, "="); found && value != "" {
								list[i] = name + "=" + maskedValue
							}
						}
					}
					continue
				}
				walk(val)
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return json.MarshalIndent(v, "", "  ")
}

// readEvents lists every event as JSON, with the database opened read-only.
func readEvents(lay layout.Layout, reader int, clk clock.Clock) ([]byte, error) {
	db, err := store.OpenReadOnly(lay.DB(), reader)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	st, err := events.New(db, events.Options{})
	if err != nil {
		return nil, err
	}
	ctx, cancel := clock.WithTimeout(context.Background(), clk, eventsTimeout)
	defer cancel()
	evs, err := st.List(ctx, true)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID      int64             `json:"id"`
		Code    string            `json:"code"`
		Kind    string            `json:"kind"`
		Host    string            `json:"host"`
		Folder  string            `json:"folder,omitempty"`
		What    string            `json:"what"`
		ToDo    string            `json:"to_do,omitempty"`
		State   string            `json:"state"`
		Started time.Time         `json:"started"`
		Updated time.Time         `json:"updated"`
		Ended   *time.Time        `json:"ended,omitempty"`
		Fields  map[string]string `json:"fields,omitempty"`
	}
	rows := make([]row, 0, len(evs))
	for _, e := range evs {
		x := row{ID: e.ID, Code: e.Code, Kind: e.Kind.String(), Host: e.Host, Folder: e.Folder, What: e.What, ToDo: e.ToDo,
			State: string(e.State), Started: e.Started, Updated: e.Updated, Fields: e.Fields}
		if !e.Ended.IsZero() {
			t := e.Ended
			x.Ended = &t
		}
		rows = append(rows, x)
	}
	return json.MarshalIndent(rows, "", "  ")
}

// Write writes the entries to a gzip-compressed tar file that only its
// owner can read.
func Write(path string, entries []Entry) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, layout.FileMode)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
		}
	}()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.Name, Mode: 0o600, Size: int64(len(e.Data)), ModTime: e.Mod}
		if err = tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err = tw.Write(e.Data); err != nil {
			return err
		}
	}
	if err = tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}
