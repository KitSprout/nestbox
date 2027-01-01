package changes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/records"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// The setting whose value is Claude Code's: whether the sessions that a person opens by
// hand have nestbox's tools. The user settings hold it, as the marketplace and the
// plugin that Claude Code's own commands add and take out; nestbox keeps no value beside
// that. A change of it is one like any other, but that it runs those commands, and its
// record holds what the settings said before.

// capByHand is what it needs of Claude Code to be turned on.
const capByHand = "plugin_by_hand"

// byHandTimeout bounds the commands of one change, three at most, and the write after
// them.
const byHandTimeout = 4 * time.Minute

// byHandWhen is when it takes effect, in a change of several settings; byHandApplies
// says it of one alone.
const (
	byHandWhen    = "in sessions opened from then on"
	byHandApplies = "Applies to sessions opened from then on."
)

// keyByHand is the setting. What reads its value asks values.ByHand and not the key.
var keyByHand = settings.String(values.KeyByHand, values.ByHandOff, decl.Host, settings.OneOf(values.ByHandOn, values.ByHandOff),
	settings.KeptElsewhere(),
	settings.Doc("Whether Claude Code sessions you open yourself have nestbox's tools."),
	settings.Details("Such a session has nestbox's tools and nothing else of it: no message comes in by itself, and `nestbox sessions` lists it "+
		"only when `nestbox claude` opened it. In a listed folder, or below one, it acts as that folder, by the folder it is in at the time, but it changes no "+
		"settings, the entry's folder included; what it sends comes from the folder, and an answer goes there. Outside the folders "+
		"nestbox lists it can query only: anything else, sending a message among it, is refused, saying to open it in a listed "+
		"folder or to list the folder.\n\n"+
		"The value is kept in your Claude Code user settings, not in nestbox's files, and read from there: turned off in Claude Code's `/plugin`, it is off. "+
		"nestbox changes it by Claude Code's own `claude plugin` commands, which the confirmation lists. "+
		"Two installs of nestbox under one Claude Code configuration share these settings: while they lead to the other one, the value is off here, "+
		"and turning it on replaces the other's. "+
		"Claude Code loads the files of the nestbox version in use, also after an update. The sessions of nestbox's services always have a plugin of their own."),
	settings.Example(values.ByHandOn, "Give the sessions you open with claude nestbox's tools."),
	settings.Example(values.ByHandOff, "Leave nestbox out of the sessions you open yourself."))

// WithClaude sets how a claude plugin command of an executable is run; the default runs
// it with the warden's environment.
func WithClaude(run func(c core.Core, exe string) (func(context.Context, ...string) error, error)) Option {
	return func(m *Module) { m.claude = run }
}

func claudePlugin(c core.Core, exe string) (func(context.Context, ...string) error, error) {
	cli, err := claudecli.OfHost(c.Layout(), exe, c.Clock(), c.Log())
	if err != nil {
		return nil, err
	}
	return cli.Plugin, nil
}

// handWork is a change of plugin.by_hand: from now to want. back says that want is what
// the settings held before, to be put back as it was.
type handWork struct {
	now, want ccsettings.HandPlugin
	back      bool
}

func byHandText(s ccsettings.HandPlugin) string { return keyByHand.Text(values.ByHand(s)) }

// byHandNow reads what the user settings say.
func (m *Module) byHandNow() (ccsettings.HandPlugin, error) {
	return ccsettings.ReadHandPlugin(m.c.Layout().UserSettings(), m.c.Layout().PluginMarket())
}

// byHand works out a change of the setting from what the user settings hold now. does is
// false where they hold it already.
func (m *Module) byHand(sc stored.Setting, terminal bool) (w handWork, does bool, err error) {
	if w.now, err = m.byHandNow(); err != nil {
		return w, false, change.Refuse("settings_file_unwritable", sentenceOf(err)+" Nothing was changed.")
	}
	if sc.Back != nil {
		w.want, w.back = *sc.Back, true
		return w, !w.now.Same(w.want), nil
	}
	text, _, err := sc.TextOf(keyByHand, byHandText(w.now))
	if err != nil {
		return w, false, sc.Refused(err, terminal)
	}
	on := text == keyByHand.Text(values.ByHandOn)
	w.want = w.now.Turned(on)
	// Off takes out what is left of the plugin too, such as a marketplace without it.
	return w, w.now.On() != on || !on && w.now.Any(), nil
}

