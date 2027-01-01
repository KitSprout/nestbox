package decl

import (
	"slices"
	"testing"
)

// Every refusal of Check with its whole text: what a module's writer reads.
func TestCheckSaysEachRefusalInItsWords(t *testing.T) {
	op := Op{Name: "op", Kind: Query}
	tool := func(f func(*Tool)) func(*Decl) {
		c := Tool{Name: "things_look", Op: "things_look", Alone: "it is a test", Description: "Show the things.", Group: "things"}
		f(&c)
		return func(d *Decl) { d.Op(Op{Name: "things_look", Kind: Query}); d.Tool(c) }
	}
	command := func(f func(*Command)) func(*Decl) {
		c := Command{Name: "things", Op: "op", Kind: CommandQuery, Examples: []Example{{Line: "nestbox things", Doc: "List the things."}}}
		f(&c)
		return func(d *Decl) { d.Op(op); d.Command(c) }
	}
	column := []Column{{Head: "ID", Field: "id"}}
	format := Format{Name: "database", Label: "the database", Where: "state/nestbox.db", Writes: 2, Reads: 2,
		Steps: []Step{{From: 1, Version: "0.4.1"}}}
	run := func(Conversion) error { return nil }
	pattern := Pattern{Name: "line", Doc: "A line.", Seen: "2.1.358", Without: "It is not told."}
	capability := func(f func(*Capability)) Capability {
		c := Capability{Name: "login", Owner: "m", Doc: "The login.", Patterns: []string{"line"}, Found: FoundByAnswer, Need: Optional, Without: "It is unknown.",
			Lost: "the login", Instead: "it is unknown"}
		f(&c)
		return c
	}
	way := func(f func(*DeliveryWay)) DeliveryWay {
		w := DeliveryWay{Name: "at_once", Label: "At once", Doc: "At arrival.", Asked: "at once", Statement: "{Who} come in.", Turn: true, Alone: true,
			Fields: []WayField{{Name: "content", Row: "Content"}}}
		f(&w)
		return w
	}
	for _, c := range []struct {
		what    string
		declare func(*Decl)
		want    []string
	}{
		{"a key's name", func(d *Decl) { d.Key(testKey{"Usage", Host}) }, []string{`settings key "Usage": not a dotted lowercase name`}},
		{"a key twice", func(d *Decl) { d.Key(testKey{"usage", Host}, testKey{"usage", Host}) }, []string{`settings key "usage" is declared by m and m`}},
		{"a code's name", func(d *Decl) { d.Code(testCode{"folder.down"}) }, []string{`event code "folder.down": not a lowercase name`}},
		{"a code twice", func(d *Decl) { d.Code(testCode{"down"}, testCode{"down"}) }, []string{`event code "down" is declared by m and m`}},
		{"an operation's name", func(d *Decl) { d.Op(Op{Name: "Do It", Kind: Query}) }, []string{`operation "Do It": not a lowercase name`}},
		{"an operation twice", func(d *Decl) { d.Op(op, op) }, []string{`operation "op" is declared by m and m`}},
		{"an operation of no kind", func(d *Decl) { d.Op(Op{Name: "op"}) }, []string{`operation "op": no kind`}},
		{"an operation of a kind that is none", func(d *Decl) { d.Op(Op{Name: "op", Kind: ToolCall + 1}) }, []string{`operation "op": no kind`}},
		{"a query without a terminal", func(d *Decl) { d.Op(Op{Name: "op", Kind: Query, Unattended: true}) },
			[]string{`operation "op": only an action can be called without a terminal`}},
		{"a tool's name", tool(func(t *Tool) { t.Name = "things_Look" }), []string{`tool "things_Look": not a lowercase name`,
			`tool "things_Look": its operation "things_look" has another name`}},
		{"a tool's operation", tool(func(t *Tool) { t.Op = "gone" }), []string{`tool "things_look": operation "gone" is not declared`,
			`tool "things_look": its operation "gone" has another name`}},
		{"a tool's description", tool(func(t *Tool) { t.Description = "Show! All of it." }),
			[]string{`tool "things_look": the description must be one sentence starting with a capital letter`}},
		{"a tool's group", tool(func(t *Tool) { t.Group = "The things" }), []string{`tool "things_look": without a command its name begins with its group, The things_`,
			`tool "things_look": no group, or a group that is not a lowercase name`}},
		{"a tool of a change", func(d *Decl) {
			d.Op(Op{Name: "things_set", Kind: Change})
			d.Tool(Tool{Name: "things_set", Op: "things_set", Alone: "it is a test", Description: "Set it.", Group: "things"})
		}, []string{`tool "things_set": a tool of the change operation "things_set" must be entry-only, or answer only what its session asked for`}},
		{"a command's name", command(func(c *Command) { c.Name, c.Examples[0].Line = "Things", "nestbox Things" }), []string{`command "Things": not lowercase words`}},
		{"a command's operation", command(func(c *Command) { c.Op = "gone" }), []string{`command "things": operation "gone" is not declared`}},
		{"no example", command(func(c *Command) { c.Examples = nil }), []string{`command "things": help needs at least one example`}},
		{"another command's example", command(func(c *Command) { c.Examples[0].Line = "nestbox other" }),
			[]string{`command "things": example "nestbox other" does not start with the command`}},
		{"an example's description", command(func(c *Command) { c.Examples[0].Doc = "list" }),
			[]string{`command "things": the description of example "nestbox things" must be one sentence starting with a capital letter`}},
		{"the details", command(func(c *Command) { c.Details = "No full stop" }),
			[]string{`command "things": a paragraph of the details must be one line that ends in a full stop: "No full stop"`}},
		{"an option of the command line's", command(func(c *Command) { c.Flags = []Flag{{Name: "plain"}} }), []string{`command "things": option --plain is the command line's own`}},
		{"a short option", command(func(c *Command) { c.Flags = []Flag{{Name: "vv", Short: true}} }), []string{`command "things": short option "vv" is not one letter`}},
		{"a list without columns", command(func(c *Command) { c.List = &List{} }), []string{`command "things": a list needs columns`}},
		{"a list's limit", command(func(c *Command) { c.List = &List{Columns: column, Limit: 5} }),
			[]string{`command "things": a list with a default limit needs a member of the reply that holds its rows`}},
		{"what cuts a list", command(func(c *Command) { c.List = &List{Columns: column, CutWith: []string{"since"}} }),
			[]string{`command "things": a list is cut with option --since, which the command does not declare`}},
		{"a column", command(func(c *Command) { c.List = &List{Columns: []Column{{Field: "id"}}} }), []string{`command "things": a column needs a heading and a field`}},
		{"a table twice", func(d *Decl) { d.Table("things", "things") }, []string{`table "things" is declared by m and m`}},
		{"the first migration", func(d *Decl) { d.Migration(Migration{Version: 2}, Migration{Version: 4}) }, []string{`m: migration versions must rise from 1 by one`}},
		{"a limit twice", func(d *Decl) { d.Limit(Limit{Name: "slow"}, Limit{Name: "slow"}) }, []string{`limit "slow" is declared by m and m`}},
		{"a hook event's name", func(d *Decl) { d.HookEvent(HookEvent{Name: "stop", Doc: "A turn ended."}) },
			[]string{`hook event "stop": not a name as Claude Code writes its hook events`}},
		{"a hook event's description", func(d *Decl) { d.HookEvent(HookEvent{Name: HookStop}) },
			[]string{`hook event "Stop": the description must be one sentence starting with a capital letter`}},
		{"a hook event twice", func(d *Decl) {
			d.HookEvent(HookEvent{Name: HookStop, Doc: "A turn ended."}, HookEvent{Name: "Stop", Doc: "Again."})
		}, []string{`hook event "Stop" is declared by m and m`}},
		{"a kind of service's name", func(d *Decl) { d.ServiceKind(ServiceKind{Name: "One-shot", Doc: "A run."}) },
			[]string{`kind of service "One-shot": not a lowercase name`}},
		{"a kind of service's description", func(d *Decl) { d.ServiceKind(ServiceKind{Name: "run"}) },
			[]string{`kind of service "run": the description must be one sentence starting with a capital letter`}},
		{"a kind of service twice", func(d *Decl) {
			d.ServiceKind(ServiceKind{Name: "run", Doc: "A run."}, ServiceKind{Name: "run", Doc: "Again."})
		}, []string{`kind of service "run" is declared by m and m`}},
		{"a kind of version that says all of it", func(d *Decl) {
			d.VersionKind(VersionKind{Name: "tool", Program: "Tool", Doc: "From its site.", Back: "the one before"})
		}, nil},
		{"a kind of version that says nothing", func(d *Decl) { d.VersionKind(VersionKind{Name: "Tool"}) }, []string{
			`kind of version "Tool": not a lowercase name`, `kind of version "Tool": the description must be one sentence starting with a capital letter`,
			`kind of version "Tool": it must say what the texts call it and what it goes back to`}},
		{"a kind of version twice", func(d *Decl) {
			k := VersionKind{Name: "tool", Program: "Tool", Doc: "From its site.", Back: "the one before"}
			d.VersionKind(k, k)
		}, []string{`kind of version "tool" is declared by m and m`}},
		{"a delivery way that says all of it", func(d *Decl) { d.DeliveryWay(way(func(*DeliveryWay) {})) }, nil},
		{"a delivery way's name", func(d *Decl) { d.DeliveryWay(way(func(w *DeliveryWay) { w.Name = "At once" })) },
			[]string{`delivery way "At once": not a lowercase name`}},
		{"a delivery way twice", func(d *Decl) { d.DeliveryWay(way(func(*DeliveryWay) {}), way(func(*DeliveryWay) {})) },
			[]string{`delivery way "at_once" is declared by m and m`}},
		{"a delivery way that says nothing", func(d *Decl) { d.DeliveryWay(DeliveryWay{Name: "at_once"}) }, []string{
			`delivery way "at_once": the description must be one sentence starting with a capital letter`,
			`delivery way "at_once": no label for the menus`, `delivery way "at_once": not said to the session that asks for it what it does`, `delivery way "at_once": what a change is confirmed with must be a sentence`}},
		{"an extension capability that says all of it", func(d *Decl) {
			d.ExtensionCapability(ExtensionCapability{Name: "page", Doc: "It has a page.", Permission: []string{"Opens {url}."},
				Rows: []ExtensionRow{{Label: "Opens", Takes: "yes or no", Default: "yes", Writes: "page"}}})
		}, nil},
		{"an extension capability that says too little", func(d *Decl) {
			d.ExtensionCapability(ExtensionCapability{Name: "page", Doc: "a page", Permission: []string{"Opens {url."},
				Rows: []ExtensionRow{{Label: "Opens", Takes: "a", Default: "a", Writes: "page"}, {Writes: "page"}}}, ExtensionCapability{Name: "page", Doc: "Again."})
		}, []string{`extension capability "page": the description must be one sentence starting with a capital letter`,
			`extension capability "page": a line of its permission is empty or has a brace alone`,
			`extension capability "page": a row needs its label, what it takes, its default and the choice it writes`,
			`extension capability "page": two rows write page`, `extension capability "page" is declared by m and m`}},
		{"a part of the contract with extensions that says too little", func(d *Decl) {
			d.ProtocolType(ProtocolType{Name: "ack", Doc: "an end", Form: struct {
				ID   string `json:"id" doc:"its id"`
				Mood string `json:"mood"`
			}{}}, ProtocolType{Name: "ack", Doc: "Again.", From: ByBoth})
			d.ItemKind(ItemKind{Name: "reply", Doc: "An answer.", Needs: []string{"text"}, States: []string{"read"}})
			d.ProtocolError(ProtocolError{Name: "size", Doc: "too large"})
		}, []string{`protocol type "ack": the description must be one sentence starting with a capital letter`, `protocol type "ack": it does not say who writes it`,
			`protocol type "ack": the field id is the envelope's own`, `protocol type "ack": the field Mood has no json name or no doc`,
			`protocol type "ack" is declared by m and m`, `protocol type "ack": it has no form`,
			`item kind "reply": it always has text, which is none of its fields`, `item kind "reply": a kind with states has the field state, and no other`,
			`protocol error "size": the description must be one sentence starting with a capital letter`}},
		{"a delivery way that acts alone without a turn", func(d *Decl) { d.DeliveryWay(way(func(w *DeliveryWay) { w.Turn = false })) },
			[]string{`delivery way "at_once": what acts without the user begins a turn`}},
		{"a delivery way's field twice", func(d *Decl) {
			d.DeliveryWay(way(func(w *DeliveryWay) { w.Fields = []WayField{{Name: "content"}, {Name: "content"}} }))
		}, []string{`delivery way "at_once": a field without a lowercase name of its own: content`}},
		{"a capability that says all of it", func(d *Decl) {
			d.Pattern(pattern)
			d.Capability(capability(func(*Capability) {}), capability(func(c *Capability) { c.Name, c.Found, c.Since = "newer", FoundByVersion, "2.1.340" }),
				capability(func(c *Capability) {
					c.Name, c.Need, c.While, c.Lost, c.Instead = "asked", RequiredWhile, "m.key", "", ""
				}))
		}, nil},
		{"a capability's name", func(d *Decl) { d.Pattern(pattern); d.Capability(capability(func(c *Capability) { c.Name = "Login" })) },
			[]string{`capability "Login": not a lowercase name`}},
		{"a capability twice", func(d *Decl) {
			d.Pattern(pattern)
			d.Capability(capability(func(*Capability) {}), capability(func(*Capability) {}))
		},
			[]string{`capability "login" is declared by m and m`}},
		{"a capability that says nothing", func(d *Decl) { d.Capability(Capability{Name: "login"}) }, []string{
			`capability "login": what it is and what holds without it must be one sentence each, starting with a capital letter`,
			`capability "login": it does not say whose it is`, `capability "login": it does not say how it is found out`,
			`capability "login": it does not say whether it is required`}},
		{"a capability of a pattern that is none", func(d *Decl) { d.Capability(capability(func(*Capability) {})) },
			[]string{`capability "login": no pattern line`}},
		{"a capability by the version without one", func(d *Decl) {
			d.Pattern(pattern)
			d.Capability(capability(func(c *Capability) { c.Found = FoundByVersion }), capability(func(c *Capability) { c.Name, c.Since = "other", "2.1.340" }))
		}, []string{`capability "login": the first version that has it goes with one found out by the version, and with no other`,
			`capability "other": the first version that has it goes with one found out by the version, and with no other`}},
		{"a capability for a setting", func(d *Decl) {
			d.Pattern(pattern)
			d.Capability(capability(func(c *Capability) { c.Need, c.Lost, c.Instead = RequiredWhile, "", "" }), capability(func(c *Capability) { c.Name, c.While = "other", "m.key" }))
		}, []string{`capability "login": a settings key goes with one required while a setting needs it, and with no other`,
			`capability "other": a settings key goes with one required while a setting needs it, and with no other`}},
		{"a capability that varies", func(d *Decl) {
			d.Pattern(pattern)
			d.Capability(capability(func(c *Capability) { c.Varies = true }), capability(func(c *Capability) { c.Name, c.Found, c.ByFolders = "other", FoundByUse, true }),
				capability(func(c *Capability) { c.Name, c.Found, c.ByFolders, c.Varies = "good", FoundByUse, true, true }))
		}, []string{`capability "login": only what a use tells can vary, and what several folders tell does`,
			`capability "other": only what a use tells can vary, and what several folders tell does`}},
		{"what a user is told of a capability", func(d *Decl) {
			d.Pattern(pattern)
			d.Capability(capability(func(c *Capability) { c.Instead = "" }), capability(func(c *Capability) { c.Name, c.Lost = "other", "the login." }),
				capability(func(c *Capability) { c.Name, c.Need = "needed", Required }))
		}, []string{`capability "login": what the user is told where it is missing goes with an optional one, or with a required one that a trial finds, as parts of a sentence, and with no other`,
			`capability "other": what the user is told where it is missing goes with an optional one, or with a required one that a trial finds, as parts of a sentence, and with no other`,
			`capability "needed": what the user is told where it is missing goes with an optional one, or with a required one that a trial finds, as parts of a sentence, and with no other`}},
		{"a pattern that says nothing", func(d *Decl) { d.Pattern(Pattern{Name: "line", Texts: []string{""}}) }, []string{
			`pattern "line": what it is and what holds without it must be one sentence each, starting with a capital letter`,
			`pattern "line": the version or the day it was last seen is missing`, `pattern "line": an empty text`}},
		{"what the status says of a pattern", func(d *Decl) {
			told := func(name string, comes Comes, lost, instead string) Pattern {
				p := pattern
				p.Name, p.Comes, p.Lost, p.Instead = name, comes, lost, instead
				return p
			}
			d.Pattern(told("good", AtStart, "the line", "it is not told"), told("open", WhileOpen, "", ""), told("half", AtStart, "the line", ""),
				told("stop", WhileOpen, "the line", "it is not told."), told("rare", ByOccasion, "the line", "it is not told"))
		}, func() (out []string) {
			for _, name := range []string{"open", "half", "stop", "rare"} {
				out = append(out, `pattern "`+name+`": what the status says of it when it no longer comes goes with one that comes by itself, as parts of a sentence, and with no other`)
			}
			return out
		}()},
		{"a pattern twice", func(d *Decl) { d.Pattern(pattern, pattern) }, []string{`pattern "line" is declared by m and m`}},
		{"a format twice", func(d *Decl) { d.Format(format, format) }, []string{`format "database" is declared by m and m`}},
		{"a format's words", func(d *Decl) { d.Format(Format{Name: "database", Writes: 1, Reads: 1}) },
			[]string{`format "database": needs a lowercase name, what a person calls it and where it lies`}},
		{"a format's numbers", func(d *Decl) { d.Format(Format{Name: "spool", Label: "the signals", Where: "run/spool/"}) },
			[]string{`format "spool": it writes form 0 and reads up to 0`}},
		{"a format's steps", func(d *Decl) {
			f := format
			f.Writes, f.Reads = 3, 3
			d.Format(f)
		}, []string{`format "database": its steps must lead one by one to form 3, each with the oldest version`}},
		{"a converter without its step", func(d *Decl) { d.Converter(Converter{Format: "spool", From: 1, Converts: []string{"x"}, Run: run}) },
			[]string{`m: a converter of "spool" from form 1, which no format declares as a step`}},
		{"a converter of nothing", func(d *Decl) { d.Format(format); d.Converter(Converter{Format: "database", From: 1, Run: run}) },
			[]string{`m: a converter of "database" names nothing it converts`}},
	} {
		d := New("m")
		c.declare(d)
		if got := texts(Check(d)); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.what, got, c.want)
		}
	}
	if got := texts(Check(New("m"), New("m"))); !slices.Equal(got, []string{`module "m" is declared by m and m`}) {
		t.Errorf("a module twice: %q", got)
	}
}

