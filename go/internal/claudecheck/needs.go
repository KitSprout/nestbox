package claudecheck

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/logx"
)

// Need is one thing that a Claude Code version has to have so that the services
// can start as the settings say.
type Need struct {
	Capability string
	// Item is what is needed of a capability that is a list: a start option, a
	// permission mode.
	Item string
	// Key is the setting that needs it, "" for nestbox itself, and Folder the
	// folder whose value of it does, "" where the key says it.
	Key, Folder string
}

// What names what is needed, as a text says it.
func (n Need) What() string {
	switch n.Capability {
	case "start_options":
		return "the start option " + n.Item
	case "permission_mode":
		return "the permission mode " + n.Item
	case "keep_environment":
		return "the start option " + claudetext.KeepEnvironment
	case "login_state":
		return "an answer that says whether anyone is logged in"
	}
	return n.Capability
}

// By names what needs it.
func (n Need) By() string {
	switch {
	case n.Key == "":
		return "nestbox"
	case n.Folder == "":
		return n.Key
	}
	return n.Key + " of " + n.Folder
}

// Always are the needs that no setting makes.
func Always() []Need {
	out := []Need{{Capability: "login_state"}}
	for _, o := range ServiceOptions {
		out = append(out, Need{Capability: "start_options", Item: o})
	}
	return out
}

// Lacking are those of needs that a version surely does not meet, by what was
// found out of it. What nobody could tell counts as there.
func Lacking(needs []Need, of func(capability string) Finding) []Need {
	return slices.DeleteFunc(slices.Clone(needs), func(n Need) bool {
		f := of(n.Capability)
		if n.Item != "" {
			return f.By == "" || f.Result == Unknown || slices.Contains(f.Detail, n.Item)
		}
		return f.Result != No
	})
}

// In gives Lacking what a check found.
func In(found []Finding) func(string) Finding {
	return func(name string) Finding {
		if i := slices.IndexFunc(found, func(f Finding) bool { return f.Capability == name }); i >= 0 {
			return found[i]
		}
		return Finding{Capability: name, Result: Unknown}
	}
}

// Lacks says in words what is lacking, "it lacks the start option --x, which
// folder.service.extra_flags of web needs", and counts what it does not name.
func Lacks(lacking []Need) string {
	each := Each(lacking)
	if len(each) == 0 {
		return ""
	}
	out := "it lacks " + each[0].What + ", which " + each[0].By + " needs"
	if len(each) > 1 {
		out += fmt.Sprintf(" (and %d more that the settings need)", len(each)-1)
	}
	return out
}

// by is what needs n, and how many others need the same.
func by(n Need, others int) string {
	if others > 0 {
		return fmt.Sprintf("%s (and %d more)", n.By(), others)
	}
	return n.By()
}

// Lack is one thing that a version lacks, for all that need it.
type Lack struct{ Capability, Key, What, By string }

// Each lists what is lacking, each thing once.
func Each(lacking []Need) []Lack {
	var out []Lack
	for i, n := range lacking {
		same := func(x Need) bool { return x.What() == n.What() }
		if slices.ContainsFunc(lacking[:i], same) {
			continue
		}
		others := 0
		for _, x := range lacking[i+1:] {
			if same(x) {
				others++
			}
		}
		out = append(out, Lack{Capability: n.Capability, Key: n.Key, What: n.What(), By: by(n, others)})
	}
	return out
}

// Examine verifies a version (Verify) and finds out which of the capabilities it
// has without which it could not be used, with no command that the verification
// did not run. One that nothing could tell is an error, which is no verdict.
func Examine(ctx context.Context, p Program, exe string, want claudecli.Version, log *logx.Logger) ([]Finding, error) {
	p = Once(p)
	if err := Verify(ctx, p, want, log); err != nil {
		return nil, err
	}
	found, err := Find(ctx, p, exe, want, Needed())
	if err != nil {
		return nil, err
	}
	for _, f := range found {
		if f.By == "" {
			return nil, fmt.Errorf("whether Claude Code %s has %s could not be found out", want, f.Capability)
		}
	}
	return found, nil
}

// Usable is Examine for an install, which takes a version or none: an error also
// where the version lacks one of needs, saying what and what needs it.
func Usable(ctx context.Context, p Program, exe string, want claudecli.Version, needs []Need) error {
	found, err := Examine(ctx, p, exe, want, nil)
	switch lacking := Lacking(needs, In(found)); {
	case errors.Is(err, claudecli.ErrNoAnswer):
		return fmt.Errorf("Claude Code %s did not answer in time: %w", want, err)
	case err != nil:
		return fmt.Errorf("Claude Code %s: %w", want, err)
	case len(lacking) > 0:
		return fmt.Errorf("Claude Code %s is not used: %s", want, Lacks(lacking))
	}
	return nil
}
