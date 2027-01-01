package placing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
)

// Installed is an extension that is installed.
type Installed struct {
	Name, Version string
	Dir           string // where its manifest and code are; "" when that is not known
	InPlace       string // the folder of the user's it runs in; "" for one that was fetched
	Problem       string // why it cannot be used; "" when it can
}

// Resting is an extension that the target cannot run, and what makes it run
// again: another name where the target has a command of its name (Taken), a
// change in the folder of its author's that it runs from, else an update of it.
type Resting struct {
	switchlog.Extension
	Taken  bool
	Folder string // "" for one that was fetched
}

// updatesRestingSince is the first version that updates such extensions after a switch.
const updatesRestingSince = "0.5.0"

// Line tells the user of it; to is the version switched to.
func (x Resting) Line(to string) string {
	what, problems := strings.TrimSpace(x.Name+" "+x.Version), lineOf(strings.Join(x.Problems, "; "))
	switch {
	case x.Taken:
		return fmt.Sprintf("%s cannot run: nestbox %s has a command of this name. Run 'nestbox extensions remove %s', then add it again with --as <another name>.",
			what, to, x.Name)
	case x.Folder != "":
		return fmt.Sprintf("%s cannot run until it is changed: %s. Its files are in %s; change them there.", what, problems, x.Folder)
	}
	if releases.Compare(to, updatesRestingSince) < 0 {
		return fmt.Sprintf("%s cannot run until it is updated: %s. Then run 'nestbox extensions update %s'.", what, problems, x.Name)
	}
	return fmt.Sprintf("%s cannot run until it is updated: %s. nestbox updates it after the switch, if a version that fits is out.", what, problems)
}

// Resting are the installed extensions that the program exe cannot run, one that
// has the name of a command of its own, one of words, included, judged by that program
// itself.
func (h Host) Resting(ctx context.Context, exe string, installed []Installed, words []string) []Resting {
	var out []Resting
	for _, x := range installed {
		var problems []string
		if x.Dir == "" {
			problems = []string{x.Problem} // its record names no folder to check
		} else if p, err := h.Check(ctx, h.Clock, h.Environ, exe, x.Dir); err != nil {
			problems = []string{"it could not be checked: " + err.Error()}
		} else {
			problems = p
		}
		named := h.NameTaken
		taken := slices.Contains(words, x.Name) || slices.Contains(problems, named)
		if taken && !slices.Contains(problems, named) {
			problems = append(problems, named)
		}
		if len(problems) > 0 {
			r := Resting{Extension: switchlog.Extension{Name: x.Name, Version: x.Version, Problems: problems}, Taken: taken}
			if x.InPlace != "" {
				r.Folder = textfmt.HomePath(x.InPlace, h.Layout.Home)
			}
			out = append(out, r)
		}
	}
	return out
}

// RunBy leaves of rests those that the program exe, of the version in use, runs: one that does
// not run today either says nothing against another version. One that exe does not judge
// counts as one that runs.
func (h Host) RunBy(ctx context.Context, exe string, installed []Installed, rests []Resting) []Resting {
	return slices.DeleteFunc(slices.Clone(rests), func(r Resting) bool {
		i := slices.IndexFunc(installed, func(x Installed) bool { return x.Name == r.Name })
		if i < 0 || installed[i].Dir == "" {
			return true
		}
		problems, err := h.Check(ctx, h.Clock, h.Environ, exe, installed[i].Dir)
		return err == nil && len(problems) > 0
	})
}

// CheckedBy has the nestbox exe check the extension in dir; every version
// answers with ok and problems.
func CheckedBy(ctx context.Context, clk clock.Clock, environ []string, exe, dir string) ([]string, error) {
	// Ended.KillErr is left: the command starts nothing, and there is no log here.
	e, err := proc.Run(ctx, proc.Command{Path: exe, Args: []string{"extensions", "check", dir, "--json"}, Env: environ,
		Stdout: proc.Output{Keep: proc.All}, Limit: versionRunTimeout, Clock: clk})
	if err == nil {
		err = e.Err()
	}
	var r struct {
		OK       *bool    `json:"ok"`
		Problems []string `json:"problems"`
	}
	if bad := json.Unmarshal(e.Stdout, &r); bad != nil || r.OK == nil { // exit 1 with an answer is one that is not ok
		if err == nil {
			err = errors.New("the check gave no answer")
		}
		return nil, err
	}
	if !*r.OK && len(r.Problems) == 0 {
		return []string{"it does not pass the check"}, nil
	}
	if *r.OK {
		return nil, nil
	}
	return r.Problems, nil
}

// lineOf folds the line breaks of another program's words, without the last stop.
func lineOf(s string) string {
	return strings.TrimSuffix(strings.TrimSpace(strings.Join(strings.Fields(s), " ")), ".")
}
