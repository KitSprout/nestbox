package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type options struct{ nestbox, data, perf, tests string }

// sources is what the report is made from. A source that could not be read
// is left empty, and missing says why.
type sources struct {
	// from is the start of what the report covers: the folders' record may
	// begin later than the days asked for.
	from    time.Time
	status  *hostStatus
	states  []folderState
	history []folderDay
	events  []event
	ops     []op
	hooks   *hookCounts
	own     []ownRecord
	disk    []disk
	perf    *perfFile
	tests   *testFile
	missing []string
	// useGaps are the sources of Use that could not be read, while the
	// status could.
	useGaps []string
}

// answerForm is the form of nestbox's answers in JSON that this tool reads. The
// one before has the same names for all that it reads, so it is taken too.
const answerForm = 3

type hostStatus struct {
	Schema  int    `json:"schema"`
	Host    string `json:"host"`
	Version string `json:"nestbox_version"`
	Claude  struct {
		Version string `json:"version"`
	} `json:"claude_code"`
	Folders []folderNow `json:"folders"`
}

type folderNow struct {
	Folder   string  `json:"folder"`
	MemoryMB float64 `json:"memory_mb"`
}

type folderState struct {
	Folder string     `json:"folder"`
	Since  time.Time  `json:"since"`
	Until  *time.Time `json:"until"` // nil: it lasts
	State  string     `json:"state"`
	Reason string     `json:"reason"`
}

type folderDay struct {
	Day       string `json:"day"`
	Folder    string `json:"folder"`
	Restarts  int    `json:"restarts"`
	Unplanned int    `json:"unplanned_restarts"`
}

