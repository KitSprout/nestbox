package app

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/decl"
)

// notInTheText are the default fields of a list's answer that its table does not
// show, each with the reason. A field that is neither shown nor here is one that
// the user would never learn of.
var notInTheText = map[string]string{
	"blocked kind":                           "message is the only one so far",
	"blocked text_truncated":                 "blocked read shows the whole text",
	"events what":                            "below the table",
	"events todo":                            "below the table",
	"events closed_at":                       "the state says that it ended",
	"events marked_by":                       "the state says that it was acknowledged",
	"extensions source":                      "for a program; extensions update names where it comes from",
	"extensions in_place":                    "for a program; its folder is what the author works in",
	"extensions settings":                    "settings shows them",
	"extensions commands":                    "help lists them",
	"extensions messages":                    "settings shows what was chosen for it",
	"extensions inbox":                       "settings shows what was chosen for it",
	"extensions report":                      "settings shows what was chosen for it",
	"extensions service.since":               "the state says whether it runs",
	"extensions service.last_end":            "the state is problem, with the reason, when it ends again and again",
	"extensions available repository":        "extensions add names it before it asks",
	"extensions available homepage":          "for a program; the repository leads there",
	"inbox kind":                             "for a program; the id says whether it is a message or an event",
	"inbox reply_to":                         "inbox read shows it",
	"inbox labels":                           "inbox read shows it",
	"inbox expires_at":                       "inbox read shows it",
	"inbox state_changed_at":                 "inbox read shows it",
	"inbox remote":                           "the sender's address says it",
	"inbox from_title":                       "the sender's address says who it is",
	"inbox held":                             "the column NEXT says what it waits for",
	"inbox held_until":                       "the column NEXT says what it waits for",
	"inbox text_truncated":                   "the text ends in ...",
	"sessions id":                            "the address holds it; one opened by hand outside a service has none, and --json gives it",
	"sessions folder":                        "the address holds it; one opened by hand outside a service has none, and --json gives it",
	"sessions kind":                          "the address holds it; one opened by hand outside a service has none, and --json gives it",
	"sessions started_at":                    "for a program; the table says when it was last active",
	"sessions ended_at":                      "the state says that it ended",
	"sessions turns":                         "for a program",
	"sessions model":                         "sessions history shows it",
	"sessions context.window_tokens":         "the share of it is beside the tokens",
	"sessions history id":                    "the address holds it; one opened by hand outside a service has none, and --json gives it",
	"sessions history folder":                "the address holds it; one opened by hand outside a service has none, and --json gives it",
	"sessions history turns":                 "for a program",
	"sessions history context.window_tokens": "the share of it is beside the tokens",
}

func TestEveryDefaultFieldOfAListIsInItsTextOrHasAReason(t *testing.T) {
	left := maps.Clone(notInTheText)
	for _, d := range Declarations() {
		for _, c := range d.Commands() {
			if c.List == nil || c.JSON == nil || !c.Shaped() || c.TextOfReply {
				continue
			}
			f, err := c.Form()
			if err != nil {
				t.Fatal(err)
			}
			var shown []string
			for _, x := range c.List.Columns {
				shown = append(shown, x.Field, x.Share, x.Else, x.Note, x.After, x.From, x.Repeats)
			}
			var walk func(before string, fields []decl.FormField)
			walk = func(before string, fields []decl.FormField) {
				for _, x := range fields {
					path := before + x.Name
					if !slices.Contains(shown, path) && !x.Verbose {
						delete(left, c.Name+" "+path)
					}
					switch {
					case x.Verbose || x.Name == decl.NotRead || slices.Contains(shown, path) || notInTheText[c.Name+" "+path] != "":
					case slices.ContainsFunc(shown, func(s string) bool { return strings.HasPrefix(s, path+".") }):
						walk(path+".", x.Fields)
					default:
						t.Errorf("nestbox %s: the default field %s is not in the text, and nothing says why", c.Name, path)
					}
				}
			}
			for _, x := range f.Fields {
				if x.Name == decl.Rows {
					walk("", x.Fields)
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(left)) {
		t.Errorf("%s has a reason here and needs none", name)
	}
}
