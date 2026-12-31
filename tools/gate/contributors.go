package main

import (
	"fmt"
	"go/types"
	"slices"
)

// What a module can add to an answer or a decision that another part of the
// program makes: the contributors, each made by an exported function of the core
// that returns a core.Part. The README of this tool holds the same table, and a
// test compares the two. A function that is in no row fails the definitions
// step, so that a new kind is added on purpose: only where no fact, notification
// or kind that is here already serves.
type contributor struct {
	fn       string // the function of the core
	kind     string
	provides string
}

const (
	contributorsStart = "<!-- contributors table -->"
	contributorsEnd   = "<!-- end contributors table -->"
)

var defaultContributors = []contributor{
	{"StatusPart", "status part", "a module's fields in the status"},
	{"TextPart", "text part", "what a session is told at its start, at a turn and after an answer"},
	{"ReportPart", "report part", "a module's part of the host's report"},
	{"ReportAccounts", "report part", "whose logins there are, for the report"},
	{"TokenCounter", "report part", "the count of the tokens used in a time, for the report"},
	{"SpecPart", "spec part", "options, environment and settings of the launch spec of a folder's service"},
	{"SpecPartOf", "spec part", "the same of the kinds of service that a module names"},
	{"ServicesBeside", "spec part", "which services a module has beside the folders'"},
	{"StartInput", "spec part", "whether what the launch specs were made from is read again before a service starts"},
	{"ImpactPart", "impact part", "what disabling or removing a folder interrupts"},
	{"SettingPart", "setting part", "what a changed setting means now"},
	{"SessionReader", "reader", "the recorded sessions"},
	{"HandReader", "reader", "the recorded id of a session opened by hand"},
	{"TalkReader", "reader", "a folder's sessions as conversations with the user"},
	{"FolderReader", "reader", "the folders' short names and paths, and the names the host has had"},
	{"SessionBook", "reader", "the name of the next session of a folder, and the record of one that nestbox opened"},
	{"SessionOpener", "reader", "a session of a folder, opened in Claude Code's background"},
	{"OnlineReader", "reader", "the folders that were online when an earlier warden recorded them"},
	{"AccountReader", "reader", "the accounts the login was read as"},
	{"LoginReader", "reader", "the login, read again before a query that goes by the account in use"},
	{"BootReader", "reader", "whether nestbox starts with the host, read for the settings query"},
	{"ModeReader", "reader", "the permission mode a folder's sessions start in"},
	{"LineTaker", "reader", "whether a session in a permission mode takes a line from outside"},
	{"CapabilityReader", "reader", "what is known of a capability of a Claude Code version"},
	{"UnshownPart", "setting part", "which folders must restart before the user is shown the messages that come in there"},
	{"SettingCheck", "setting part", "why a value that somebody sets cannot be taken"},
	{"ListKeeper", "setting part", "where an item goes in a list whose order counts, and a change of it in words"},
	{"NextSettings", "setting part", "why settings cannot stand together as a change leaves them, and what they cost"},
	{"DeliveryReader", "reader", "what is set to come into a folder's sessions"},
	{"UsageLimitReader", "reader", "the usage limit of the account that the readings tell of"},
	{"BetweenRuns", "spec part", "whether something is to be done for a folder between the end of its service and the next start, and what is done before a start"},
	{"FirstChooser", "reader", "which session of a folder is to be open first after its service starts"},
	{"FirstNamer", "reader", "which sessions Claude Code was told to take up first, and by when each is open"},
	{"TurnTeller", "reader", "whether the user may be shown something at the end of a turn in a folder"},
	{"PromptReader", "reader", "whether the turn that a session is in began with the user's own prompt"},
	{"ExtensionReader", "reader", "the installed extensions, and the hand-over of an item or a report to one's program"},
	{"WayPart", "way", "a way into the sessions of a tool, by which the inbox reaches them"},
	{"InboxPart", "way", "the inbox, to which the ways tell what happens in the sessions"},
	{"JobsUnderWay", "jobs under way", "which jobs of a module are under way that may not be cut short"},
	{"RestartsAfterJobs", "jobs under way", "that a module's restarts for an idle service wait for the others' jobs"},
	{"KeepPart", "refused content", "the place where the content of a refused input is kept"},
	{"BeforeHello", "hello check", "a check that a new warden passes before it answers the keeper"},
}

// contributorProblems compares the functions of the core that return a Part with
// the table: one that is not listed, and, in a whole tree, a row without one.
func contributorProblems(table []contributor, found []string, whole bool) []string {
	var out []string
	listed := map[string]bool{}
	for _, c := range table {
		if listed[c.fn] {
			out = append(out, fmt.Sprintf("core.%s stands twice in the table of tools/gate/contributors.go", c.fn))
		}
		listed[c.fn] = true
		if whole && !slices.Contains(found, c.fn) {
			out = append(out, fmt.Sprintf("core.%s is in the table of tools/gate/contributors.go, and the core has no such contributor; "+
				"take its line out there and in the README", c.fn))
		}
	}
	for _, fn := range found {
		if !listed[fn] {
			out = append(out, fmt.Sprintf("core.%s returns a Part and is no contributor of the table in tools/gate/contributors.go; "+
				"use a fact, a notification or a kind that is there, or enter it there and in the README", fn))
		}
	}
	return out
}

// contributorsOf are the exported functions of the package that return its type
// Part, in the order of their names.
func contributorsOf(core *types.Package) []string {
	var out []string
	for _, name := range core.Scope().Names() {
		fn, ok := core.Scope().Lookup(name).(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		results := fn.Type().(*types.Signature).Results()
		for i := range results.Len() {
			if namedPath(results.At(i).Type()) == core.Path()+".Part" {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// checkContributors returns the problems of the core's contributors and how many
// there are.
func checkContributors(e *env, tm *typedModule) ([]string, int) {
	var found []string
	for _, run := range tm.runs {
		for _, p := range run {
			if p.path == tm.module+"/internal/core" {
				for _, fn := range contributorsOf(p.pkg) {
					if !slices.Contains(found, fn) {
						found = append(found, fn)
					}
				}
			}
		}
	}
	return contributorProblems(defaultContributors, found, !e.partial), len(found)
}

// contributorRows renders the table as the README holds it.
func contributorRows(table []contributor) [][]string {
	var out [][]string
	for _, c := range table {
		out = append(out, []string{"`" + c.fn + "`", c.kind, c.provides})
	}
	return out
}
