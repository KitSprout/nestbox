package folders

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"nestbox/internal/core/confirm"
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
	path := m.homeShort(d.Path)
	if strings.ContainsAny(path, " '\"$()&;") {
		path = strconv.Quote(d.Path)
	}
	if r.State == confirm.Applying {
		return fmt.Sprintf("Once the folder is off the list, run 'nestbox add %s' to add it as a new one.", path)
	}
	for _, e := range m.list() {
		if sameFolder(e.Path, d.Path) {
			return fmt.Sprintf("%s is on the list again, as %s.", m.homeShort(d.Path), e.Short)
		}
	}
	return fmt.Sprintf("Run 'nestbox add %s' to add it as a new folder.", path)
}
