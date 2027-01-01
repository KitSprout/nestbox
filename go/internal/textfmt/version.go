package textfmt

import (
	"encoding/json"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// Version writes the answer of nestbox version, and of the tool that gives the same: for each program a
// line with its version, below it how its updates stand, with the last check, then the
// last switch, and what is not as it should be.
func Version(data json.RawMessage, out decl.Out, zone *time.Location) error {
	var v struct {
		api.VersionForm
		NotRead []string `json:"not_read"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	n := v.Nestbox
	line := "nestbox " + v.Version
	switch {
	case n == nil:
	case n.Switch != nil:
		line += " (" + SwitchText(n.KindVersions, zone) + ")"
	case lastFailed(n.LastSwitch, v.Version):
		l := n.LastSwitch
		line += " (the " + SwitchWord(l.From, l.To) + " to " + l.To + " failed"
		if l.Stage != "" {
			line += " " + SwitchFailed(l.Stage, l.From, l.To)
		}
		if l.Code != "" {
			line += ": " + strings.ReplaceAll(l.Code, "_", " ")
		}
		line += ")"
	}
	out.Line(0, 0, line)
	if n != nil {
		if n.Version != "" && n.Version != v.Version {
			out.Line(2, 2, "This command is of "+v.Version+"; nestbox "+n.Version+" runs.")
		}
		kindText(n.Version, n.KindVersions, out, zone)
		if n.LastTry != "" {
			out.Line(2, 4, n.LastTry)
		}
		for _, f := range n.FoldersOnOtherVersion {
			text := "The service of " + f.Folder + " still runs " + f.Version
			if f.Hold != "" {
				why, known := StateReasons[f.Hold]
				if !known {
					why = strings.ReplaceAll(f.Hold, "_", " ")
				}
				text += ", since it cannot restart: " + why
			}
			out.Line(2, 2, text+".")
		}
	}
	if c := v.ClaudeCode; c != nil {
		line := "Claude Code " + c.Version
		if c.Version == "" {
			line = "No Claude Code yet"
		}
		if c.State != "ok" && c.State != "" {
			line += " " + c.State
		}
		out.Line(0, 0, line+", channel "+c.Channel)
		kindText(c.Version, c.KindVersions, out, zone)
		for _, m := range c.Missing {
			out.Line(2, 4, "It lacks "+m.What+", so "+m.Instead+".")
		}
	}
	if len(v.NotRead) > 0 {
		out.Line(0, 0, "nestbox did not answer, so no more is known.")
	}
	return nil
}

// kindText is how the versions of one program stand, of which inUse is in use, the last
// check and the last switch.
func kindText(inUse string, k api.KindVersions, out decl.Out, zone *time.Location) {
	if k.Outcome != "" {
		text := k.StandingOf(inUse).Text()
		if k.Switch != nil {
			text = SwitchText(k, zone)
		}
		if k.Mode == "off" && k.Switch == nil && (k.Outcome != api.OutcomeNotChecked || k.Reason == "") {
			text += "; updates off"
		}
		if k.LastCheckAt != "" {
			text += "; last check " + timeText(k.LastCheckAt, zone)
		}
		if k.CheckFailedSince != "" {
			text += "; no check has succeeded since " + timeText(k.CheckFailedSince, zone)
		}
		out.Line(2, 4, text)
	}
	l := k.LastSwitch
	if l == nil {
		return
	}
	out.Line(2, 4, "last "+SwitchWord(l.From, l.To)+": "+LastSwitchText(l, zone, out.Address))
	for _, note := range l.Notes {
		out.Line(4, 4, note)
	}
}

// SwitchWord is what a switch between two versions is called: an update, or a switch where
// it went back or that is not known.
func SwitchWord(from, to string) string {
	if from != "" && api.Newer(to, from) {
		return "update"
	}
	return "switch"
}

// SwitchFailed is where such a switch failed, in words that stand after that one.
func SwitchFailed(stage, from, to string) string {
	if stage == "convert" && SwitchWord(from, to) == "update" {
		return "while converting the stored data"
	}
	return api.StageFailed(stage)
}

// LastSwitchText is how a switch went: between which versions, when, who asked for it, and
// why it failed.
func LastSwitchText(l *api.LastSwitch, zone *time.Location, address func(string) string) string {
	text := ""
	if l.From != "" {
		text += l.From + " to "
	}
	text += l.To
	if l.At != "" {
		text += ", " + timeText(l.At, zone)
	}
	switch by := l.AskedBy; {
	case by == nil:
		text += ", by itself"
	case by.Session != "":
		text += ", asked for in " + address(by.Session)
	case by.Type == "session":
		text += ", asked for in a session"
	case by.Type == "program":
		text += ", asked for by a program"
	default:
		text += ", asked for at a terminal"
	}
	if l.Outcome != "done" {
		why := l.Detail
		if why == "" {
			why = strings.ReplaceAll(l.Code, "_", " ")
		}
		text += "; it failed"
		if l.Stage != "" {
			text += " " + SwitchFailed(l.Stage, l.From, l.To)
		}
		if why != "" {
			text += " (" + why + ")"
		}
		if l.Outcome == "returned" && l.From != "" {
			text += ", and " + l.From + " runs again"
		}
	}
	return text
}

// SwitchText is a switch under way: its stage, and when a trial ends, what it waits for,
// or what to do where nothing drives it.
func SwitchText(k api.KindVersions, zone *time.Location) string {
	u := k.Switch
	text := api.Standing{Outcome: api.OutcomeSwitching, Version: u.To, Stage: u.Stage}.Text()
	switch {
	case u.Unsettled != "":
		return text + ", " + u.Unsettled
	case u.WaitingFor == "idle" && len(u.Folders) > 0:
		return text + ", waiting for idle folders: " + strings.Join(u.Folders, ", ")
	case u.WaitingFor == "idle":
		return text + ", waiting for idle folders"
	case u.WaitingFor != "":
		return text + ", waiting for " + api.JobEnd(u.WaitingFor)
	case u.EndsAt != "":
		return text + ", done about " + clockText(u.EndsAt, zone)
	}
	return text
}

func timeText(at string, zone *time.Location) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return at
	}
	return Time(t, zone)
}

func clockText(at string, zone *time.Location) string {
	t, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return at
	}
	return t.In(zone).Format("15:04")
}

// lastFailed says whether the last switch of versions failed and still says
// something of the version that runs: the one it returned to, or the one that
// stayed in place and did not start well.
func lastFailed(l *api.LastSwitch, running string) bool {
	if l == nil || l.Code == "cancelled" {
		return false
	}
	switch l.Outcome {
	case "returned":
		return running == l.From
	case "failed":
		return running == l.From || running == l.To
	}
	return false
}
