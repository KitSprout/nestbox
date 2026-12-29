package changes

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/core/confirm"
	"nestbox/internal/core/launchspec"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// reach is what a change of nestbox's settings does to the services: which start
// otherwise once it is made, and which of its settings do that. The launch specs and
// the services' settings files say so, built with the change and without it. No list
// of settings stands beside that, but for those that take effect at each service's
// next start and restart nothing: they are left out of the comparison.
type reach struct {
	all []launchspec.Reached
	by  map[string][]settings.Change // by the folder of the service, or the entry
	// runs are the services that run with what the change asks for already.
	runs []ipc.Service
}

// reach compares the settings without a change with those with it.
func (m *Module) reach(without, with *settings.Set) reach {
	var counts []settings.Change
	for _, c := range m.c.SettingsFiles().Registry().Diff(without, with) {
		switch {
		case c.Folder != "" && !(without.HasFolder(c.Folder) && with.HasFolder(c.Folder)):
			// The folder is added or removed, and so is its service.
		case c.Key != nil && c.Key.Effect() == decl.AtNextStart:
			if back, ok := m.put(with, c, c.Old); ok {
				with = back
			}
		default:
			counts = append(counts, c)
		}
	}
	services := m.c.Services()
	r := reach{by: map[string][]settings.Change{}}
	for _, x := range services.Reach(without, with)[0] {
		if x.Runs {
			r.runs = append(r.runs, x.Service)
		} else {
			r.all = append(r.all, x)
		}
	}
	if len(r.all) == 0 {
		return r
	}
	// A setting has a part in it when it alone does it, or when the change without it
	// does something else; one that cannot be taken apart counts.
	part := func(c settings.Change, has func(service string) bool) {
		for _, x := range r.all {
			if has(x.Service.Name) {
				r.by[x.Service.Name] = append(r.by[x.Service.Name], c)
			}
		}
	}
	if len(counts) == 1 {
		part(counts[0], func(string) bool { return true })
		return r
	}
	var alone, others []*settings.Set
	apart := make([]bool, len(counts))
	for i, c := range counts {
		a, okA := m.put(without, c, c.New)
		o, okO := m.put(with, c, c.Old)
		alone, others, apart[i] = append(alone, a), append(others, o), okA && okO
	}
	one, rest := services.Reach(without, alone...), services.Reach(with, others...)
	for i, c := range counts {
		part(c, func(service string) bool {
			is := func(x launchspec.Reached) bool { return x.Service.Name == service }
			return !apart[i] || slices.ContainsFunc(one[i], is) || slices.ContainsFunc(rest[i], is)
		})
	}
	return r
}

// put is set with one setting at another value; set itself and false where that does
// not read.
func (m *Module) put(set *settings.Set, c settings.Change, text string) (*settings.Set, bool) {
	raw := map[settings.File][]byte{}
	for _, f := range []settings.File{settings.HostFile, settings.FoldersFile, settings.RulesFile} {
		if raw[f] = set.Raw(f); raw[f] == nil {
			raw[f] = settings.NewFile(f)
		}
	}
	out, err := settings.SetText(raw[c.File], c.File, c.Folder, c.Path, text)
	if err != nil {
		return set, false
	}
	raw[c.File] = out
	if next, _ := m.copies.Read(raw); next != nil {
		return next, true
	}
	return set, false
}

// of are the services that one setting of the change has a part in.
func (r reach) of(file settings.File, folder, path string) reach {
	out := reach{by: r.by}
	for _, x := range r.all {
		if slices.ContainsFunc(r.by[x.Service.Name], func(c settings.Change) bool {
			return c.File == file && c.Folder == folder && c.Path == path
		}) {
			out.all = append(out.all, x)
		}
	}
	return out
}

// restarts are the services that restart for the change.
func (r reach) restarts() []string {
	return r.names(func(x launchspec.Reached) bool { return x.Restarts && x.Unsure == "" })
}

