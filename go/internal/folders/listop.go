package folders

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
)

// listSchema is the version of the list's reply.
const listSchema = 1

// OpList is the query that reads the folder list.
const OpList = "folders_list"

// ListArgs: the list takes none.
type ListArgs struct{}

// ListReply is the folder list: the host entry first, then each listed
// folder in the file's order. It is never cut.
type ListReply struct {
	Schema  int            `json:"schema" doc:"the version of this answer's form"`
	Host    string         `json:"host" doc:"this host's name"`
	Folders []ListedFolder `json:"folders" as:"rows" doc:"the entry first, then each listed folder in the list's order"`
}

// ListedFolder is one folder of the list; State is "enabled" or "disabled",
// Expires nil when the folder has none. Deliver is the folder's
// delivery list in effect, as written (a folder that writes none has the
// host's), empty for none.
type ListedFolder struct {
	Short   string        `json:"short" as:"folder" doc:"the folder's short name"`
	Path    string        `json:"path" doc:"its absolute path"`
	State   string        `json:"state" as:"enabled" doc:"whether its service is to run; nestbox status says whether it is online" is:"true or false" words:"enabled=true,disabled=false"`
	Expires *ListedExpiry `json:"expires" doc:"its expiry"`
	Deliver []any         `json:"deliver" doc:"its delivery list in effect, the host's where it has none of its own, as folder.deliver takes it"`
}

// ListedExpiry is a folder's expiry: the time and what happens then.
type ListedExpiry struct {
	At     time.Time `json:"at" doc:"when"`
	Action string    `json:"action" doc:"what happens then: disable or remove"`
}

// listOp answers the folder list from the settings in force.
func (m *Module) listOp(call *core.Call) {
	rep := ListReply{Schema: listSchema, Host: m.c.Host(),
		Folders: []ListedFolder{{Short: core.EntryFolder, Path: m.c.Layout().Entry, State: stateEnabled,
			Deliver: records.DeliveryOf(m.c, core.EntryFolder).Items}}}
	for _, e := range m.list() {
		f := ListedFolder{Short: e.Short, Path: e.Path, State: stateDisabled, Deliver: records.DeliveryOf(m.c, e.Short).Items}
		if e.Enabled {
			f.State = stateEnabled
		}
		if e.Expires != nil {
			f.Expires = &ListedExpiry{At: e.Expires.At, Action: e.Expires.Action}
		}
		rep.Folders = append(rep.Folders, f)
	}
	call.Reply(rep)
}
