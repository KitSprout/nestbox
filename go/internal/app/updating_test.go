package app

import (
	"bytes"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// From the copy of the stored data to the end of a switch no command writes
// into the data without the warden, a command added later included: every one
// that does something without an operation of the warden is refused.
func TestNoCommandWritesStoredDataDuringASwitch(t *testing.T) {
	t.Parallel()
	own := []string{"install", "uninstall", "claude"} // these take care of it, or write nothing
	var refused []string
	for _, kind := range []string{switchlog.KindConversion, switchlog.KindRestore} {
		lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
		j := &switchlog.Journal{ID: "sw-1", Kind: kind, From: "0.4.1", To: "0.5.0"}
		j.Begin(switchlog.StageConvert, switchTime)
		putFile(t, lay.SwitchJournal(), "{}")
		if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
			t.Fatal(err)
		}
		refused = nil
		for _, d := range programDecls() {
			for _, c := range d.Commands() {
				if c.Op != "" || c.Kind == decl.CommandQuery || c.Kind == decl.CommandInternal || slices.Contains(own, c.Name) {
					continue
				}
				args := strings.Fields(c.Name)
				if strings.Contains(c.Synopsis, "<") {
					args = append(args, "notes")
				}
				var out, errb bytes.Buffer
				code := cli.Run(console.Env{Decls: programDecls(), Stdout: &out, Stderr: &errb, Layout: lay, Terminal: true}, args)
				if code != api.ExitWardenDown || errb.String() != "error: nestbox is updating to 0.5.0 (convert), and nothing drives it: run 'nestbox install' to settle it\n" {
					t.Errorf("%s: exit %d, %s%s", c.Name, code, out.String(), errb.String())
				}
				refused = append(refused, c.Name)
			}
		}
	}
	for _, want := range []string{"extensions add", "extensions remove", "plugin full", "plugin off", "autostart on", "autostart off"} {
		if !slices.Contains(refused, want) {
			t.Errorf("%s was not tried; tried were %v", want, refused)
		}
	}
}
