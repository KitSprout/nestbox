package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/folders"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/switchlog"
)

// toolRulesLimit bounds the writing of the permission rules, which stands before
// the warden's first answer.
var toolRulesLimit = 20 * time.Second

// toolRulesDone is what the conversion's record calls this step once it is
// through.
const toolRulesDone = "Claude Code permission rules"

// toolPrefix begins the full name of each of nestbox's tools.
const toolPrefix = "mcp__plugin_nestbox_nestbox__"

// toolRules keeps the user's permission rules on nestbox's tools in force after
// a conversion from a version that knew some tools by other names: beside each
// rule that names such a tool it adds the one with the tool's present name, in
// the same list of the same file. The former rule stays, so that a way back
// finds it. It runs once for such a conversion, whose record then says so, and
// asks nothing, since the rule means what it meant. A file that cannot be read
// or written, a folder that is not there and one that does not answer in time are
// named in the record and stop nothing.
func toolRules(ctx context.Context, lay layout.Layout, set *settings.Set, clk clock.Clock, log *logx.Logger, version string) {
	id, ok := rulesAreDue(lay, log)
	if !ok {
		return
	}
	places := append([]string{filepath.Dir(lay.UserSettings()), lay.Entry}, folders.Paths(set)...)
	ctx, cancel := clock.WithTimeout(ctx, clk, toolRulesLimit)
	defer cancel()
	// Whatever touches a folder can hang with the disk it lies on, so it is done
	// beside the caller, who waits no longer than the limit.
	work := &ruleWork{lay: lay, clk: clk, log: log, seen: map[string]bool{}}
	gone := make(chan []switchlog.Line, len(places))
	go func() {
		for i, p := range places {
			if ctx.Err() != nil {
				return
			}
			gone <- work.place(ctx, p, i == 0)
		}
	}()
	var out []switchlog.Line
	for _, p := range places {
		select {
		case lines := <-gone:
			out = append(out, lines...)
			continue
		case <-ctx.Done():
		}
		log.Warn("app.toolrules", "place_silent", "the permission rules of a folder could not be looked at in time", "path", p)
		out = append(out, switchlog.Line{What: p, Tell: true, Text: p + " could not be looked at in time. " + ruleNote})
	}
	added := 0
	for _, l := range out {
		if l.Entry != "" {
			added++
		}
	}
	out = append(out, switchlog.Line{What: toolRulesDone, Entries: added})
	if err := switchlog.WriteRecord(lay, clk, id, version, out); err != nil {
		// The next start goes through the files again and finds the names there.
		log.WarnErr("app.toolrules", err, "what was done with the permission rules could not be recorded")
	}
}

// ruleNote says what to look at where the rules could not be.
const ruleNote = "If a Claude Code permission rule there names a nestbox tool by its former name, it has no effect until you correct it."

// rulesAreDue gives the switch whose conversion the rules are still to follow:
// the last one, from a version that had the former names, whose data stayed, and
// whose record does not say that it was done.
func rulesAreDue(lay layout.Layout, log *logx.Logger) (id string, due bool) {
	id, lines, err := switchlog.LastConversion(lay)
	if err != nil {
		log.WarnErr("app.toolrules", err, "the record of the last conversion could not be read; the permission rules stay as they are")
		return "", false
	}
	if id == "" || slices.ContainsFunc(lines, func(l switchlog.Line) bool { return l.What == toolRulesDone }) {
		return "", false
	}
	j, err := switchlog.Read(lay.SwitchJournal())
	if err != nil || j == nil || j.ID != id {
		return "", false
	}
	if j.Result != nil && j.Result.Outcome == switchlog.OutcomeReturned {
		return "", false
	}
	return id, !releases.ValidVersion(j.From) || releases.Compare(j.From, coredecl.ToolsNamedSince) < 0
}

// ruleWork goes through the settings files of Claude Code that the user writes,
// each once.
type ruleWork struct {
	lay  layout.Layout
	clk  clock.Clock
	log  *logx.Logger
	seen map[string]bool
}