type event struct {
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

// op is one kind of request the warden answered.
type op struct {
	Name   string  `json:"op"`
	Count  int     `json:"count"`
	Median float64 `json:"p50_ms"`
	High   float64 `json:"p95_ms"`
	Max    float64 `json:"max_ms"`
}

// The outcomes the hook program writes to its trace.
const (
	hookSent    = "sent"
	hookKept    = "spooled"
	hookRefused = "refused"
	hookFailed  = "error"
)

// hookCounts are the outcomes of the hook runs that carried a signal. Kept
// ones waited in a file until the warden read them, NoAnswer of them although
// it was running. Refused ones came from a Claude Code nestbox does not keep;
// one refused for another reason is lost.
type hookCounts struct{ Sent, Kept, NoAnswer, Refused, Lost int }

// ownRecord is what nestbox recorded of itself in one hour.
type ownRecord struct {
	T      time.Time `json:"t"`
	Warden float64   `json:"warden_rss_bytes"`
	Keeper float64   `json:"keeper_rss_bytes"`
	CPU    float64   `json:"warden_cpu_ms"`
}

type disk struct {
	Name string  `json:"name"`
	MB   float64 `json:"mb"`
}

type perfTimes struct {
	Median float64 `json:"p50_ms"`
	High   float64 `json:"p95_ms"`
	Runs   int     `json:"runs"`
}

// perfFile is the file tools/perf writes.
type perfFile struct {
	Schema     int       `json:"schema"`
	MeasuredAt time.Time `json:"measured_at"`
	OS         string    `json:"os"`
	Old        struct {
		Ref string `json:"ref"`
	} `json:"old"`
	New struct {
		Commit string `json:"commit"`
	} `json:"new"`
	Cases []struct {
		Name      string     `json:"name"`
		Old       *perfTimes `json:"old"`
		New       perfTimes  `json:"new"`
		ChangeMS  *float64   `json:"change_ms"`
		ChangePct *float64   `json:"change_pct"`
		Verdict   string     `json:"verdict"`
	} `json:"cases"`
}

// testFile is the file the gate writes after a run of every test.
type testFile struct {
	Schema     int       `json:"schema"`
	MeasuredAt time.Time `json:"measured_at"`
	OS         string    `json:"os"`
	Commit     string    `json:"commit"`
	Changed    bool      `json:"changed"`
	Runs       []testRun `json:"runs"`
}

type testRun struct {
	Kind     string        `json:"kind"`
	Passed   int           `json:"passed"`
	Failed   int           `json:"failed"`
	Skipped  int           `json:"skipped"`
	Seconds  float64       `json:"seconds"`
	Budget   float64       `json:"budget_s"`
	Packages []testPackage `json:"packages"`
}

type testPackage struct {
	Name    string  `json:"name"`
	Seconds float64 `json:"seconds"`
	Budget  float64 `json:"budget_s"`
}

// commandTime is how long one nestbox command may take.
const commandTime = 30 * time.Second

// collect reads every source. It only asks and reads; nothing of the
// installed nestbox changes.
func collect(ctx context.Context, o options, since, now time.Time) *sources {
	s := &sources{from: since}
	miss := func(what string, err error) {
		if err != nil {
			s.missing = append(s.missing, what+": "+err.Error())
		}
	}
	back := fmt.Sprintf("%dh", int(now.Sub(since).Hours()))
	ask := func(what string, into any, args ...string) error {
		err := askNestbox(ctx, o.nestbox, into, append(args, "--json")...)
		miss(what, err)
		return err
	}
	gap := func(what string, err error) {
		if err != nil {
			s.useGaps = append(s.useGaps, what)
		}
	}
	status, err := askStatus(ctx, o.nestbox)
	if err != nil {
		miss("the host's status", err)
	} else {
		s.status = status
		var states struct{ Rows []folderState }
		gap("when folders were online", ask("when folders were online", &states, "folders", "states", "--since", back, "--limit", "0"))
		var history struct{ Rows []folderDay }
		gap("the restarts", ask("the restarts", &history, "folders", "history", "--since", back, "--limit", "0"))
		var events struct{ Rows []event }
		gap("the events", ask("the events", &events, "events", "--all", "--limit", "0"))
		var ops opRows
		_ = ask("the request timings", &ops, "diag", "perf", "--since", back)
		s.ops = ops
		s.states, s.history, s.events = states.Rows, history.Rows, events.Rows
		if first := firstRecord(s.states); first.After(since) {
			s.from = first
		}
	}
	s.hooks, err = readHooks(filepath.Join(o.data, "logs", "hooks"), s.from)
	miss("the hooks", err)
	if s.status != nil {
		gap("the hooks", err)
	}
	s.own, err = readOwn(filepath.Join(o.data, "logs"), since)
	miss("nestbox's own figures", err)
	s.disk, err = readDisk(o.data)
	miss("the disk use", err)
	s.perf, err = readFile[perfFile](o.perf, func(p *perfFile) int { return p.Schema })
	miss("the speed comparison (cd tools/perf && go run .)", err)
	s.tests, err = readFile[testFile](o.tests, func(t *testFile) int { return t.Schema })
	miss("the test results (cd tools/gate && go run . all)", err)
	return s
}

// opRows are the request timings: the rows of the answer, which was the list
// alone in the form before.
type opRows []op

func (o *opRows) UnmarshalJSON(b []byte) error {
	var answer struct{ Rows []op }
	if json.Unmarshal(b, &answer) == nil {
		*o = answer.Rows
		return nil
	}
	return json.Unmarshal(b, (*[]op)(o))
}

// firstRecord is when the folders' record begins; zero when there is none.
func firstRecord(states []folderState) time.Time {
	var first time.Time
	for _, st := range states {
		if first.IsZero() || st.Since.Before(first) {
			first = st.Since
		}
	}
	return first
}

// askStatus reads the host's status. An answer of another form is an error:
// its members have other names, and would read as nothing.
func askStatus(ctx context.Context, exe string) (*hostStatus, error) {
	b := json.RawMessage{}
	if err := askNestbox(ctx, exe, &b, "status", "--json"); err != nil {
		return nil, err
	}
	var form struct{ Schema int }
	if err := json.Unmarshal(b, &form); err != nil {
		return nil, err
	}
	if form.Schema != answerForm && form.Schema != answerForm-1 {
		return nil, fmt.Errorf("the installed nestbox answers in form %d, and this tool reads form %d", form.Schema, answerForm)
	}
	s := new(hostStatus)
	return s, json.Unmarshal(b, s)
}

func askNestbox(ctx context.Context, exe string, into any, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, commandTime)
	defer cancel()
	out, err := exec.CommandContext(ctx, exe, args...).Output()
	if err != nil {
		var ended *exec.ExitError
		if errors.As(err, &ended) {
			if said, _, _ := strings.Cut(strings.TrimSpace(string(ended.Stderr)+string(out)), "\n"); said != "" {
				return errors.New(said)
			}
		}
		return err
	}
	return json.Unmarshal(out, into)
}

