package folders

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode"

	"nestbox/internal/core/confirm"
	"nestbox/internal/textfmt"
)

// addInstead says what to do about an add, which no revert undoes.
func (m *Module) addInstead(r confirm.Record) string {
	var d addDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Short == "" {
		return ""
	}
	if _, ok := m.find(d.Short); !ok && r.State == confirm.Applying {
		return d.Short + " is still being added; run 'nestbox remove " + d.Short + "' once it is on the list."
	} else if !ok {
		return d.Short + " is no longer on the list."
	}
	return fmt.Sprintf("Run 'nestbox remove %s' to take %s off the list.", d.Short, d.Short)
}

// removeInstead says what to do about a removal, whose name is not given again.
func (m *Module) removeInstead(r confirm.Record) string {
	var d removeDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || d.Path == "" {
		return ""
	}
	run := "'nestbox add " + m.homeShort(d.Path) + "'"
	if strings.ContainsFunc(m.homeShort(d.Path), func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c) && !strings.ContainsRune("/~._-+,:@", c)
	}) {
		run = "nestbox add " + textfmt.ShellQuoted(d.Path)
	}
	if r.State == confirm.Applying {
		return fmt.Sprintf("Once the folder is off the list, run %s to add it as a new one.", run)
	}
	for _, e := range m.list() {
		if sameFolder(e.Path, d.Path) {
			return fmt.Sprintf("%s is on the list again, as %s.", m.homeShort(d.Path), e.Short)
		}
	}
	if _, err := os.Stat(d.Path); err != nil {
		return fmt.Sprintf("Its folder %s is no longer there.", m.homeShort(d.Path))
	}
	return fmt.Sprintf("Run %s to add it as a new folder.", run)
}
