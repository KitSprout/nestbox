package coretest

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
)

// SampleContent is the content of the sample module's change kind: one
// value of one named target, applied at once or after a confirmation.
type SampleContent struct {
	Target string `json:"target" doc:"what is changed"`
	Value  string `json:"value" doc:"its new value"`
	Now    bool   `json:"now,omitempty" doc:"without a confirmation"`
}

// SampleArgs are the arguments of the sample module's operations.
type SampleArgs struct {
	Target string `json:"target"`
	Value  string `json:"value"`
	Now    bool   `json:"now"`
	Yes    bool   `json:"yes"`
}

// Sample is a feature module standing in for a real one in front-end tests:
// a change kind that keeps values in memory (the value "forbidden" is refused
// for its content, "broken" fails once while applying), an operation that
// proposes it, a query that reads the values, the commands of them, and the
// update command's --mode as such a change.
type Sample struct {
	mu     sync.Mutex
	values map[string]string
	broken bool
}

// NewSample returns the module with no values.
func NewSample() *Sample { return &Sample{values: map[string]string{}} }

// Values copies the values applied so far.
func (s *Sample) Values() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for k, v := range s.values {
		out[k] = v
	}
	return out
}

func (s *Sample) Name() string { return "sample" }

func (s *Sample) Declare(d *decl.Decl) {
	d.ChangeKind(decl.ChangeKind{Name: "sample", Content: SampleContent{}, Session: true, Doc: "Sets a value of the sample module.", Undone: "the value before"})
	d.Op(decl.Op{Name: "sample_set", Kind: decl.Change, Args: SampleArgs{}, Reply: change.Proposed{},
		Doc: "Propose a value of the sample module."},
		decl.Op{Name: "sample_get", Kind: decl.Query, Args: SampleArgs{}, Reply: map[string]string{},
			Doc: "Read the values of the sample module."})
	d.Command(
		decl.Command{Name: "sample set", Examples: []decl.Example{{Line: "nestbox sample set one 1", Doc: "Set a value."}}, Synopsis: "nestbox sample set <target> <value> [--now] [--yes]",
			Kind: decl.CommandChange, JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Op: "sample_set", Group: "sample", Help: "Set one value of the sample module.",
			Flags: []decl.Flag{{Name: "now", Doc: "apply without a confirmation"}, {Name: "yes", Doc: "apply without the question"}}},
		decl.Command{Name: "sample show", Examples: []decl.Example{{Line: "nestbox sample show", Doc: "Show the values."}}, Synopsis: "nestbox sample show [<target>]", Kind: decl.CommandQuery,
			Op: "sample_get", Group: "sample", Help: "Show the values of the sample module.",
			Render: func(reply json.RawMessage, out decl.Out) error {
				var m map[string]string
				if err := json.Unmarshal(reply, &m); err != nil {
					return err
				}
				keys := make([]string, 0, len(m))
				for k := range m {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					out.Line(0, 2, fmt.Sprintf("%s = %s", k, m[k]))
				}
				return nil
			}},
		decl.Command{Name: "sample hello", Examples: []decl.Example{{Line: "nestbox sample hello", Doc: "Print the greeting."}}, Synopsis: "nestbox sample hello", Kind: decl.CommandQuery,
			Group: "sample", Help: "Print a greeting; needs no warden.",
			Render: func(_ json.RawMessage, out decl.Out) error {
				out.Line(0, 2, "hello from the sample module")
				return nil
			}})
}

func (s *Sample) Start(c core.Core) error {
	c.Changes().Register(change.Kind{Name: "sample",
		Plan: func(r change.PlanRequest) (change.Plan, error) {
			var sc SampleContent
			if err := json.Unmarshal(r.Content, &sc); err != nil {
				return change.Plan{}, err
			}
			if sc.Value == "forbidden" {
				return change.Plan{}, change.Refuse("sample_forbidden", "The sample module does not take that value.")
			}
			s.mu.Lock()
			old := s.values[sc.Target]
			s.mu.Unlock()
			return change.Plan{Target: "sample " + sc.Target, What: "value " + sc.Value, Timing: "now",
				Targets: []confirm.Target{{File: "sample:" + sc.Target}}, NeedsConfirm: !sc.Now, Old: old, New: sc.Value}, nil
		},
		Apply: func(a *change.Applying) {
			var sc SampleContent
			_ = json.Unmarshal([]byte(a.Change.Content), &sc)
			s.mu.Lock()
			defer s.mu.Unlock()
			if sc.Value == "broken" && !s.broken {
				s.broken = true
				a.Fail(fmt.Errorf("the sample file is locked"))
				return
			}
			s.values[sc.Target] = sc.Value
			a.Done()
		},
		Revert: func(r confirm.Record) (json.RawMessage, error) {
			return json.Marshal(SampleContent{Target: r.Target[len("sample "):], Value: r.Old})
		},
	})
	c.Handle("sample_set", func(call *core.Call) {
		var a SampleArgs
		if err := call.Args(&a); err != nil {
			call.FailErr(err)
			return
		}
		content, _ := json.Marshal(SampleContent{Target: a.Target, Value: a.Value, Now: a.Now})
		p, err := c.Changes().Propose(change.Proposal{Kind: "sample", Content: content, Caller: call.Caller, TTY: call.TTY, Yes: a.Yes})
		if err != nil {
			call.FailErr(err)
			return
		}
		call.Reply(p)
	})
	c.Handle("sample_get", func(call *core.Call) {
		var a SampleArgs
		_ = call.Args(&a)
		out := s.Values()
		if a.Target != "" {
			one := map[string]string{}
			if v, ok := out[a.Target]; ok {
				one[a.Target] = v
			}
			out = one
		}
		call.Reply(out)
	})
	return nil
}