// possible refuses what the user keeps nestbox from writing, and what the Claude Code in
// use cannot do.
func (m *Module) possible(w handWork) error {
	for _, p := range ccsettings.HandPluginPaths() {
		if e, blocked := ccsettings.Blocked(p, keyBlacklistSettings.Get(m.c.Settings())); blocked {
			return change.Refuse("blacklisted", fmt.Sprintf("%s is written as %s, which is covered by %s in blacklist.settings; nestbox never writes it.", values.KeyByHand, p, e))
		}
	}
	version := m.c.Facts().ClaudeInUse()
	if version == "" {
		return change.Refuse("no_claude", "nestbox has no Claude Code of its own in use, whose commands write "+values.KeyByHand+"; nothing was changed. "+
			"Run 'nestbox status' to see why.")
	}
	if f, _ := records.Capability(m.c, version, capByHand); f.Result == claudecheck.No && (w.want.Market.Present || w.want.Plugin.Present) {
		return change.Refuse("claude_lacks", fmt.Sprintf("Claude Code %s lacks the commands that add a plugin, so %s cannot be turned on; nothing was changed.",
			version, values.KeyByHand))
	}
	return nil
}

// commands are the commands of the work as a person types them.
func (m *Module) commands(w handWork) []string {
	var out []string
	for _, args := range w.now.Commands(w.want, m.c.Layout().PluginMarket()) {
		words := []string{"claude plugin"}
		for _, a := range args {
			words = append(words, textfmt.ShellPath(values.Home(a)))
		}
		out = append(out, strings.Join(words, " "))
	}
	return out
}

// byHandTargets are the two places in the user settings that a change of it writes.
func (m *Module) byHandTargets() []confirm.Target {
	var out []confirm.Target
	for _, p := range ccsettings.HandPluginPaths() {
		out = append(out, confirm.Target{File: m.c.Layout().UserSettings(), Key: p.String()})
	}
	return out
}

// planByHand plans a change of the setting alone.
func (m *Module) planByHand(r change.PlanRequest, sc stored.Setting) (change.Plan, error) {
	w, does, err := m.byHand(sc, r.Caller.Class == decl.Terminal)
	if err != nil {
		return change.Plan{}, err
	}
	key, old, now := values.KeyByHand, byHandText(w.now), byHandText(w.want)
	is := values.Person(old)
	switch {
	case does:
	case r.RevertOf != "":
		return change.Plan{}, stored.Usage(fmt.Sprintf("%s is %s already, as before %s; there is nothing to undo.", key, is, r.RevertOf))
	case sc.Remove:
		return change.Plan{}, stored.Usage(fmt.Sprintf("%s has no value of its own to take out; it is %s.", key, is))
	default:
		return change.Plan{}, stored.Usage(fmt.Sprintf("%s is %s already.", key, is) + othersStays(w.now))
	}
	if err := m.possible(w); err != nil {
		return change.Plan{}, err
	}
	since := ""
	if t, err := m.resolve(sc); err == nil {
		since = m.setSince(r.RevertOf, t, old)
	}
	sentence := byHandSentence(old, now, r.RevertOf)
	if w.want.Other != "" {
		sentence = fmt.Sprintf("Set %s to %s: nestbox's plugin in your Claude Code user settings is the other nestbox's again.", key, values.Person(now))
	}
	lines := []string{"Value now: " + is}
	if since != "" {
		lines = append(lines, "Changed since: "+since)
	}
	lines = append(lines, m.byHandRows(w)...)
	what := key + ": " + values.Change(old, now)
	if old == now && r.RevertOf == "" {
		what = key + ": take out what is left of the plugin"
	}
	return change.Plan{Target: "the host", What: what, Sentence: sentence, Lines: append(lines, byHandApplies),
		NeedsConfirm: true, Targets: m.byHandTargets(), Content: sc, Old: old, New: now,
		Details: stored.SettingDetails{Own: old, Hand: &stored.HandDetails{Before: w.now}}}, nil
}

// othersStays says that the plugin of another install is not touched.
func othersStays(now ccsettings.HandPlugin) string {
	if now.Other == "" {
		return ""
	}
	return fmt.Sprintf(" The marketplace %s in your Claude Code user settings leads to another nestbox (%s) and stays.",
		ccsettings.HandMarket, values.Home(now.Other))
}

// byHandSentence is the summary of a change of it; undoes is the change that it undoes.
func byHandSentence(old, now, undoes string) string {
	what := "sessions you open yourself "
	switch {
	case old == now && undoes == "":
		return fmt.Sprintf("Take what is left of nestbox's plugin out of your Claude Code user settings; %s stays %s.", values.KeyByHand, values.Person(now))
	case old == now:
		return fmt.Sprintf("Put nestbox's plugin back into your Claude Code user settings as it was before %s; %s stays %s.", undoes, values.KeyByHand, values.Person(now))
	case now == keyByHand.Text(values.ByHandOn):
		what += "have nestbox's tools"
	default:
		what += "no longer have nestbox's tools"
	}
	return fmt.Sprintf("Set %s to %s: %s.", values.KeyByHand, values.Person(now), what)
}

