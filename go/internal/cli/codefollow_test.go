package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/cli/console"
	"nestbox/internal/decl"
)

// scripted answers each operation with a fixed reply and keeps the requests.
type scripted struct {
	replies map[string]any
	reqs    []api.Request
}

func (s *scripted) Call(req api.Request) (api.Response, error) {
	s.reqs = append(s.reqs, req)
	return api.Reply(s.replies[req.Op])
}

func codeDecls() []*decl.Decl {
	d := decl.New("m")
	d.Op(decl.Op{Name: "begin", Kind: decl.Action, Args: struct{}{}, Reply: map[string]string{}},
		decl.Op{Name: "finish", Kind: decl.Action, Args: codeArgs{}, Reply: map[string]string{}})
	d.Command(decl.Command{Name: "thing renew", Synopsis: "nestbox thing renew", Kind: decl.CommandAction, Op: "begin",
		Examples: []decl.Example{{Line: "nestbox thing renew", Doc: "Show it."}},
		Render: func(reply json.RawMessage, out decl.Out) error {
			var m map[string]any
			_ = json.Unmarshal(reply, &m)
			out.Line(0, 0, "said: "+m["text"].(string))
			return nil
		}})
	return []*decl.Decl{d}
}

func TestAnActionWaitingForACodeAsksForItAndSendsItOn(t *testing.T) {
	t.Parallel()
	cl := &scripted{replies: map[string]any{
		"begin":  map[string]string{"text": "open the URL", "code_op": "finish"},
		"finish": map[string]string{"text": "done"}}}
	var out, errb bytes.Buffer
	code := Run(console.Env{Decls: codeDecls(), Client: cl, Stdin: strings.NewReader("abc-123\n"), Stdout: &out, Stderr: &errb,
		Terminal: true}, []string{"thing", "renew"})
	if code != api.ExitOK || !strings.Contains(out.String(), "said: open the URL") || !strings.Contains(out.String(), "said: done") {
		t.Fatalf("exit %d out %q err %q", code, out.String(), errb.String())
	}
	if len(cl.reqs) != 2 || cl.reqs[1].Op != "finish" || !strings.Contains(string(cl.reqs[1].Args), `"abc-123"`) {
		t.Fatalf("requests %+v", cl.reqs)
	}
	if strings.Count(out.String()+errb.String(), "abc-123") != 0 {
		t.Fatal("the code was printed")
	}
}

func TestNoCodeTypedSendsNothing(t *testing.T) {
	t.Parallel()
	cl := &scripted{replies: map[string]any{"begin": map[string]string{"text": "open", "code_op": "finish"}}}
	var out, errb bytes.Buffer
	code := Run(console.Env{Decls: codeDecls(), Client: cl, Stdin: strings.NewReader("\n"), Stdout: &out, Stderr: &errb,
		Terminal: true}, []string{"thing", "renew"})
	if code == api.ExitOK || len(cl.reqs) != 1 {
		t.Fatalf("exit %d requests %+v", code, cl.reqs)
	}
}

func TestNoCodeTypedEndsTheWaitWhenTheReplyNamesHowToEndIt(t *testing.T) {
	t.Parallel()
	cl := &scripted{replies: map[string]any{"begin": map[string]string{"text": "open", "code_op": "finish", "cancel_op": "stop"}}}
	var out, errb bytes.Buffer
	code := Run(console.Env{Decls: codeDecls(), Client: cl, Stdin: strings.NewReader("\n"), Stdout: &out, Stderr: &errb,
		Terminal: true}, []string{"thing", "renew"})
	if code == api.ExitOK || len(cl.reqs) != 2 || cl.reqs[1].Op != "stop" {
		t.Fatalf("exit %d requests %+v", code, cl.reqs)
	}
}
