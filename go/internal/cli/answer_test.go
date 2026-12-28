package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// boxesForm is a documented list with every sort of field the command line
// lays out.
type boxesForm struct {
	ObservedAt string    `json:"observed_at" doc:"when" is:"time"`
	Recording  recording `json:"recording" doc:"the record"`
	Boxes      []box     `json:"boxes" as:"rows" doc:"the boxes"`
}

type recording struct {
	On   bool   `json:"on" doc:"whether it is kept"`
	Kept string `json:"kept" doc:"how long; null when never deleted" is:"text or null" words:"off="`
}

type box struct {
	Short  string   `json:"short" as:"folder" doc:"its name"`
	Doing  string   `json:"doing" doc:"what it does" words:"turn=working"`
	Ends   span     `json:"ends" doc:"when it ends"`
	Reason string   `json:"reason,omitempty" doc:"why"`
	Tags   []string `json:"tags,omitempty" doc:"words"`
	Size   int      `json:"size,omitempty" doc:"a size"`
	Inside *inside  `json:"inside" doc:"what it holds"`
	Line   string   `json:"line" doc:"-"`
}

type span struct {
	Earlier string `json:"earlier" doc:"the earliest" is:"time" unread:"unknown"`
	Later   string `json:"later" doc:"the latest" is:"time" unread:"unknown"`
}

type inside struct {
	Used   int     `json:"used" doc:"in use"`
	Source string  `json:"source" doc:"what told it"`
	Last   *string `json:"last" doc:"the last"`
}

const boxesReply = `{"schema":1,"host":"studio","observed_at":"2026-12-01T09:00:00Z","recording":{"on":true,"kept":"off"},"boxes":[` +
	`{"short":"web","doing":"turn","ends":{"earlier":"unknown","later":"2026-12-31T09:00:00Z"},"inside":{"used":3,"source":"unknown","last":"x"},"line":"web works"},` +
	`{"short":"docs","doing":"idle","ends":{"earlier":"2026-12-30T09:00:00Z","later":"2026-12-31T09:00:00Z"},"reason":"gone","tags":["a"],"size":2,"inside":null,"line":"docs"}]}`

func boxesDecls() []*decl.Decl {
	d := decl.New("boxes")
	d.Op(decl.Op{Name: "boxes", Kind: decl.Query, Args: struct{}{}, Reply: boxesForm{}})
	d.Command(decl.Command{Name: "boxes", Synopsis: "nestbox boxes", Kind: decl.CommandQuery, Op: "boxes", Group: "b", Help: "List the boxes.",
		Examples: []decl.Example{{Line: "nestbox boxes", Doc: "List them."}},
		JSON:     boxesForm{}, Schema: 2, Verbose: []string{"rows.inside.source", "rows.inside.last", "rows.tags"},
		List: &decl.List{Rows: "boxes", Limit: 30, Columns: []decl.Column{{Head: "BOX", Field: "folder"}, {Head: "SAYS", Field: "doing"}}}})
	return []*decl.Decl{d}
}

type fixedClient string

func (c fixedClient) Call(api.Request) (api.Response, error) {
	return api.Response{OK: true, Host: "studio", Data: json.RawMessage(c)}, nil
}

func runBoxes(t *testing.T, args ...string) result {
	t.Helper()
	return runWith(t, fixedClient(boxesReply), boxesDecls(), false, nil, nil, append([]string{"boxes"}, args...)...)
}