// The problems come module by module, in each by the kind of declaration.
func TestCheckKeepsTheOrderOfItsProblems(t *testing.T) {
	bad := func(module string) *Decl {
		d := New(module)
		d.Limit(Limit{Name: "l"})
		d.Migration(Migration{Version: 2})
		d.Table("t")
		d.Command(Command{Name: "C", Kind: CommandInternal, JSON: shelf{}, Verbose: []string{"lamps"}})
		d.Tool(Tool{Name: "g_T", Op: "g_T", Alone: "it is a test", Description: "Do.", Group: "g"})
		d.Op(Op{Name: "g_T", Kind: Query})
		d.Code(testCode{"E"})
		d.Key(testKey{"K", Host})
		d.Format(Format{Name: "f"})
		return d
	}
	each := func(module string, twice bool) []string {
		var out []string
		add := func(what, name, shape string) {
			if twice {
				out = append(out, what+` "`+name+`" is declared by a and b`)
			}
			if shape != "" {
				out = append(out, what+` "`+name+`": not `+shape)
			}
		}
		add("settings key", "K", "a dotted lowercase name")
		add("event code", "E", "a lowercase name")
		add("operation", "g_T", "a lowercase name")
		add("tool", "g_T", "a lowercase name")
		add("command", "C", "lowercase words")
		out = append(out, `the JSON of nestbox C: there is no field "lamps" to give with --verbose`)
		add("table", "t", "")
		out = append(out, module+": migration versions must rise from 1 by one")
		add("limit", "l", "")
		add("format", "f", "")
		return out
	}
	formats := []string{`format "f": needs a lowercase name, what a person calls it and where it lies`, `format "f": it writes form 0 and reads up to 0`}
	want := slices.Concat(each("a", false), each("b", true), formats, formats)
	if got := texts(Check(bad("a"), bad("b"))); !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

func texts(errs []error) []string {
	var out []string
	for _, e := range errs {
		out = append(out, e.Error())
	}
	return out
}
