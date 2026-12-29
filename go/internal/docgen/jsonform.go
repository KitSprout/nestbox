package docgen

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/decl"
)

// jsonIntro says what another program may rely on.
const jsonIntro = "What another program reads from nestbox: the JSON of the queries, of the changes and of some actions, `nestbox <command> --json`. A query needs no " +
	"terminal, changes nothing and, but for `usage`, which asks Claude Code, answers from what nestbox holds. " +
	"It runs as the user nestbox runs as, on the same host. The file `run/status.json` in the data location is the answer of " +
	"`nestbox status --json --verbose`, written anew every 30 seconds.\n\n" +
	"- **What stays.** Every answer listed here is an object with `schema`, the version of its form (`logs` gives one object a line, with `v`). While that number stays the same, a " +
	"field listed here keeps its name, type and meaning, and fields are only added: ignore one you do not know. A number you do not know is an error to show, not an empty answer. A field " +
	"that is not listed here, and the JSON of a command that is not, may change.\n" +
	"- **Which fields.** An answer holds the fields given by default; `--verbose` adds the others and changes none. An item asked for by its id is whole. " +
	"`--fields` picks fields of either kind by their paths, such as `nestbox status --json --fields folders.folder,folders.state`; in a list, `state` stands for `rows.state`. A name the answer does not have is an error that lists those it has. " +
	"`schema`, `host`, `not_read`, `total` and `truncated` always stay. A program does best to name what it reads: the answer is small, and does not depend on what the default holds.\n" +
	"- **Lists.** An answer that is one list has it in `rows`. One that keeps growing is cut: `total` counts the rows that match, and `--limit 0` gives all.\n" +
	"- **None.** \"or null\": the field is there with no value, or its value could not be read. A list without items is `[]`; one that could not be read is null.\n" +
	"- **Not read.** A value that could not be read is null, and `not_read` in the same object names it, of the fields the answer holds; it is `[]` when all were read. A state that could not be read is `unknown`, and is named the same way.\n" +
	"- **Absent.** Only a field marked \"may be absent\" is left out when it has no value.\n" +
	"- **Words.** A state, reason or code can get new values; treat one you do not know as unknown. The sentences are for " +
	"people and may be worded anew.\n" +
	"- **Names.** `folder` is a folder's short name; a time ends in `_at`, in RFC 3339, such as `2026-12-31T09:30:00Z`; a span is `since` and `until`; a measure has its unit. A duration is written with its units, such as `10m`, `2160h` or `90d`.\n" +
	"- **Failure.** The exit code is not 0, and standard output holds an object with `error` alone: its `code`, `message` and `exit`. A change or an action that succeeded answers with `message`, the line a person reads, beside its own fields. " +
	"An `update run` that was cancelled, or that failed after it had begun to prepare a nestbox that needs all services stopped, has its whole answer instead, with `outcome` and `code` under `nestbox`. " +
	"`extensions check` always answers with `schema`, `name`, `version`, `ok`, `problems`, `warnings` and `skipped`, and ends with exit code 1 when `ok` is false. " +
	"Exit code 4: nestbox is not running, not installed, did not answer, or is being updated. Exit code 2: the command line is not one this version takes, as an earlier one that has no `--verbose`.\n\n" +
	"A field of an object inside another is written with a dot, and `[]` stands for each row of a list. `logs`, `version`, `report`, `report send` and `api send` answer in a form of their own: an empty text there is `\"\"`. " +
	"`logs` and `report send` refuse `--verbose`; the others have nothing more to give with it."

// jsonForms documents the JSON of every command that declares its form. A
// field without a doc tag is an error, so none is left out by oversight.
func jsonForms(decls []*decl.Decl) (string, error) {
	b := head("JSON for other programs", jsonIntro)
	same := map[string]string{} // the command whose answer has a form first
	for _, g := range commandGroups(decls) {
		for _, c := range g.commands {
			if c.JSON == nil {
				continue
			}
			fields, err := fieldsOf(c)
			if err != nil {
				return "", err
			}
			rows := make([][]string, len(fields))
			for i, x := range fields {
				given := "by default"
				if x.verbose {
					given = "`--verbose`"
				}
				rows[i] = []string{mono(x.path), x.kind, given, cell(prose(x.doc))}
			}
			fmt.Fprintf(b, "## `nestbox %s --json`\n\n%s\n\n", c.Name, prose(firstSentence(c.Help)))
			if c.JSONNote != "" {
				fmt.Fprintf(b, "%s\n\n", prose(c.JSONNote))
			}
			form := fmt.Sprintf("%T %d %q", c.JSON, c.Schema, c.Verbose)
			if first := same[form]; first != "" {
				fmt.Fprintf(b, "The fields are those of `nestbox %s --json`.\n\n", first)
				continue
			}
			same[form] = c.Name
			table(b, []string{"Field", "Type", "Given", "Meaning"}, rows)
		}
	}
	return strings.TrimRight(b.String(), "\n") + "\n", nil
}

