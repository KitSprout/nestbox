package app

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// notInTheText are the default fields of a list's answer that its table does not
// show, each with the reason. A field that is neither shown nor here is one that
// the user would never learn of.
var notInTheText = map[string]string{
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
	"usage history quotas.resets_at":         "for a program; nestbox usage shows when each limit starts again",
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
				if !x.Full {
					shown = append(append(shown, x.Field, x.Share, x.Else, x.Note, x.After, x.From, x.Repeats), x.Reads...)
				}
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

// notInTheView is notInTheText for a view that is no list.
var notInTheView = map[string]string{
	"backup last.what":        "null where the last one went well; why one did not is in the text",
	"blocked read kind":       "message is the only one so far",
	"login rows.read_at":      "for a program; the full status says when it was read",
	"usage observed_at":       "the text says when each reading was made",
	"usage rows.reason":       "null where the reading worked; else in words in place of the figures",
	"usage rows.quotas.scope": "null for the whole account; else in the quota's name",
}

// Of a view that is no list a default field is in the text when the text is
// another one with another value of it.
func TestEveryDefaultFieldOfAViewIsInItsTextOrHasAReason(t *testing.T) {
	left := maps.Clone(notInTheView)
	for _, c := range commandsNamed("backup", "blocked read", "login", "time", "usage") {
		reply, err := os.ReadFile(filepath.Join(answersDir, strings.ReplaceAll(c.Name, " ", "-")+".reply.json"))
		if err != nil {
			t.Fatal(err)
		}
		form, err := c.Form()
		if err != nil {
			t.Fatal(err)
		}
		answer, err := c.Public(reply, "studio", decl.Pick{Verbose: true}, 0)
		if err != nil {
			t.Fatal(err)
		}
		text := func(v map[string]any) string {
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			var out strings.Builder
			if err := c.Render(b, textfmt.New(&out, textfmt.Plain, 0)); err != nil {
				t.Fatalf("%s: %v", c.Name, err)
			}
			return out.String()
		}
		var whole map[string]any
		if err := json.Unmarshal(answer, &whole); err != nil {
			t.Fatal(err)
		}
		was := text(whole)
		var walk func(before string, in map[string]any, fields []decl.FormField)
		walk = func(before string, in map[string]any, fields []decl.FormField) {
			for _, x := range fields {
				path, old := before+x.Name, in[x.Name]
				if x.Verbose || slices.Contains([]string{"schema", "host", decl.NotRead}, x.Name) {
					continue
				}
				if o, ok := old.(map[string]any); ok {
					walk(path+".", o, x.Fields)
					continue
				}
				if l, ok := old.([]any); ok && x.List { // the first row stands for the others
					walk(path+".", l[0].(map[string]any), x.Fields)
					continue
				}
				in[x.Name] = another(old)
				seen := text(whole) != was
				in[x.Name] = old
				if why := notInTheView[c.Name+" "+path]; !seen && why == "" {
					t.Errorf("nestbox %s: the default field %s is not in the text, and nothing says why", c.Name, path)
				} else if !seen {
					delete(left, c.Name+" "+path)
				}
			}
		}
		walk("", whole, form.Fields)
	}
	for _, name := range slices.Sorted(maps.Keys(left)) {
		t.Errorf("%s has a reason here and needs none", name)
	}
}

// another is a value of the same kind that differs from v.
func another(v any) any {
	switch x := v.(type) {
	case bool:
		return !x
	case float64:
		return 2*x + 1
	case string:
		if at, err := time.Parse(time.RFC3339, x); err == nil {
			return at.Add(25 * time.Hour).Format(time.RFC3339)
		}
		return x + "x"
	}
	return "x"
}
