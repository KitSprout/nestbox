// Package handtools takes nestbox's plugin out of the sessions that the user opens by
// hand, and puts it back as it was where that was done for a switch of versions which did
// not come about.
package handtools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// Hand is where the plugin is changed, and by what.
type Hand struct {
	Layout layout.Layout
	Clock  clock.Clock
	Log    *logx.Logger
	Warn   io.Writer
	// Claude is the Claude Code at exe, whose own commands change the settings.
	Claude func(exe string) (claudecli.Claude, error)
}

// taken is the note of what was taken out for a switch. It lies beside the journal until
// the switch has ended, for whichever install settles it.
type taken struct {
	Switch string                `json:"switch"`
	To     string                `json:"to"`
	Was    ccsettings.HandPlugin `json:"was"`
}

func (h Hand) note() string { return h.Layout.SwitchJournal() + ".hand" }

// Read is what the user settings say of the plugin now.
func (h Hand) Read() (ccsettings.HandPlugin, error) {
	return ccsettings.ReadHandPlugin(h.Layout.UserSettings(), h.Layout.PluginMarket())
}

// Change brings the plugin to the state want by the commands of the Claude Code at exe.
func (h Hand) Change(ctx context.Context, exe string, want ccsettings.HandPlugin) error {
	if exe == "" {
		return errors.New("no Claude Code of nestbox's own is there")
	}
	c, err := h.Claude(exe)
	if err != nil {
		return err
	}
	_, err = ccsettings.HandPluginChange{UserSettings: h.Layout.UserSettings(), Market: h.Layout.PluginMarket(), Run: c.Plugin}.Apply(ctx, want)
	return err
}

// Newest is the executable of the newest Claude Code that nestbox has placed; "" for none.
func (h Hand) Newest() string {
	entries, _ := os.ReadDir(h.Layout.ClaudeVersions())
	newest := ""
	for _, e := range entries {
		v := e.Name()
		if _, err := os.Stat(h.Layout.ClaudeExe(v)); err == nil && releases.ValidVersion(v) && (newest == "" || releases.Compare(v, newest) > 0) {
			newest = v
		}
	}
	if newest == "" {
		return ""
	}
	return h.Layout.ClaudeExe(newest)
}

// TakeOut takes this install's plugin out for the switch id to the version to, before
// anything drives that. What it was is noted first. A failure is told and holds up
// nothing.
func (h Hand) TakeOut(ctx context.Context, id, to string) {
	was, err := h.Read()
	if err == nil && !was.On() {
		return
	}
	if err == nil {
		var b []byte
		if b, err = json.Marshal(taken{Switch: id, To: to, Was: was}); err == nil {
			err = fsx.WriteFile(h.note(), b, layout.FileMode)
		}
	}
	if err == nil {
		// Ctrl+C does not come between the commands: half of it would stay.
		err = h.Change(context.WithoutCancel(ctx), h.Newest(), was.Turned(false))
	}
	if err != nil {
		fmt.Fprintf(h.Warn, "warning: nestbox's tools stay in sessions opened by hand: %v; run 'claude plugin marketplace remove %s' to remove them\n", err, ccsettings.HandMarket)
	}
}

// Settle ends what TakeOut did: the plugin stays out once the version that its switch goes
// to is inPlace, and is back as it was where the switch has ended without that. While it
// is under way, or the journal cannot be read, it is left for later. Where the journal
// tells of another switch, that one came about long ago for all that is known, unless this
// very process took the plugin out (mine) and got no further.
func (h Hand) Settle(ctx context.Context, inPlace string, mine bool) {
	b, ok, err := fsx.ReadIfExists(h.note())
	if err != nil || !ok {
		return
	}
	j, err := switchlog.Read(h.Layout.SwitchJournal())
	if err != nil {
		return
	}
	var t taken
	if json.Unmarshal(b, &t) == nil && inPlace != t.To {
		its := j != nil && j.ID == t.Switch
		if its && j.UnderWay() {
			return
		}
		if its || mine {
			ctx = context.WithoutCancel(ctx)
			err := h.Change(ctx, h.Newest(), t.Was)
			if err == nil {
				err = t.Was.Restore(ctx, h.Clock, h.Log, h.Layout.UserSettings())
			}
			if err != nil {
				fmt.Fprintf(h.Warn, "warning: nestbox's tools could not be put back into sessions opened by hand: %v; run 'nestbox settings set plugin.by_hand on' to turn them on\n", err)
			}
		}
	}
	h.Forget()
}

// Forget drops the note: what becomes of the plugin was decided anew.
func (h Hand) Forget() { _ = os.Remove(h.note()) }