// byHandRows are the file that a change of it writes, and by which commands.
func (m *Module) byHandRows(w handWork) []string {
	rows := []string{"File: " + values.Home(m.c.Layout().UserSettings()) + " (your Claude Code user settings)"}
	switch {
	case w.now.Other != "" && w.want.Other == "":
		row := fmt.Sprintf("Replaces: the marketplace %s, which leads to another nestbox now (%s)", ccsettings.HandMarket, values.Home(w.now.Other))
		if w.now.Enabled() {
			row += "; sessions you open yourself lose that one's tools"
		}
		rows = append(rows, row)
	case w.want.Other != "":
		rows = append(rows, fmt.Sprintf("Leads back: the marketplace %s to the other nestbox (%s)", ccsettings.HandMarket, values.Home(w.want.Other)))
	}
	return append(rows, "Runs: "+strings.Join(m.commands(w), "; "))
}

// applyByHand carries out a change of the setting alone.
func (m *Module) applyByHand(a *change.Applying, sc stored.Setting) {
	var d stored.SettingDetails
	_ = json.Unmarshal([]byte(a.Change.Details), &d)
	w, _, err := m.byHand(sc, false)
	if d.Hand == nil || !d.Hand.Begun {
		if err == nil {
			err = m.possible(w) // the blacklist and the version can be others since
		}
		if err != nil {
			a.Refuse(err)
			return
		}
		// What the settings hold is recorded before the first command: a later try, by
		// another warden too, finds them changed in part.
		d.Hand, d.Own = &stored.HandDetails{Before: w.now, Begun: true}, byHandText(w.now)
		a.Wrote(d.Own, byHandText(w.want), d)
	} else if err != nil {
		a.Fail(err)
		return
	}
	m.runByHand(a, w, a.Done)
}

// runByHand runs the commands of w in a worker, then done; what ran and an error are
// recorded with the change, which is tried again.
func (m *Module) runByHand(a *change.Applying, w handWork, done func()) {
	version := m.c.Facts().ClaudeInUse()
	if version == "" {
		a.Fail(errors.New("nestbox has no Claude Code of its own in use, whose commands write " + values.KeyByHand))
		return
	}
	run, err := m.claude(m.c, m.c.Layout().ClaudeExe(version))
	if err != nil {
		a.Fail(err)
		return
	}
	clk, log, lay := m.c.Clock(), m.c.Log(), m.c.Layout()
	core.Go(m.c, "plugin_by_hand", byHandTimeout, w, func(ctx context.Context, w handWork) ([]string, error) {
		ran, err := ccsettings.HandPluginChange{UserSettings: lay.UserSettings(), Market: lay.PluginMarket(), Run: run}.Apply(ctx, w.want)
		if err == nil && w.back {
			err = w.want.Restore(ctx, clk, log, lay.UserSettings())
		}
		return ran, err
	}, func(ran []string, err error) {
		did(a, "ran", ran)
		if err != nil {
			a.Fail(err)
			return
		}
		done()
	})
}

// byHandPart adds a change of the setting to one of several.
func (m *Module) byHandPart(p *many, e *stored.Part, sc stored.Setting) (does bool, err error) {
	w, does, err := m.byHand(sc, false)
	if err != nil {
		return false, err
	}
	old, now := byHandText(w.now), byHandText(w.want)
	if e.Any { // its commands have begun: what is left of them is done, whatever the value says already
		does = true
	}
	if !does {
		p.note("Left out, as nothing changes: " + values.KeyByHand)
		return false, nil
	}
	unset := keyByHand.Text(keyByHand.Get(m.c.Settings())) // the default: no file of nestbox's holds it
	own := func(text string) string {                      // as the menu gives it
		if text == unset {
			return ""
		}
		return text
	}
	if was := stored.TextIn(e.Old); was != nil && own(*was) != own(old) {
		return false, meanwhile(values.KeyByHand, "", values.Listed(old))
	}
	if err := m.possible(w); err != nil {
		return false, err
	}
	e.Old = stored.InJSON(own(old))
	row := stored.Row{Key: values.KeyByHand, Old: values.Listed(old), New: values.Listed(now), When: byHandWhen}
	switch {
	case old != now:
	case w.back:
		row.New += " (as it was before)"
	default:
		row.Old += " (some of the plugin is left)"
	}
	if set := stored.TextIn(e.Set); set != nil && *set != old {
		row.Old, row.Since = row.Old+changedSince(values.Listed(*set)), true
	}
	p.Rows, p.asks, p.targets = append(p.Rows, row), true, append(p.targets, m.byHandTargets()...)
	p.hand, p.Hand = &w, &stored.HandDetails{Before: w.now, Old: old, New: now}
	for _, r := range m.byHandRows(w) {
		p.note(r)
	}
	return true, nil
}

// revertByHand is the change that puts the settings back as d says they were.
func revertByHand(d stored.HandDetails) stored.Setting {
	old := byHandText(d.Before)
	return stored.Setting{Key: values.KeyByHand, Value: &old, Back: &d.Before}
}

// sentenceOf is an error as a sentence.
func sentenceOf(err error) string {
	t := err.Error()
	return strings.ToUpper(t[:1]) + t[1:] + "."
}
