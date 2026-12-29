package setup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/layout"
	"nestbox/internal/setup/answers"
)

// globalDoc reads Claude Code's global file of the host as a document.
func (m *host) globalDoc() map[string]any {
	m.t.Helper()
	b, err := os.ReadFile(m.lay.GlobalConfig())
	if err != nil {
		m.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		m.t.Fatalf("the global file is not JSON: %v\n%s", err, b)
	}
	return doc
}

func (m *host) writeGlobal(text string) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.lay.GlobalConfig()), 0o755); err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.GlobalConfig(), []byte(text), 0o600); err != nil {
		m.t.Fatal(err)
	}
}

// entryKey is the trust key install writes for the entry's folder.
func (m *host) entryKey() string {
	m.t.Helper()
	d, err := filepath.EvalSymlinks(m.lay.Entry)
	if err != nil {
		m.t.Fatal(err)
	}
	return d
}

func (m *host) trusted(key string) bool {
	p, _ := m.globalDoc()["projects"].(map[string]any)
	e, _ := p[key].(map[string]any)
	return e["hasTrustDialogAccepted"] == true
}

func (m *host) written(row string) answers.Record {
	m.t.Helper()
	v, ok := m.rows(answers.RowWritten)[strings.TrimPrefix(row, answers.RowWritten)]
	if !ok {
		m.t.Fatalf("no row %s: %v", row, m.rows(""))
	}
	var w answers.Record
	if err := json.Unmarshal([]byte(v), &w); err != nil {
		m.t.Fatal(err)
	}
	return w
}

func TestInstallWritesTheConsentAndTheEntryTrustWhereAbsentAndRecordsThem(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	if m.globalDoc()["remoteDialogSeen"] != true || !m.trusted(m.entryKey()) {
		t.Fatalf("the global file lacks the consent or the entry's trust: %v", m.globalDoc())
	}
	for _, row := range []string{answers.WrittenConsent, answers.WrittenEntryTrust} {
		if w := m.written(row); !w.Wrote || !w.AbsentBefore || w.By != answers.ByInstall || !w.TakenBack() {
			t.Errorf("%s = %+v, want written by install, absent before", row, w)
		}
	}
}

// asking is a Claude Code that says where the trust of a folder goes.
type asking struct {
	claudecli.Claude
	root string
	err  error
}

func (a asking) WorkspaceTrust(context.Context, string) (claudetext.Trust, error) {
	return claudetext.Trust{Root: a.root}, a.err
}

// Nobody is told of the entry's trust, so Claude Code's answer is taken only
// where it takes in no more than the documented rule does.
func TestTheEntrysTrustGoesWhereClaudeCodeSaysButNeverWider(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		root func(m *host) string
		err  error
	}{
		"the entry's folder": {func(m *host) string { return m.lay.Entry }, nil},
		"a folder above it":  {func(m *host) string { return filepath.Dir(m.lay.Entry) }, nil},
		"no answer":          {func(*host) string { return "" }, errors.New("unknown option")},
	} {
		m := newHost(t, layout.Linux)
		was := m.cfg.Claude
		m.cfg.Claude = func(exe string, env []string) (claudecli.Claude, error) {
			real, err := was(exe, env)
			return asking{real, c.root(m), c.err}, err
		}
		m.mustRun()
		if !m.trusted(m.entryKey()) || m.trusted(filepath.Dir(m.entryKey())) {
			t.Errorf("%s: %v", name, m.globalDoc())
		}
	}
}

func TestWhatWasThereBeforeIsLeftAndRecordedAsNotWritten(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(m.lay.Entry, 0o755); err != nil {
		t.Fatal(err)
	}
	m.writeGlobal(`{"remoteDialogSeen": true, "numStartups": 7, "projects": {"` + m.entryKey() + `": {"hasTrustDialogAccepted": true, "allowedTools": []}}}` + "\n")
	m.mustRun()
	for _, row := range []string{answers.WrittenConsent, answers.WrittenEntryTrust} {
		if w := m.written(row); w.Wrote || w.TakenBack() {
			t.Errorf("%s = %+v, want a value that was there before, never taken back", row, w)
		}
	}
	b, _ := os.ReadFile(m.lay.GlobalConfig())
	contains(t, string(b), `"numStartups": 7`)
	contains(t, string(b), `"allowedTools": []`)
}

func TestTheOtherKeysOfTheGlobalFileSurviveTheWrite(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.writeGlobal(`{"numStartups": 7, "projects": {"/other": {"hasTrustDialogAccepted": true}}}` + "\n")
	m.mustRun()
	doc := m.globalDoc()
	if doc["numStartups"] != float64(7) || !m.trusted("/other") || !m.trusted(m.entryKey()) {
		t.Fatalf("the global file after install: %v", doc)
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunKeepsWhatTheFirstRunRecordedAboutAbsence(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.mustRun()
	if w := m.written(answers.WrittenConsent); !w.Wrote || !w.AbsentBefore {
		t.Fatalf("after a rerun the consent row says %+v, want it kept as written by install, absent before", w)
	}
	// a rerun skips the finished step: it neither reports it nor writes again
	m.out.Reset()
	m.writeGlobal("{}\n")
	m.mustRun()
	if m.globalDoc()["remoteDialogSeen"] != nil || strings.Contains(m.out.String(), "consent") {
		t.Fatalf("a rerun ran the finished consent step: %v\n%s", m.globalDoc(), m.out)
	}
}

func TestAValueOtherThanTrueIsOverwrittenAndNeverTakenBack(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.writeGlobal(`{"remoteDialogSeen": false}` + "\n")
	m.mustRun()
	if m.globalDoc()["remoteDialogSeen"] != true {
		t.Fatal("the consent is not in place")
	}
	if w := m.written(answers.WrittenConsent); !w.Wrote || w.AbsentBefore || w.TakenBack() {
		t.Fatalf("consent row %+v, want written but not absent before, so never taken back", w)
	}
}

func TestAnEntryFolderInsideARepositoryIsTrustedByTheRepositoryRoot(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	root, err := filepath.EvalSymlinks(m.home)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if !m.trusted(root) {
		t.Fatalf("the trust is not on the repository root %s: %v", root, m.globalDoc())
	}
}

// The system service's warden starts the entry's service as soon as a verified Claude
// Code is in place, and Claude Code reads the folder's trust once, at its
// start: so the consent and the entry's trust are in Claude Code's global
// file before the system service is started, on both platforms.
//
//gate:slow two installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestTheEntryTrustIsWrittenBeforeTheSystemServiceIsStarted(t *testing.T) {
	t.Parallel()
	for _, env := range []layout.Env{layout.Linux, layout.MacOS} {
		m := newHost(t, env)
		started, trusted := false, false
		m.sh.onLoad = func() {
			started = true
			b, err := os.ReadFile(m.lay.GlobalConfig())
			if err != nil {
				return
			}
			var doc map[string]any
			_ = json.Unmarshal(b, &doc)
			p, _ := doc["projects"].(map[string]any)
			e, _ := p[m.entryKey()].(map[string]any)
			trusted = e["hasTrustDialogAccepted"] == true && doc["remoteDialogSeen"] == true
		}
		m.mustRun()
		if !started || !trusted {
			t.Errorf("%v: the system service started %v, with the trust and consent written %v", env, started, trusted)
		}
	}
}
