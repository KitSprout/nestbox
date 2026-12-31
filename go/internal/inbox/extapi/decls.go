// Package extapi is the inbox as extensions' programs reach it with nestbox
// api, and what inbox extensions add: the people they register, how far the
// messages they carry have come, whom a session can write to, and the
// question where an extension's messages come into conversations. It knows
// the inbox only through the Side the inbox gives it.
package extapi

import (
	"encoding/json"

	"nestbox/internal/decl"
	"nestbox/internal/extform"
)

// OpTargets lists whom a session can write to; the tool has its name.
const OpTargets = "inbox_targets"

func schemaOf(s string) json.RawMessage { return json.RawMessage(s) }

// Declare adds the api's operations and commands, and the list of targets.
func Declare(d *decl.Decl) {
	d.Noun("api", "What an extension's program asks of nestbox.")
	d.Op(
		decl.Op{Name: extform.OpAPISend, Kind: decl.Query, Args: extform.APISendArgs{}, Reply: extform.APISendReply{},
			Doc: "Take a message from an installed extension, proven by its credential, for a folder the user chose for it, a session of one, an open session that called one of its tools, the session whose message it answers, or no folder."},
		decl.Op{Name: extform.OpDelivery, Kind: decl.Query, Args: extform.DeliveryArgs{}, Reply: extform.DeliveryReply{},
			Doc: "Say how an extension's messages come into each folder's sessions, and which settings would make that as asked."},
		decl.Op{Name: extform.OpAPIPeople, Kind: decl.Query, Args: extform.PeopleArgs{}, Reply: extform.PeopleReply{},
			Doc: "Take an inbox extension's whole list of the people it carries messages to, in place of its earlier one."},
		decl.Op{Name: extform.OpAPIProgress, Kind: decl.Query, Args: extform.ProgressArgs{}, Reply: extform.ProgressReply{},
			Doc: "Keep how far a message an inbox extension carries to a person has come."},
	)
	d.Command(decl.Command{Name: "api send", Brief: "send a message from an extension", JSON: extform.APISendReply{},
		JSONNote: "This is the answer to an extension of interface 1. With the options of interface 2, or an object on standard input from a program of such an extension, it is the envelope `answer` of the contract.",
		Examples: []decl.Example{
			{Line: `nestbox api send --extension nightly --text "Backup failed: the disk is full"`, Doc: "Send a message that belongs to no folder."},
			{Line: `nestbox api send --extension nightly --to notes --source-msg-id run-41 --expires-at 2d --text "Backup done"`, Doc: "Send to the folder notes, once for this id, valid for two days."},
		},
		Synopsis: "nestbox api send --text <text> [--title <title>] [--to <target>] [--reply-to <id>] [--source-msg-id <own-id>] [--label <label>] [--expires-at <time>] [--handling data] [--from <address>] [--sender <json>] [--group <name>] [--extension <name>] [--id <own-id>] [--expires <time>] [--person <json>]",
		Kind:     decl.CommandQuery, Group: "extensions",
		Help: "Send a message into the inbox as an installed extension whose manifest has messages. It is run by the " +
			"extension's program or a script of yours, as your user, and needs no terminal.",
		Details: "The message goes to a folder you chose for the extension when you added it, or to a session of one; " +
			"without `--to` it belongs to no folder, and `defaults.deliver` is looked at for it. A delivery item of the user's says whether, " +
			"when and into which session it comes; otherwise it waits in the inbox. With `-` as its text, `--text` reads the text from standard input; without " +
			"options one JSON object with the same fields is read from it. All tries of one command send one message, also where an answer was lost.\n\n" +
			"An inbox extension, one whose manifest has inbox, brings in the message of one of its targets with `--from`, the target's address, and where " +
			"known `--sender`, a JSON object with title, account_id, mail, device, host and sent_at, and `--group`. With `--reply-to` it is that " +
			"target's answer to a message sent to it from this host.\n\n" +
			"An extension of interface 1 names itself with `--from <extension>`, its own id of the message with `--id`, the end of its validity with `--expires`, and " +
			"the person who wrote it with `--person`, a JSON object with name and where known the fields of `--sender`; these do not go with the options of interface 2. " +
			"In a program that nestbox runs for an extension the name may be left out.\n\n" +
			"The exit code is 0 when the message was taken, 2 for a usage error, 3 when it was refused, and 7 when it can be sent again later: " +
			"nestbox is restarting, the extension sent too many messages in a minute, or the inbox is full.",
		Flags: []decl.Flag{
			{Name: "text", Value: "text", Doc: "the message's text; - reads it from standard input"},
			{Name: "title", Value: "title", Doc: "a few words by which you know the message again, one line of at most 100 characters"},
			{Name: "to", Value: "target", Doc: "a folder chosen for the extension, or a session of one; without it the message belongs to no folder"},
			{Name: "reply-to", Value: "id", Doc: "the message this answers, sent to the extension or to one of its targets"},
			{Name: "source-msg-id", Value: "own-id", Doc: "the extension's own id of the message; one id is taken once"},
			{Name: "label", Value: "label", Doc: "a label, for delivery items; it may be given more than once"},
			{Name: "expires-at", Value: "time", Doc: "when it expires unhandled: a time, or a duration from now"},
			{Name: "handling", Value: "data", Doc: "this message is information only, whatever you chose for the extension's messages"},
			{Name: "from", Value: "address", Doc: "an inbox extension's only: whose message it brings in, such as person:amy; for interface 1 the extension that sends"},
			{Name: "sender", Value: "json", Doc: "an inbox extension's only: more about who wrote it"},
			{Name: "group", Value: "name", Doc: "an inbox extension's only: the group it was sent to"},
			{Name: "extension", Value: "name", Doc: "the extension, by the name it is installed under; a program that nestbox runs for it need not say it"},
			{Name: "id", Value: "own-id", Doc: "source-msg-id for an extension of interface 1"},
			{Name: "expires", Value: "time", Doc: "expires-at for an extension of interface 1"},
			{Name: "person", Value: "json", Doc: "for an inbox extension of interface 1: the person elsewhere who wrote it, as JSON with name required"}}})
	d.Command(decl.Command{Name: "api people", Brief: "register the people an inbox extension reaches", JSON: extform.PeopleReply{},
		Examples: []decl.Example{
			{Line: "nestbox api people --from relay", Doc: "Register the people the inbox extension relay reaches, read as JSON from standard input, such as {\"people\": [{\"name\": \"amy\", \"title\": \"Amy\", \"folders\": [\"notes\"]}]}."},
		},
		Synopsis: "nestbox api people [--from <extension>]",
		Kind:     decl.CommandQuery, Group: "extensions",
		Help: "Register the people an inbox extension carries messages to, read from standard input as one JSON object " +
			"with people, a list of each one's name, title and folders, the whole list in place of the earlier one. Run by the extension's program.",
		Details: "A name has letters, digits, dots, underscores and hyphens, at most 64 characters; title and folders may be left out. " +
			"Sessions write to `person:<name>`, or `person:<name>/<folder>`, and `nestbox inbox targets` lists them.\n\n" +
			"The exit code is 0 when the list was taken, 2 when one entry is wrong (the list is refused whole, naming it), " +
			"3 when the extension is no inbox extension, and 7 when it can be sent again later.",
		Flags: []decl.Flag{{Name: "from", Value: "extension", Doc: "the inbox extension, by the name it is installed under"}}})
	d.Command(decl.Command{Name: "api progress", Brief: "say how far a message to a target has come", JSON: extform.ProgressReply{},
		JSONNote: "This is the answer to an extension of interface 1. With `--message-id`, or an object on standard input, it is the envelope `answer` of the contract.",
		Examples: []decl.Example{
			{Line: "nestbox api progress --extension relay --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --state delivered", Doc: "Say that a message the extension relay carries has reached the person."},
		},
		Synopsis: "nestbox api progress --message-id <id> --state <state> [--note <text>] [--extension <name>] [--id <id>] [--from <extension>]",
		Kind:     decl.CommandQuery, Group: "extensions",
		Help: "Say how far a message has come that an inbox extension carries to a person or another target of its own: held, delivered, " +
			"read, answered or failed, in any order, the last kept. Run by the extension's program.",
		Details: "An extension of interface 2 gives `--message-id`, and `--extension` unless nestbox runs it; without options one JSON object " +
			"with message_id, state and note is read from standard input, and the answer is that of the other requests, with --json the " +
			"envelope `answer`. It has the state unclaimed too. One of interface 1 gives `--id` and `--from`, and has the state done.\n\n" +
			"The sending session sees it with the tool inbox_sent_status, and `nestbox inbox read` and the JSON of `nestbox inbox` give it as remote; it is never " +
			"brought into a conversation. `--note` is one line, cut at 300 characters.\n\n" +
			"The exit code is 0 when it was kept, 2 for a usage error or a state outside the list, 3 when the message was " +
			"not handed to this extension, and 7 when it can be sent again later.",
		Flags: []decl.Flag{
			{Name: "message-id", Value: "id", Doc: "the message, by the id of its item"},
			{Name: "id", Value: "id", Doc: "the same for an extension of interface 1"},
			{Name: "state", Value: "state", Doc: "held, delivered, unclaimed, read, answered or failed; for interface 1 done, and not unclaimed"},
			{Name: "note", Value: "text", Doc: "one line said with it"},
			{Name: "extension", Value: "name", Doc: "the inbox extension, by the name it is installed under"},
			{Name: "from", Value: "extension", Doc: "the same for an extension of interface 1"}}})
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