// place does the files that count for a folder, or the user settings, and gives
// the lines of the record.
func (w *ruleWork) place(ctx context.Context, dir string, user bool) (out []switchlog.Line) {
	files := []ccsettings.File{{Scope: ccsettings.User, Path: w.lay.UserSettings()}}
	if !user {
		if _, err := os.Stat(dir); err != nil {
			return []switchlog.Line{{What: dir, Tell: true, Text: fmt.Sprintf("%s could not be looked at (%v). %s", dir, reason(err), ruleNote)}}
		}
		s, err := ccsettings.NewLocator(w.lay, runtime.GOOS).Files(dir)
		if err != nil {
			return nil // no absolute path: no folder of Claude Code's
		}
		files = []ccsettings.File{s.Shared, s.Local, s.OwnLocal}
	}
	for _, f := range files {
		if f.Path == "" || w.seen[f.Path] {
			continue
		}
		w.seen[f.Path] = true
		added, err := addToolRules(ctx, w.clk, w.log, f)
		for _, r := range added {
			out = append(out, switchlog.Line{What: f.Path, Entry: r.list + ": " + r.former, Text: r.told(f), Tell: true})
		}
		if err != nil {
			w.log.WarnErr("app.toolrules", err, "permission rules on tools that have another name now could not be written", "file", f.Path)
			out = append(out, switchlog.Line{What: f.Path, Tell: true, Text: fmt.Sprintf("%s could not be changed (%v). %s", f.Path, reason(err), ruleNote)})
		}
	}
	return out
}

// reason is an error in one line, without the path that the text names already.
func reason(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) {
		err = p.Err
	}
	return strings.ReplaceAll(err.Error(), "\n", "; ")
}

// addedRule is a rule that was written beside its former one.
type addedRule struct{ list, former, now string }

// told says what was added to f, as a sentence.
func (r addedRule) told(f ccsettings.File) string {
	text := fmt.Sprintf("%s: the %s rule %s was added beside %s, which names the tool as it was called before.", f.Path, r.list, r.now, r.former)
	if strings.HasSuffix(r.former, "__search_sessions") {
		text += " It holds for the list of sessions too now, since both are one tool."
	}
	if f.Scope == ccsettings.Shared {
		text += " A repository that holds the file shows it as changed."
	}
	return text
}

// addToolRules writes the rules that f lacks, one after the other, and gives
// those it wrote, also when one fails.
func addToolRules(ctx context.Context, clk clock.Clock, log *logx.Logger, f ccsettings.File) ([]addedRule, error) {
	c, err := ccsettings.Read(f)
	if err != nil || !c.Exists {
		return nil, err
	}
	var out []addedRule
	var failed []error
	for _, list := range []string{"deny", "ask", "allow"} {
		path := ccsettings.Path{"permissions", list}
		v, err := c.Get(path)
		if err != nil {
			return out, err
		}
		var rules []json.RawMessage
		if !v.Present || json.Unmarshal(v.Raw, &rules) != nil {
			continue
		}
		for _, raw := range rules {
			var former string
			if json.Unmarshal(raw, &former) != nil {
				continue
			}
			tool, ours := strings.CutPrefix(former, toolPrefix)
			now := coredecl.FormerTools[tool]
			if !ours || now == "" {
				continue
			}
			item, _ := json.Marshal(toolPrefix + now)
			w, err := ccsettings.Plan(c, ccsettings.Change{Path: path, Op: ccsettings.OpAddItem, Items: []json.RawMessage{item}})
			if errors.Is(err, ccsettings.ErrNoChange) {
				continue
			}
			if err == nil {
				err = ctx.Err()
			}
			if err == nil {
				err = ccsettings.Apply(ctx, clk, log, w)
			}
			if err != nil {
				failed = append(failed, err)
				break
			}
			out = append(out, addedRule{list, former, toolPrefix + now})
			if c, err = ccsettings.Read(f); err != nil {
				return out, err
			}
		}
	}
	return out, errors.Join(failed...)
}
