package setup

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
)

// everydayDir holds the expected output of the everyday commands, one
// command line and its output per file, as a person sees them at a terminal.
const everydayDir = "../app/testdata/everyday"

// everydayVersion is the Claude Code version the expected files name.
const everydayVersion = "2.1.345"

// everydayHost is a macOS host named studio whose release site offers
// the expected files' Claude Code, with the Remote Control consent and the
// entry's trust given before install, so uninstall has nothing of its own
// to take back; onPath says the link's folder is on the PATH.
func everydayHost(t *testing.T, onPath bool) *host {
	t.Helper()
	m := newHost(t, layout.MacOS)
	m.site.AddVersion(t, everydayVersion, "linux-x64", []byte("#!/bin/sh\necho stand-in\n"))
	m.site.SetChannel("latest", everydayVersion)
	m.cfg.HostName = "studio"
	if onPath {
		m.cfg.Environ = []string{"PATH=/usr/bin:/bin:" + filepath.Dir(m.lay.Shortcut()), "HOME=" + m.home}
	} else {
		m.cfg.Environ = []string{"PATH=/usr/bin:/bin", "HOME=" + m.home, "SHELL=/bin/zsh"}
	}
	real, err := filepath.EvalSymlinks(m.home)
	if err != nil {
		t.Fatal(err)
	}
	rel, _ := filepath.Rel(m.home, m.lay.Entry)
	m.writeGlobal(`{"remoteDialogSeen": true, "projects": {"` + filepath.Join(real, rel) + `": {"hasTrustDialogAccepted": true}}}` + "\n")
	return m
}

// installShown runs install as a terminal shows it: both streams in the
// order they were written. Standard error holds only progress and hint
// lines.
func installShown(t *testing.T, m *host) string {
	t.Helper()
	var shown bytes.Buffer
	cfg := m.cfg
	m.cfg.Out, m.cfg.Err = io.MultiWriter(m.out, &shown), io.MultiWriter(m.warn, &shown)
	defer func() { m.cfg = cfg }()
	m.mustRun()
	for _, l := range strings.Split(strings.TrimSpace(m.warn.String()), "\n") {
		if l != "" && !strings.HasPrefix(l, "Downloading Claude Code ") && !strings.HasPrefix(l, "Next: ") &&
			!strings.Contains(l, "nestbox by name") && !strings.HasPrefix(l, "  export PATH=") &&
			!strings.HasPrefix(l, "Or run it as ") && !strings.HasSuffix(l, " is not empty.") {
			t.Errorf("standard error has a line that is not progress or a hint: %q", l)
		}
	}
	for _, l := range []string{"Downloading", "Next:", "by name", "PATH"} {
		if strings.Contains(m.out.String(), l) {
			t.Errorf("standard output has a progress or hint line %q:\n%s", l, m.out)
		}
	}
	return shown.String()
}

// everyday compares what a command printed with its expected file, after
// putting back the values the test cannot fix: the temporary home is written
// ~, and given places are written as the file names them.
func everyday(t *testing.T, file, line, out string, places map[string]string) {
	t.Helper()
	want, err := os.ReadFile(filepath.Join(everydayDir, file))
	if err != nil {
		t.Fatal(err)
	}
	got := "$ nestbox " + line + "\n" + out
	for p, as := range places {
		got = strings.ReplaceAll(got, p, as)
	}
	if got != string(want) {
		t.Errorf("%s: the program prints\n%s\nthe expected file is\n%s", file, got, want)
	}
}

// Install, its rerun, install with the link's folder off the PATH (found in a
// new terminal or not), install with a place for the entry that holds files
// and a CLAUDE.md of its own, and uninstall print what their expected files
// hold word for word.
//
//gate:slow five installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestEveryInstallEverydayFormPrintsItsExpectedText(t *testing.T) {
	t.Parallel()
	m := everydayHost(t, true)
	home := map[string]string{m.home: "~"}
	everyday(t, "install.txt", "install", installShown(t, m), home)
	everyday(t, "install-again.txt", "install", installShown(t, m), home)
	m.cfg.Listed = []string{filepath.Join(m.home, "git", "journal")}
	out, err := m.uninstall(config.UninstallOptions{}, "y")
	if err != nil {
		t.Fatal(err)
	}
	// The terminal shows the typed answer after the question.
	everyday(t, "uninstall.txt", "uninstall", strings.Replace(out, "[y/N] ", "[y/N] y\n", 1), home)

	// The same on a host where install wrote the Remote Control consent
	// and the entry's trust itself, as on a first install: uninstall takes
	// them back without saying more than the expected file.
	w := everydayHost(t, true)
	w.writeGlobal("{}\n")
	installShown(t, w)
	w.cfg.Listed = []string{filepath.Join(w.home, "git", "journal")}
	out, err = w.uninstall(config.UninstallOptions{}, "y")
	if err != nil {
		t.Fatal(err)
	}
	everyday(t, "uninstall.txt", "uninstall", strings.Replace(out, "[y/N] ", "[y/N] y\n", 1), map[string]string{w.home: "~"})
	if w.globalDoc()["remoteDialogSeen"] == true {
		t.Error("uninstall did not take back the Remote Control consent install wrote")
	}

	// The link's folder off PATH: a new terminal of the user's shell finds
	// the link, or does not.
	p := everydayHost(t, false)
	everyday(t, "install-path.txt", "install", installShown(t, p), map[string]string{p.home: "~"})
	n := everydayHost(t, false)
	n.cfg.TerminalLookPath = func(context.Context, string, []string, string) (string, error) {
		return n.lay.Shortcut(), nil
	}
	everyday(t, "install-path-new-terminal.txt", "install", installShown(t, n), map[string]string{n.home: "~"})

	e := everydayHost(t, true)
	dir := place(t, map[string]string{"notes.txt": "mine\n", "CLAUDE.md": "mine\n"})
	e.withEntry(dir)
	e.answering("n")
	shown := strings.Replace(installShown(t, e), "[y/N] ", "[y/N] n\n", 1)
	shown = strings.Replace(shown, "this computer, "+filepath.Base(dir)+".", "this computer, nestbox-entry.", 1)
	everyday(t, "install-entry.txt", "install --entry /work/nestbox-entry", shown,
		map[string]string{dir: "/work/nestbox-entry", e.home: "~"})
}