// unsure are those of which it cannot be told now whether they restart, and why.
func (r reach) unsure() (services []string, why string) {
	services = r.names(func(x launchspec.Reached) bool {
		if x.Restarts && x.Unsure != "" && why == "" {
			why = x.Unsure
		}
		return x.Restarts && x.Unsure != ""
	})
	return services, why
}

// later are those that take the change when they start next, for which nothing
// restarts them: of a disabled folder, or one that is held.
func (r reach) later() []string {
	return r.names(func(x launchspec.Reached) bool { return !x.Restarts })
}

func (r reach) names(which func(launchspec.Reached) bool) []string {
	var out []string
	for _, x := range r.all {
		if which(x) {
			out = append(out, x.Service.Name)
		}
	}
	return out
}

// list is "entry", "entry and web", "docs, entry and web": every one is named.
func list(names []string) string {
	if n := len(names); n > 1 {
		return strings.Join(names[:n-1], ", ") + " and " + names[n-1]
	}
	return strings.Join(names, "")
}

// timing says when a setting takes effect, with the services that restart for it.
func (r reach) timing(e decl.Effect, now bool) string {
	switch e {
	case decl.AtNextStart:
		return "at each service's next start; no restart is arranged"
	case decl.WhenIdle:
		return "when the folder is idle"
	}
	idle := func(names []string) string {
		if len(names) > 1 {
			return "by restarting " + list(names) + ", each when it is idle"
		}
		return "by restarting " + list(names) + " when it is idle"
	}
	var out []string
	switch names := r.restarts(); {
	case len(names) > 0 && now:
		out = append(out, "now: "+list(names)+" "+values.Plural(len(names), "restarts", "restart")+" at once")
	case len(names) > 0:
		out = append(out, idle(names))
	}
	if names, why := r.unsure(); len(names) > 0 {
		out = append(out, idle(names)+" if that changes how "+values.Plural(len(names), "it starts", "they start")+", which cannot be told now ("+why+")")
	}
	if names := r.later(); len(names) > 0 {
		out = append(out, "at the next start of "+list(names))
	}
	switch {
	case len(out) > 0:
		return strings.Join(out, ", and ")
	case e == decl.AtRestart:
		return "now; no service restarts for it"
	}
	return "now"
}

// when is timing as a cell of the list of several settings.
func (r reach) when(e decl.Effect) string {
	switch e {
	case decl.AtNextStart:
		return "when a service next starts"
	case decl.WhenIdle:
		return "when idle"
	}
	unsure, _ := r.unsure()
	switch restarts, later := r.restarts(), r.later(); {
	case len(restarts) > 0:
		return "restarts " + list(restarts) + " when idle"
	case len(unsure) > 0:
		return "may restart " + list(unsure) + " when idle"
	case len(later) > 0:
		return "at the next start of " + list(later)
	}
	return "now"
}

// timings are the rows that say when the settings of a hand edit take effect: one row
// where that is the same for all, else a row for each time with its settings.
func (r reach) timings(diff []settings.Change) []string {
	var order []string
	of := map[string][]string{}
	for _, c := range diff {
		if c.Folder != "" && (c.Path == "short" || c.Path == "path") {
			continue // they come and go with the folder
		}
		effect := decl.Now
		if c.Key != nil {
			effect = c.Key.Effect()
		}
		when := r.of(c.File, c.Folder, c.Path).timing(effect, false)
		if of[when] == nil {
			order = append(order, when)
		}
		of[when] = append(of[when], stored.SettingOf(c.Path, c.Folder))
	}
	switch len(order) {
	case 0:
		return []string{"Applies now."}
	case 1:
		return []string{"Applies " + order[0] + "."}
	}
	rows := make([]string, len(order))
	for i, when := range order {
		rows[i] = "Applies " + when + ": " + strings.Join(of[when], ", ")
	}
	return rows
}

