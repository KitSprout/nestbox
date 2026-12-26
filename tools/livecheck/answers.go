package main

// Two answers that other programs read: the settings of the work folder, with
// what the run itself wrote into its Claude Code settings, and the report's
// estimate of the cost. Both hold things of the account's (its own Claude
// Code settings, whose it is, what it used), which stay out of the capture.

import (
	"encoding/json"
	"fmt"
	"slices"
)

// answerSchema is the form of the queries' JSON the run reads.
const answerSchema = 2

// leftOut runs a query and records it with what is said of its answer instead
// of the answer; a refusal is recorded as it is.
func (l *live) leftOut(why string, args ...string) (Result, []string) {
	r := l.nestbox(l.context(), false, false, true, args...)
	shown := r
	if ended(r) {
		shown.Stdout = "<left out: " + why + ">\n"
	}
	l.record(l.commandLine(step{args: args}), shown)
	return r, l.outputProblems(shown, false, 0)
}

// settingsStep reads the settings of the work folder.
func (l *live) settingsStep() step {
	return step{name: "the settings of " + workName, args: []string{"settings", "--folder", workName, "--json"},
		check: (*live).afterWorkSettings}
}

// workDoc is the part of settings --folder <name> --json the run reads.
type workDoc struct {
	Schema     int    `json:"schema"`
	Folder     string `json:"folder"`
	ClaudeCode *struct {
		Rows  []mainKey `json:"rows"`
		Files []struct {
			Path     string `json:"path"`
			Level    string `json:"level"`
			Settings []struct {
				Key   string          `json:"key"`
				Value json.RawMessage `json:"value"`
			} `json:"settings"`
		} `json:"files"`
	} `json:"claude_code"`
}

// mainKey is one of a folder's main keys.
type mainKey struct {
	Key     string          `json:"key"`
	Value   json.RawMessage `json:"value"`
	Count   *int            `json:"count"`
	Levels  []string        `json:"levels"`
	NotRead []string        `json:"not_read"`
}

// none says whether a member of JSON is absent or null.
func none(v json.RawMessage) bool { return len(v) == 0 || string(v) == "null" }

// afterWorkSettings: the rows hold their values; the model the run wrote, if
// one was given, is among them, from the folder's shared file. The memory
// folder is no main key: --verbose gives it, with that file.
func (l *live) afterWorkSettings(r Result) []string {
	out := l.rowProblems(r.Stdout)
	r, p := l.leftOut("it holds the account's own Claude Code settings", "settings", "--folder", workName, "--verbose", "--json")
	if out = append(out, p...); ended(r) {
		out = append(out, l.fileProblems(r.Stdout)...)
	}
	return out
}

// rowProblems checks the folder's main keys. A key that no level sets may
// have neither a value nor a count; any other row has one of the two.
func (l *live) rowProblems(answer string) []string {
	d, out := l.readWork(answer)
	if d.ClaudeCode == nil {
		return out
	}
	if len(d.ClaudeCode.Rows) == 0 {
		out = append(out, "claude_code.rows is empty")
	}
	model := mainKey{Value: json.RawMessage("not listed")}
	for _, k := range d.ClaudeCode.Rows {
		if k.Key == "model" {
			model = k
		}
		if len(k.NotRead) > 0 {
			out = append(out, fmt.Sprintf("the row %s was not read: %v", k.Key, k.NotRead))
		} else if none(k.Value) && k.Count == nil && len(k.Levels) > 0 {
			out = append(out, fmt.Sprintf("the row %s, set by %v, has neither a value nor a count", k.Key, k.Levels))
		}
	}
	if m := l.cfg.Model; m != "" && (string(model.Value) != jsonText(m) || !slices.Equal(model.Levels, []string{"shared"})) {
		out = append(out, fmt.Sprintf("the row model is %s from %v, not %s from [shared]", model.Value, model.Levels, jsonText(m)))
	}
	return out
}

// fileProblems: the folder's shared file is listed with the memory folder the
// run wrote into it.
func (l *live) fileProblems(answer string) []string {
	d, out := l.readWork(answer)
	if d.ClaudeCode == nil {
		return out
	}
	const key = "autoMemoryDirectory"
	want := jsonText(realPath(l.p.Memory))
	for _, f := range d.ClaudeCode.Files {
		if realPath(f.Path) != realPath(l.workSettings()) {
			continue
		}
		got := "not set"
		for _, s := range f.Settings {
			if s.Key == key {
				got = string(s.Value)
			}
		}
		if got != want || f.Level != "shared" {
			return append(out, fmt.Sprintf("claude_code.files gives %s of the level %s with %s %s, not shared with %s", f.Path, f.Level, key, got, want))
		}
		l.printf("claude_code.files gives %s, shared, with %s %s\n", f.Path, key, got)
		return out
	}
	return append(out, "claude_code.files does not list "+l.workSettings())
}

func (l *live) readWork(answer string) (d workDoc, out []string) {
	if err := json.Unmarshal([]byte(answer), &d); err != nil {
		return workDoc{}, []string{"settings --json did not read: " + err.Error()}
	}
	if d.Schema != answerSchema || d.Folder != workName {
		out = append(out, fmt.Sprintf("settings --json has the schema %d for the folder %s, not %d for %s", d.Schema, orNone(d.Folder), answerSchema, workName))
	}
	if d.ClaudeCode == nil {
		out = append(out, "settings --json has no claude_code")
	}
	return d, out
}

// jsonText is a text as JSON.
func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// reportStep reads the report of the last day.
func (l *live) reportStep() step {
	return step{name: "the report's cost", action: (*live).reportCost,
		plan: []string{
			l.p.Bin + " report --json (its answer is left out of the capture: it says whose the account is and what it used)",
			"check: tokens is ok, and each of its rows, if any, has a cost_usd that is a number or null, one at least a number",
		}}
}

func (l *live) reportCost() []string {
	r, out := l.leftOut("it says whose the account is and what it used", "report", "--json")
	if !ended(r) {
		return out
	}
	rows, priced, p := costProblems(r.Stdout)
	l.printf("the report has %d rows of tokens, %d of them with a cost\n", rows, priced)
	return append(out, p...)
}

// costProblems checks the report's tokens and counts their rows.
func costProblems(answer string) (rows, priced int, out []string) {
	var d struct {
		Tokens struct {
			State  string                       `json:"state"`
			Reason string                       `json:"reason"`
			Rows   []map[string]json.RawMessage `json:"rows"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal([]byte(answer), &d); err != nil {
		return 0, 0, []string{"report --json did not read: " + err.Error()}
	}
	if d.Tokens.State != "ok" {
		return 0, 0, []string{fmt.Sprintf("the report's tokens are %s, not ok: %s", orNone(d.Tokens.State), orNone(d.Tokens.Reason))}
	}
	for i, row := range d.Tokens.Rows {
		v, there := row["cost_usd"]
		var usd float64
		switch {
		case !there:
			out = append(out, fmt.Sprintf("the row %d of the report's tokens has no cost_usd", i+1))
		case none(v):
		case json.Unmarshal(v, &usd) != nil:
			out = append(out, fmt.Sprintf("the cost_usd of the row %d of the report's tokens is neither a number nor null", i+1))
		default:
			priced++
		}
	}
	if len(d.Tokens.Rows) > 0 && priced == 0 {
		out = append(out, fmt.Sprintf("none of the %d rows of the report's tokens has a cost", len(d.Tokens.Rows)))
	}
	return len(d.Tokens.Rows), priced, out
}
