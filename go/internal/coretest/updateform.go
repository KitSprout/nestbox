package coretest

import (
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
)

// PartOfUpdate holds the state a module gives in the answer to update, under
// its key, to the documented form of nestbox update --json: the same members
// in both, since one that is given and not documented would be left out.
func (h *Harness) PartOfUpdate(key string) {
	h.T.Helper()
	c, _ := decl.CommandNamed(core.Decls(), "update")
	f, err := c.Form()
	if err != nil {
		h.T.Fatal(err)
	}
	var documented []decl.FormField
	for _, x := range f.Fields {
		if x.From == key {
			documented = x.Fields
		}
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
		for _, x := range documented {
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