// effects arranges what applied settings need: each service that they have start
// otherwise restarts when its folder is idle, or at once, with the fall-back to the
// settings that did it watched. The others apply as their modules read them. known is
// false where no settings were in force before: then every service is looked at once
// it is idle, and restarts if it starts otherwise.
func (m *Module) effects(before *settings.Set, known bool, changeID string, now bool) {
	r := m.reach(before, m.c.Settings())
	if !known {
		for _, f := range m.c.Facts().Folders() {
			enabled, _ := m.c.Facts().Enabled(f)
			if enabled && !slices.ContainsFunc(r.all, func(x launchspec.Reached) bool { return x.Service.Name == f }) {
				r.all = append(r.all, launchspec.Reached{Service: ipc.Folder(f), Enabled: true})
			}
		}
	}
	for _, x := range r.all {
		if !x.Enabled {
			continue // it takes them when it is enabled
		}
		previous := map[string]string{}
		for _, c := range r.by[x.Service.Name] {
			if c.Key != nil {
				previous[c.Key.Name()] = c.Old
			}
		}
		for _, wt := range m.c.Services().Waits(x.Service) {
			// The action replaces one still waiting, whose options never ran:
			// the values before that one are the ones that worked.
			if applyWaits(wt) {
				var waiting stored.Applied
				_ = json.Unmarshal(wt.Data, &waiting)
				maps.Copy(previous, waiting.Previous)
			}
		}
		data, _ := json.Marshal(stored.Applied{Change: changeID, Previous: previous})
		m.c.Services().WhenIdle(x.Service, whenidle.Action{Kind: whenidle.Apply, Name: stored.CallbackApplied, Reason: restartApply, Data: data, Now: now, OnPurpose: true})
	}
	for _, of := range r.runs { // undone before the service restarted for it
		m.c.Services().CancelWait(of, whenidle.Apply, stored.CallbackApplied)
	}
}

func applyWaits(wt whenidle.Wait) bool {
	return wt.Kind == whenidle.Apply && wt.Module == Name && wt.Name == stored.CallbackApplied
}

// restartApply is the restart reason of start options, their fall-back
// included.
const restartApply = "apply"

// setBy are the applied changes whose values of the settings, the keys of previous, the
// folder's service has now: the ones that go with a fall-back.
func (m *Module) setBy(folder string, previous map[string]string) []string {
	recs, _ := m.c.Changes().Records()
	slices.SortFunc(recs, func(a, b confirm.Record) int { return b.AppliedAt.Compare(a.AppliedAt) })
	set, seen := m.c.Settings(), map[string]bool{}
	var out []string
	for _, r := range recs {
		if r.State != confirm.Applied {
			continue
		}
		for _, kc := range m.keysOfRecord(r) {
			if _, back := previous[kc.Name]; !back || kc.Folder != "" && kc.Folder != folder || seen[kc.Name] {
				continue
			}
			seen[kc.Name] = true
			k, ok := values.KeyNamed(m.c, kc.Name)
			if !ok {
				continue
			}
			own := ""
			if placed, is := k.(settings.Placed); is {
				own = placed.Own(set, kc.Folder)
			}
			if (kc.New == own || kc.New == values.Text(k, set, kc.Folder)) && !slices.Contains(out, r.ID) {
				out = append(out, r.ID)
			}
		}
	}
	return out
}

// keysOfRecord are the settings that a recorded change set.
func (m *Module) keysOfRecord(r confirm.Record) []stored.KeyChange {
	switch r.Kind {
	case KindSetting:
		var sc stored.Setting
		_ = json.Unmarshal([]byte(r.Content), &sc)
		if t, err := m.resolve(sc); err == nil {
			return []stored.KeyChange{{Folder: t.folder, Path: t.path, Name: t.key.Name(), Old: r.Old, New: r.New}}
		}
	case KindDirectEdit, KindMany:
		var d stored.DirectDetails
		_ = json.Unmarshal([]byte(r.Details), &d)
		return d.Keys
	}
	return nil
}

// restartText says which services restart, as a sentence; "" for none.
func restartText(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0] + " restarts when it is idle."
	}
	return fmt.Sprintf("%s restart when they are idle.", list(names))
}
