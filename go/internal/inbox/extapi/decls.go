// Package extapi is what extensions add to the inbox: how far the messages that an inbox
// extension carries have come, whom a session can write to, and the question where an
// extension's messages come into conversations. It knows the inbox only through the Side the
// inbox gives it.
package extapi

import (
	"encoding/json"

	"nestbox/internal/decl"
	"nestbox/internal/extform"
)

// OpTargets lists whom a session can write to; the tool has its name.
const OpTargets = "inbox_targets"

func schemaOf(s string) json.RawMessage { return json.RawMessage(s) }

// Declare adds the question of the delivery and the list of targets.
func Declare(d *decl.Decl) {
	d.Op(
		decl.Op{Name: extform.OpDelivery, Kind: decl.Query, Args: extform.DeliveryArgs{}, Reply: extform.DeliveryReply{},
			Doc: "Say how an extension's messages come into each folder's sessions, and which settings would make that as asked."},
	)
	d.Op(decl.Op{Name: OpTargets, Kind: decl.Query, Args: TargetsArgs{}, Reply: TargetsReply{},
		Doc: "List whom a session can write to: this host's folders, then the targets that extensions registered."})
	d.Tool(decl.Tool{Name: OpTargets, Op: OpTargets, Command: "inbox targets", Confirm: decl.NoConfirm, Group: "inbox", Schema: schemaOf(`{"type":"object","properties":{}}`),
		Description: "List whom this session can write to with inbox_send: this host's folders and the targets that extensions registered."})
	d.Command(decl.Command{Name: "inbox targets", JSON: TargetsReply{}, Schema: 3, Brief: "list whom a session can write to",
		Examples: []decl.Example{
			{Line: "nestbox inbox targets", Doc: "List this host's folders and the targets that extensions registered."},
		},
		Details: "An inbox extension carries messages to targets of its own, such as people elsewhere: a session writes to the address in " +
			"TARGET. A name that two extensions registered is written with the one that is meant, `person:<name>@<extension>`. Without " +
			"one installed only the folders are listed.",
		Synopsis: "nestbox inbox targets", Kind: decl.CommandQuery, Op: OpTargets, Group: "inbox",
		Help: "List whom a session can write to: this host's folders, then the targets that extensions registered.",
		List: &decl.List{Rows: "rows", Empty: "No targets.", Columns: []decl.Column{{Head: "TARGET", Field: "target"},
			{Head: "VIA", Field: "via"}, {Head: "TITLE", Field: "title", Text: true}}}})
}
