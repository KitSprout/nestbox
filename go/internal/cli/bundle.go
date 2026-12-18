package cli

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
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Fixed values of the diagnostic bundle.
const (
	// bundleLogTail is how much of the end of each log file the bundle keeps.
	bundleLogTail = 1 << 20
	// bundleLogFiles is how many log files, the newest, the bundle takes.
	bundleLogFiles = 12
	// bundleEventsTimeout bounds the read of the events.
	bundleEventsTimeout = 10 * time.Second
	// maskedValue stands for a secret's value in the bundle's copy of a
	// settings file.
	maskedValue = "[masked]"
)

// secretKey matches a settings key whose value is a secret.
var secretKey = regexp.MustCompile(`(?i)token|password|secret|authorization|cookie|api_?key|credential`)

// MaskSecrets returns a settings file's text with the value of every key that
// names a secret replaced, a value that runs over several lines included.
func MaskSecrets(text string) string {
	var out strings.Builder
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64<<10), logLineMax)
	open := 0 // brackets left open by a masked multi-line value
	for sc.Scan() {
		line := sc.Text()
		if open > 0 {
			open += bracketBalance(line)
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		trimmed := strings.TrimSpace(key)
		if ok && !strings.HasPrefix(trimmed, "#") && secretKey.MatchString(trimmed) {
			fmt.Fprintf(&out, "%s= %q\n", key, maskedValue)
			if bal := bracketBalance(val); bal > 0 {
				open = bal
			}
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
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

// bundleEntry is one file of the archive.
type bundleEntry struct {
	name string
	data []byte
	mod  time.Time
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

// bundleInfo is versions.json: what runs and what is installed.
type bundleInfo struct {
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

// gather collects what the bundle holds from the data location, with no
// warden, and the notes about what it could not read.
func (r *run) gather() ([]bundleEntry, []string) {
	lay := r.env.Layout
	now := r.env.Clock.Now()
	var entries []bundleEntry
	var notes []string
	add := func(name string, data []byte, mod time.Time) {
		entries = append(entries, bundleEntry{name: name, data: data, mod: mod})
	}
	// Recent logs: the newest files' last bytes.
	names, err := logFiles(lay.Logs())
	if err != nil {
		notes = append(notes, fmt.Sprintf("logs: %v", err))
	}
	type stamped struct {
		path string
		mod  time.Time
	}
	var files []stamped
	for _, n := range names {
		if fi, err := os.Stat(n); err == nil {
			files = append(files, stamped{n, fi.ModTime()})
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	if len(files) > bundleLogFiles {
		files = files[:bundleLogFiles]
	}
	for _, f := range files {
		b, mod, err := tailOf(f.path, bundleLogTail)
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
	settingsMask := func(b []byte) ([]byte, error) { return []byte(MaskSecrets(string(b))), nil }
	file("status.json", lay.StatusJSON(), nil)
	file("keeper-state.json", lay.KeeperState(), maskEnv)
	file("settings/host.toml", lay.HostSettings(), settingsMask)
	file("settings/folders.toml", lay.FolderSettings(), settingsMask)
	file("settings/rules.toml", lay.RulesSettings(), settingsMask)
	// Versions.
	link, _ := os.Readlink(lay.Bin())
	info := bundleInfo{Nestbox: r.env.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH, Link: link,
		NestboxDirs: dirNames(lay.NestboxVersions()), ClaudeDirs: dirNames(lay.ClaudeVersions()), Written: now.UTC().Format(time.RFC3339)}
	if e, err := layout.Detect(runtime.GOOS, os.Getenv, func(p string) bool { _, err := os.Stat(p); return err == nil }); err == nil {
		info.Environment = e.String()
	}
	b, _ := json.MarshalIndent(info, "", "  ")
	add("versions.json", b, now)
	// Events, from the database opened for reading only.
	if b, err := readEvents(lay, r.env.Reader, r.env.Clock); err != nil {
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
	ctx, cancel := clock.WithTimeout(context.Background(), clk, bundleEventsTimeout)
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

// runBundle is nestbox diag bundle: one archive of the recent logs, the
// status, the versions, the events, the settings with secrets masked and the
// keeper's state, written to the current folder. It needs no warden.
func runBundle(r *run, c command, p parsed) int {
	if len(p.args) > 0 {
		return r.usage(&c, "unexpected argument %q", p.args[0])
	}
	entries, notes := r.gather()
	if len(notes) > 0 {
		entries = append(entries, bundleEntry{name: "notes.txt", data: []byte(strings.Join(notes, "\n") + "\n"), mod: r.env.Clock.Now()})
	}
	dir := r.env.OutDir
	if dir == "" {
		dir = "."
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	// The name has the second; a bundle made in a second that already has one
	// gets a number, and no file is overwritten.
	stamp := r.env.Clock.Now().UTC().Format("20060102T150405Z")
	path := filepath.Join(dir, "nestbox-bundle-"+stamp+".tar.gz")
	var err error
	for n := 2; n < 100; n++ {
		if err = writeArchive(path, entries); !errors.Is(err, fs.ErrExist) {
			break
		}
		path = filepath.Join(dir, fmt.Sprintf("nestbox-bundle-%s-%d.tar.gz", stamp, n))
	}
	if err != nil {
		r.errf("The bundle could not be written: %v.", err)
		return api.ExitError
	}
	if r.json {
		b, _ := json.Marshal(map[string]any{"path": path, "files": len(entries), "notes": notes})
		return r.printJSON(b)
	}
	home, _ := os.UserHomeDir()
	r.say("%s is written (%d files).", textfmt.HomePath(path, home), len(entries))
	for _, n := range notes {
		// An absent settings file is normal, its defaults applying: the
		// archive's notes say so, the text does not.
		if !strings.HasPrefix(n, "settings/") || !strings.HasSuffix(n, ": not present") {
			r.say("Left out: %s", n)
		}
	}
	return api.ExitOK
}

// writeArchive writes the entries to a gzip-compressed tar file that only its
// owner can read.
func writeArchive(path string, entries []bundleEntry) (err error) {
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
		hdr := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.data)), ModTime: e.mod}
		if err = tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err = tw.Write(e.data); err != nil {
			return err
		}
	}
	if err = tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}