func readFile[T any](path string, schema func(*T) int) (*T, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("there is no %s", path)
	}
	if err != nil {
		return nil, err
	}
	v := new(T)
	if err := json.Unmarshal(b, v); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if n := schema(v); n != 1 {
		return nil, fmt.Errorf("%s has form %d; this report reads form 1", path, n)
	}
	return v, nil
}

// eachLine gives every line of the files that is JSON; a line that is not,
// such as one being written, is passed over.
func eachLine[T any](files []string, each func(T)) error {
	for _, name := range files {
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<16), 1<<22)
		for sc.Scan() {
			var v T
			if json.Unmarshal(sc.Bytes(), &v) == nil {
				each(v)
			}
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %v", name, err)
		}
	}
	return nil
}

// readHooks counts the hook runs since a time. The self-test, which checks
// each minute that the hooks work, and the hook that puts a change's text into the
// question of its confirmation carry no signal.
func readHooks(dir string, since time.Time) (*hookCounts, error) {
	// The tool process's traces lie in the same folder.
	files, _ := filepath.Glob(filepath.Join(dir, "hooks-*.jsonl"))
	if len(files) == 0 {
		return nil, fmt.Errorf("no records in %s", dir)
	}
	n := &hookCounts{}
	type line struct {
		T                    time.Time
		Event, Outcome, Code string
	}
	err := eachLine(files, func(l line) {
		if l.T.Before(since) || l.Event == "SelfTest" || l.Event == "ChangesConfirm" {
			return
		}
		switch {
		case l.Outcome == hookSent:
			n.Sent++
		case l.Outcome == hookKept:
			n.Kept++
			if l.Code == "no_answer" {
				n.NoAnswer++
			}
		case l.Outcome == hookRefused && l.Code == "not_allowed":
			n.Refused++
		case l.Outcome == hookRefused, l.Outcome == hookFailed:
			n.Lost++
		}
	})
	return n, err
}

// readOwn reads what nestbox recorded of itself, the oldest first.
func readOwn(dir string, since time.Time) ([]ownRecord, error) {
	files, _ := filepath.Glob(filepath.Join(dir, "warden*.jsonl"))
	var out []ownRecord
	err := eachLine(files, func(l struct {
		Op string
		ownRecord
	}) {
		if l.Op == "resources.sweep" && l.Warden > 0 && !l.T.Before(since) {
			out = append(out, l.ownRecord)
		}
	})
	if err == nil && len(out) == 0 {
		err = errors.New("the log holds none; versions from 0.3.0 record them each hour")
	}
	// A rotated log's name sorts after the current one's.
	sortByTime(out)
	return out, err
}

// readDisk adds up the data location by kind.
func readDisk(data string) ([]disk, error) {
	kinds := []struct {
		name  string
		under []string
	}{
		{"Claude Code versions", []string{"state/claude-links", "versions/claude"}},
		{"nestbox versions", []string{"versions/nestbox", "bin"}},
		{"Logs", []string{"logs"}},
		{"Database", []string{"state/nestbox.db"}}, // with its -wal and -shm
		{"Database copies", []string{"state/backups"}},
	}
	sum := make([]int64, len(kinds)+1)
	seen := map[fileID]bool{}
	err := filepath.WalkDir(data, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path != data && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission)) {
				return nil // gone meanwhile, or not to be read
			}
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if id, ok := idOf(fi); ok { // a file with two names takes its place once
			if seen[id] {
				return nil
			}
			seen[id] = true
		}
		rel, _ := filepath.Rel(data, path)
		rel = filepath.ToSlash(rel)
		at := len(kinds)
		for i, k := range kinds {
			for _, u := range k.under {
				if strings.HasPrefix(rel, u+"/") || u == "state/nestbox.db" && slices.Contains([]string{u, u + "-wal", u + "-shm"}, rel) {
					at = i
				}
			}
		}
		sum[at] += fi.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	var out []disk
	for i, n := range sum {
		name := "Everything else"
		if i < len(kinds) {
			name = kinds[i].name
		}
		out = append(out, disk{name, float64(n) / 1e6})
	}
	return out, nil
}