func firstSentence(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, ".;"); i >= 0 {
		s = s[:i]
	}
	return s + "."
}

// field is one documented field: its path, its type in words and whether it
// comes only with --verbose.
type field struct {
	path, kind, doc string
	verbose         bool
}

// fieldsOf are the fields of a command's form, each object's after it.
func fieldsOf(c decl.Command) (out []field, err error) {
	f, err := c.Form()
	if err != nil {
		return nil, err
	}
	var add func(before string, fields []decl.FormField)
	add = func(before string, fields []decl.FormField) {
		for _, x := range fields {
			out = append(out, field{before + x.Name, x.Kind, x.Doc, x.Verbose})
			under := before + x.Name
			if x.List {
				under += "[]"
			}
			add(under+".", x.Fields)
		}
	}
	add("", f.Fields)
	return out, nil
}

// CheckJSON says where an answer of the command, or one line of it when it
// prints an object a line, is not as the document says: a field of the level
// asked for that is missing or of another type, and one of --verbose that
// came without it. nil when all is as documented.
func CheckJSON(c decl.Command, answer []byte, verbose bool) error {
	fields, err := fieldsOf(c)
	if err != nil {
		return err
	}
	var v any
	if err := json.Unmarshal(answer, &v); err != nil {
		return err
	}
	var wrong []string
	for _, x := range fields {
		path := strings.Split(x.path, ".")
		if x.verbose && !verbose {
			if holdsField(v, path) {
				wrong = append(wrong, x.path+": given without --verbose")
			}
			continue
		}
		if w := wrongAt(v, path, x.kind); w != "" {
			wrong = append(wrong, x.path+": "+w)
		}
	}
	if len(wrong) > 0 {
		return fmt.Errorf("nestbox %s --json: %s", c.Name, strings.Join(wrong, "; "))
	}
	return nil
}

// holdsField says whether the path names a field that is there.
func holdsField(v any, path []string) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	name, rows := strings.CutSuffix(path[0], "[]")
	x, given := m[name]
	if len(path) == 1 {
		return given
	}
	if !rows {
		return holdsField(x, path[1:])
	}
	list, _ := x.([]any)
	return slices.ContainsFunc(list, func(row any) bool { return holdsField(row, path[1:]) })
}

// wrongAt looks at the field the path names within v, in each row of a list
// on the way; a part that is null or absent holds nothing to look at, and is
// judged as a field of its own.
func wrongAt(v any, path []string, kind string) string {
	m, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	name, rows := strings.CutSuffix(path[0], "[]")
	x, given := m[name]
	if len(path) > 1 {
		if !rows {
			return wrongAt(x, path[1:], kind)
		}
		list, _ := x.([]any)
		for _, row := range list {
			if w := wrongAt(row, path[1:], kind); w != "" {
				return w
			}
		}
		return ""
	}
	if !given {
		if strings.HasSuffix(kind, ", may be absent") {
			return ""
		}
		return "missing"
	}
	if !holds(x, strings.TrimSuffix(kind, ", may be absent")) {
		return fmt.Sprintf("%v is not %q", x, kind)
	}
	return ""
}

// holds says whether a value is of the type the document gives in words.
func holds(v any, kind string) bool {
	if k, ok := strings.CutSuffix(kind, " or null"); ok {
		return v == nil || holds(v, k)
	}
	s, isText := v.(string)
	switch {
	case kind == "any":
		return true
	case kind == "time or empty" && s == "" && isText, kind == "time or unknown" && s == "unknown":
		return true
	case kind == "text or empty":
		return isText
	case strings.HasPrefix(kind, "time"):
		_, err := time.Parse(time.RFC3339, s)
		return isText && err == nil
	case kind == "text":
		return isText
	case kind == "number":
		_, ok := v.(float64)
		return ok
	case kind == "true or false":
		_, ok := v.(bool)
		return ok
	case strings.HasPrefix(kind, "list"):
		list, ok := v.([]any)
		of, typed := strings.CutPrefix(kind, "list of ")
		return ok && (!typed || !slices.ContainsFunc(list, func(x any) bool { return !holds(x, of) }))
	}
	_, ok := v.(map[string]any)
	return ok
}