func TestADocumentedAnswerIsLaidOutAsItsFormSays(t *testing.T) {
	t.Parallel()
	const head = `{"schema":2,"host":"studio","total":2,"truncated":false,"not_read":[],"observed_at":"2026-12-01T09:00:00Z","recording":{"on":true,"kept":null},"rows":[`
	for args, want := range map[string]string{
		"--json": head +
			`{"folder":"web","doing":"working","ends":{"earlier":null,"later":"2026-12-31T09:00:00Z","not_read":["earlier"]},"reason":null,"size":0,"inside":{"used":3}},` +
			`{"folder":"docs","doing":"idle","ends":{"earlier":"2026-12-30T09:00:00Z","later":"2026-12-31T09:00:00Z","not_read":[]},"reason":"gone","size":2,"inside":null}]}`,
		"--json --verbose": head +
			`{"folder":"web","doing":"working","ends":{"earlier":null,"later":"2026-12-31T09:00:00Z","not_read":["earlier"]},"reason":null,"tags":[],"size":0,"inside":{"used":3,"source":"unknown","last":"x"}},` +
			`{"folder":"docs","doing":"idle","ends":{"earlier":"2026-12-30T09:00:00Z","later":"2026-12-31T09:00:00Z","not_read":[]},"reason":"gone","tags":["a"],"size":2,"inside":null}]}`,
	} {
		if res := runBoxes(t, strings.Fields(args)...); res.code != 0 || res.err != "" || strings.TrimSpace(res.out) != want {
			t.Errorf("%s: exit %d %s\n%s\nwant\n%s", args, res.code, res.err, res.out, want)
		}
	}
}

func TestTheTextOfADocumentedAnswerIsLaidOutFromTheAnswer(t *testing.T) {
	t.Parallel()
	if res := runBoxes(t); res.code != 0 || !strings.Contains(res.out, "web  working") {
		t.Errorf("%+v", res)
	}
}

func TestFieldsArePathsOfTheAnswerOrOfARowAndSomeAlwaysStay(t *testing.T) {
	t.Parallel()
	const head = `{"schema":2,"host":"studio","total":2,"truncated":false,"not_read":[],`
	for fields, want := range map[string]string{
		"folder":                    head + `"rows":[{"folder":"web"},{"folder":"docs"}]}`,
		"rows.folder,inside.last":   head + `"rows":[{"folder":"web","inside":{"last":"x"}},{"folder":"docs","inside":null}]}`,
		"inside":                    head + `"rows":[{"inside":{"used":3}},{"inside":null}]}`,
		"rows[].tags":               head + `"rows":[{"tags":[]},{"tags":["a"]}]}`,
		"ends.earlier,recording.on": head + `"recording":{"on":true},"rows":[{"ends":{"earlier":null,"not_read":["earlier"]}},{"ends":{"earlier":"2026-12-30T09:00:00Z","not_read":[]}}]}`,
		// What was not read is named for the fields that are there.
		"ends.later":                 head + `"rows":[{"ends":{"later":"2026-12-31T09:00:00Z","not_read":[]}},{"ends":{"later":"2026-12-31T09:00:00Z","not_read":[]}}]}`,
		"schema,recording":           head + `"recording":{"on":true,"kept":null}}`,
		"inside.source --verbose":    head + `"rows":[{"inside":{"source":"unknown"}},{"inside":null}]}`,
		"rows.inside.used,not_there": "",
	} {
		args := append([]string{"--json", "--fields"}, strings.Fields(fields)...)
		res := runBoxes(t, args...)
		if want != "" && (res.code != 0 || strings.TrimSpace(res.out) != want) {
			t.Errorf("%s: exit %d\n%s\nwant\n%s", fields, res.code, res.out, want)
		}
		if want == "" && (res.code != api.ExitUsage || !strings.Contains(res.out, `no \"not_there\"; its fields are folder, doing, ends, ends.earlier`) ||
			!strings.Contains(res.out, "schema, host") || !strings.Contains(res.out, `"code":"bad_arguments"`)) {
			t.Errorf("%s: %+v", fields, res)
		}
	}
}

func TestVerboseGoesWithJSONAndHelpNamesItWhereItAddsAField(t *testing.T) {
	t.Parallel()
	if res := runBoxes(t, "--verbose"); res.code != api.ExitUsage || !strings.Contains(res.err, "--verbose goes with --json") {
		t.Errorf("%+v", res)
	}
	if res := runBoxes(t, "--help"); !strings.Contains(res.out, "--verbose") {
		t.Errorf("%s", res.out)
	}
	// Without a documented form there is no level to ask for.
	if res, _ := runList(t, 1, false, "things", "--json", "--verbose"); res.code != api.ExitUsage {
		t.Errorf("%+v", res)
	}
}
