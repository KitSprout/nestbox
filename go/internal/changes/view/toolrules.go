package view

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/changes/values"
	"nestbox/internal/core/coredecl"
)

// ofExtension begins the names of the tools that extensions add. A rule for one is not
// judged: extensions come and go.
const ofExtension = "ext_"

// noSuchTool is what a warning says of such a rule.
const noSuchTool = "names a nestbox tool that does not exist"

// howToCorrect stands after the warnings of rules that name no tool.
const howToCorrect = "Ask in the entry to correct it, or use 'nestbox settings set --claude <target>'."

// tools are the names of nestbox's tools.
func (rd *Reader) tools() (out []string) {
	for _, d := range rd.c.Declarations() {
		for _, t := range d.Tools() {
			out = append(out, t.Name)
		}
	}
	return out
}

// rulesWithoutTool are the permission rules of the files that name a tool of nestbox's
// which there is not, a sentence for each rule of each file. Such a rule has no effect,
// and nobody says so elsewhere. One is passed over where the same list has the tool's
// present name too, since an update leaves the former one there on purpose.
func (rd *Reader) rulesWithoutTool(files []ccsettings.Content) []string {
	tools := rd.tools()
	var out []string
	seen := map[string]bool{}
	for _, c := range files {
		if seen[c.File.Path] || c.File.Scope == ccsettings.Service {
			continue // looked at already, or nestbox's own
		}
		seen[c.File.Path] = true
		rules := ccsettings.Combine([]ccsettings.Content{c}, nil, "").Rules
		for _, list := range [][]ccsettings.Rule{rules.Deny, rules.Ask, rules.Allow} {
			for _, r := range list {
				named, ours := strings.CutPrefix(r.Text, toolPrefix+"__")
				named, _, _ = strings.Cut(named, "(") // the tool is what stands before
				if !ours || namesATool(named, tools) {
					continue
				}
				now := coredecl.FormerTools[named]
				if now != "" && slices.ContainsFunc(list, func(o ccsettings.Rule) bool { return o.Text == toolPrefix+"__"+now }) {
					continue
				}
				text := fmt.Sprintf("%s: the rule %q "+noSuchTool, values.Home(c.File.Path), r.Text)
				if now != "" {
					text += "; its name now is " + now
				}
				if !slices.Contains(out, text) {
					out = append(out, text)
				}
			}
		}
	}
	return out
}

// namesATool says that a rule's name, in which * stands for anything, is that of one of
// the tools, or can be that of an extension's.
func namesATool(name string, tools []string) bool {
	begins, _, open := strings.Cut(name, "*")
	if strings.HasPrefix(begins, ofExtension) || open && strings.HasPrefix(ofExtension, begins) {
		return true
	}
	parts := strings.Split(name, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	is := regexp.MustCompile("^" + strings.Join(parts, ".*") + "$")
	return slices.ContainsFunc(tools, is.MatchString)
}
