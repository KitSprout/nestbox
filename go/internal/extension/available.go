package extension

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"nestbox/internal/manifest"
)

// availableFile is the list of the extensions that can be added by name: it
// only points to each one's own repository. An entry is added by a change to
// this file, by hand; the site's Extensions page is made from it too.
//
//go:embed available.json
var availableFile []byte

// Available is the answer of nestbox extensions available --json.
type Available struct {
	Extensions []Offered `json:"extensions" as:"rows" doc:"the extensions that can be added by name, in the order of their names"`
}

// Offered is one extension that can be added by its name.
type Offered struct {
	Name        string `json:"name" doc:"the name it is added by"`
	Repository  string `json:"repository" doc:"the address of its repository"`
	Homepage    string `json:"homepage" doc:"the address of its own page; null when it names none" is:"text or null"`
	Description string `json:"description" doc:"what it is for, in one line"`
}

// availableFormat is the form of the list this nestbox reads.
const availableFormat = 1

// ParseAvailable reads a list of extensions and checks it: members it does
// not know are passed over, so that a later form can add to an entry.
func ParseAvailable(b []byte) (Available, error) {
	var file struct {
		Format     int `json:"format"`
		Extensions []struct {
			Name       string `json:"name"`
			Repository string `json:"repository"`
			Homepage   string `json:"homepage"`
			Brief      string `json:"brief"`
		} `json:"extensions"`
	}
	a := Available{Extensions: []Offered{}}
	if err := json.Unmarshal(b, &file); err != nil {
		return a, err
	}
	if file.Format != availableFormat {
		return a, fmt.Errorf("format %d is not known", file.Format)
	}
	var problems []error
	for i, e := range file.Extensions {
		where := fmt.Sprintf("entry %d (%s)", i+1, e.Name)
		if err := manifest.CheckName(e.Name); err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", where, err))
		}
		if !strings.HasPrefix(e.Repository, "https://") || strings.ContainsAny(e.Repository, "@ \t\n") {
			problems = append(problems, fmt.Errorf("%s: repository is the https address of a public repository", where))
		}
		if u, err := url.Parse(e.Homepage); e.Homepage != "" && (err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(e.Homepage, " \t\n")) {
			problems = append(problems, fmt.Errorf("%s: homepage is an https address, without a name or a password in it", where))
		}
		if strings.TrimSpace(e.Brief) != e.Brief || e.Brief == "" || strings.ContainsAny(e.Brief, "\n\t") {
			problems = append(problems, fmt.Errorf("%s: brief is one line", where))
		}
		if i > 0 && file.Extensions[i-1].Name >= e.Name {
			problems = append(problems, fmt.Errorf("%s: the entries are in the order of their names, each name once", where))
		}
		a.Extensions = append(a.Extensions, Offered{Name: e.Name, Repository: e.Repository, Homepage: e.Homepage, Description: e.Brief})
	}
	return a, errors.Join(problems...)
}

// offered is the list this nestbox was built with.
var offered = func() Available {
	a, err := ParseAvailable(availableFile)
	if err != nil {
		return Available{Extensions: []Offered{}} // a test keeps the file right
	}
	return a
}()

// SetAvailable puts another list in the place of the one nestbox was built
// with, until restore is called; tests use it.
func SetAvailable(a Available) (restore func()) {
	before := offered
	offered = a
	return func() { offered = before }
}

// ListAvailable is the list of the extensions that can be added by name.
func ListAvailable() Available { return offered }

// Names are the names on the list.
func (a Available) Names() []string {
	names := make([]string, 0, len(a.Extensions))
	for _, e := range a.Extensions {
		names = append(names, e.Name)
	}
	return names
}

// Find is the entry of a name.
func (a Available) Find(name string) (Offered, bool) {
	i := slices.IndexFunc(a.Extensions, func(e Offered) bool { return e.Name == name })
	if i < 0 {
		return Offered{}, false
	}
	return a.Extensions[i], true
}
