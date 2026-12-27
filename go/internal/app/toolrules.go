package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/clock"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/folders"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/switchlog"
)

// toolRulesLimit bounds the writing of the permission rules, which stands before
// the warden's first answer.
const toolRulesLimit = 20 * time.Second

// toolRulesDone is what the conversion's record calls this step once it is
// through.
const toolRulesDone = "Claude Code permission rules"

// toolPrefix begins the full name of each of nestbox's tools.
const toolPrefix = "mcp__plugin_nestbox_nestbox__"

// toolRules keeps the user's permission rules on nestbox's tools in force after
// a conversion from a version that knew some tools by other names: beside each
// rule that names such a tool it adds the one with the tool's present name, in
// the same list of the same file. The former rule stays, so that a way back
// finds it. It runs once for a conversion, whose record then says so, and asks
// nothing, since the rule means what it meant. A file that cannot be read or
// written is named in the record and stops nothing.
func toolRules(ctx context.Context, lay layout.Layout, set *settings.Set, clk clock.Clock, log *logx.Logger, version string) {
	id, lines, err := switchlog.LastConversion(lay)
	if err != nil {
		log.WarnErr("app.toolrules", err, "the record of the last conversion could not be read; the permission rules stay as they are")
		return
	}
	for _, l := range lines {
		if l.What == toolRulesDone {
			return
		}
	}
	if id == "" {
		return // nothing was converted here
	}
	ctx, cancel := clock.WithTimeout(ctx, clk, toolRulesLimit)
	defer cancel()
	var out []switchlog.Line
	files := 0
	for _, f := range ruleFiles(lay, set) {
		added, err := addToolRules(ctx, clk, log, f)
		for _, r := range added {
			out = append(out, switchlog.Line{What: f.Path, Entry: r.list + ": " + r.former, Text: r.told(f), Tell: true})
		}
		if err != nil {
			log.WarnErr("app.toolrules", err, "permission rules on tools that have another name now could not be written", "file", f.Path)
			out = append(out, switchlog.Line{What: f.Path, Tell: true, Text: fmt.Sprintf("%s could not be changed (%v). "+
				"A permission rule in it that names a nestbox tool by its former name has no effect until you correct it.", f.Path, err)})
		}
		if len(added) > 0 {
			files++
		}
	}
	out = append(out, switchlog.Line{What: toolRulesDone, Entries: files})
	if err := switchlog.WriteRecord(lay, clk, id, version, out); err != nil {
		// The next start goes through the files again and finds the names there.
		log.WarnErr("app.toolrules", err, "what was done with the permission rules could not be recorded")
	}
}

// ruleFiles are the settings files of Claude Code that the user writes and that
// count for the entry or a listed folder, each once.
func ruleFiles(lay layout.Layout, set *settings.Set) []ccsettings.File {
	locator := ccsettings.NewLocator(lay, runtime.GOOS)
	places := append([]string{lay.Entry}, folders.Paths(set)...)
	out := []ccsettings.File{{Scope: ccsettings.User, Path: lay.UserSettings()}}
	seen := map[string]bool{lay.UserSettings(): true}
	for _, p := range places {
		s, err := locator.Files(p)
		if err != nil {
			continue // no absolute path: no folder of Claude Code's
		}
		for _, f := range []ccsettings.File{s.Shared, s.Local, s.OwnLocal} {
			if f.Path != "" && !seen[f.Path] {
				seen[f.Path] = true
				out = append(out, f)
			}
		}
	}
	return out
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
			w, err := ccsettings.Plan(c, ccsettings.Change{Path: path, Op: ccsettings.OpAddItem, Value: item})
			if errors.Is(err, ccsettings.ErrNoChange) {
				continue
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
