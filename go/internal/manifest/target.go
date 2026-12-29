package manifest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// TargetNameMax is the most characters of a target's name.
const TargetNameMax = 64

// TargetName is a target's name as it is kept and compared, in the form NFC, or why it is
// none: it has letters and digits of any script, the marks that belong to a letter, and
// '.', '_' and '-'.
func TargetName(name string) (string, error) {
	if !utf8.ValidString(name) {
		return "", errors.New("a name is text in UTF-8")
	}
	name = norm.NFC.String(name)
	if n := utf8.RuneCountInString(name); n == 0 || n > TargetNameMax {
		return "", fmt.Errorf("a name has 1 to %d characters", TargetNameMax)
	}
	for i, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._-", r) && !(i > 0 && unicode.IsMark(r)) {
			return "", fmt.Errorf("a name has letters, digits, '.', '_' and '-' only, not %q", r)
		}
	}
	return name, nil
}

// TargetAddress names a target that an extension registered:
// <scheme>:<name>[@<extension>][/<folder>].
type TargetAddress struct {
	Scheme, Name, Extension, Folder string
}

// TargetOf reads such an address; false for a text without a scheme. The name is as it
// was written.
func TargetOf(address string) (a TargetAddress, ok bool) {
	scheme, rest, ok := strings.Cut(strings.TrimSpace(address), ":")
	if !ok || !nameForm.MatchString(scheme) {
		return a, false
	}
	a.Scheme = scheme
	a.Name, a.Folder, _ = strings.Cut(rest, "/")
	if name, ext, _ := strings.Cut(a.Name, "@"); ext != "" { // else the @ stays, and there is no such name
		a.Name, a.Extension = name, ext
	}
	return a, true
}

// String is the address without the extension, as a message keeps it.
func (a TargetAddress) String() string {
	out := a.Scheme + ":" + a.Name
	if a.Folder != "" {
		out += "/" + a.Folder
	}
	return out
}

// AllSchemes are the schemes that an inbox extension declares; the one of interface 1 is
// person, whose targets can have folders there.
func (i *Inbox) AllSchemes() []Scheme {
	if i == nil {
		return nil
	}
	out := slices.Clone(i.Schemes)
	if i.Carries(KindPerson) {
		out = append(out, Scheme{Scheme: KindPerson, Names: []string{"person", "people"}, Folders: true})
	}
	return out
}

// Scheme is the declaration of the scheme name; false where it has none.
func (i *Inbox) Scheme(name string) (Scheme, bool) {
	for _, s := range i.AllSchemes() {
		if s.Scheme == name {
			return s, true
		}
	}
	return Scheme{}, false
}
