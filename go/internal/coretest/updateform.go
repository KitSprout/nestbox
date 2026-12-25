package coretest

import (
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
)

// PartOfUpdate holds the state a module gives in the answer to update, under
// its key, to its documented form: the same members in both, since one that is
// given and not documented would be left out of nestbox update --json.
func (h *Harness) PartOfUpdate(key string, form any) {
	h.T.Helper()
	f, err := decl.Command{JSON: form, JSONLines: true}.Form()
	if err != nil {
		h.T.Fatal(err)
	}
	var u struct {
		Parts []struct {
			Key   string         `json:"key"`
			State map[string]any `json:"state"`
		} `json:"parts"`
	}
	h.Decode(h.Call(Terminal(), false, coredecl.OpUpdate, nil), &u)
	for _, p := range u.Parts {
		if p.Key != key {
			continue
		}
		for _, x := range f.Fields {
			if _, ok := p.State[x.From]; !ok {
				h.T.Errorf("%s is documented and not given", x.From)
			}
			delete(p.State, x.From)
		}
		for name := range p.State {
			h.T.Errorf("%s is given and not documented", name)
		}
		return
	}
	h.T.Errorf("update has no part %s", key)
}
