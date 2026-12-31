package requests

import (
	"nestbox/internal/decl"
	"nestbox/internal/manifest/envelope"
)

// declareMessages declares the commands by which an extension's program sends messages and
// looks after them.
func declareMessages(d *decl.Decl) {
	const id, whose = "msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", "It is a message whose receiver the extension is, or one of its targets; any other is not found.\n\n"
	d.Command(decl.Command{Name: "api send", Brief: "send a message from an extension",
		Examples: []decl.Example{
			{Line: `nestbox api send --extension nightly --text "Backup failed: the disk is full"`, Doc: "Send a message that belongs to no folder."},
			{Line: `nestbox api send --extension nightly --to notes --source-msg-id run-41 --expires-at 2d --text "Backup done"`, Doc: "Send to the folder notes, once for this id, valid for two days."},
		},
		Synopsis: "nestbox api send --text <text> [--title <title>] [--to <target>] [--reply-to <id>] [--source-msg-id <own-id>] [--label <label>] [--expires-at <time>] [--handling data] [--from <address>] [--sender <json>] [--group <name>] [--extension <name>]",
		Kind:     decl.CommandQuery, Group: "extensions", NoFields: true,
		Help: "Send a message into the inbox as an installed extension whose manifest has messages. It is run by the " +
			"extension's program or a script of yours, as your user, and needs no terminal.",
		Details: "The message goes to a folder you chose for the extension when you added it, or to a session of one; " +
			"without `--to` it belongs to no folder, and `defaults.deliver` is looked at for it. A delivery item of the user's says whether, " +
			"when and into which session it comes; otherwise it waits in the inbox. With `-` as its text, `--text` reads the text from standard input; without " +
			"options one JSON object with the same fields is read from it. All tries of one command send one message, also where an answer was lost.\n\n" +
			"An inbox extension, one whose manifest has inbox, brings in the message of one of its targets with `--from`, the target's address, and where " +
			"known `--sender`, a JSON object with title, account_id, mail, device, host and sent_at, and `--group`. With `--reply-to` it is that " +
			"target's answer to a message sent to it from this host.\n\n" +
			"In a program that nestbox runs for an extension the name may be left out.\n\n" +
			"The answer is printed in words, and with --json as the envelope `answer`, a refusal too. " +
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
			{Name: "from", Value: "address", Doc: "an inbox extension's only: whose message it brings in, such as person:amy"},
			{Name: "sender", Value: "json", Doc: "an inbox extension's only: more about who wrote it"},
			{Name: "group", Value: "name", Doc: "an inbox extension's only: the group it was sent to"},
			extensionFlag}})
	d.Command(decl.Command{Name: "api progress", Brief: "say how far a message to a target has come",
		Examples: []decl.Example{
			{Line: "nestbox api progress --extension relay --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --state delivered", Doc: "Say that a message the extension relay carries has reached the person."},
		},
		Synopsis: "nestbox api progress --message-id <id> --state <state> [--note <text>] [--extension <name>]",
		Kind:     decl.CommandQuery, Group: "extensions", NoFields: true,
		Help: "Say how far a message has come that an inbox extension carries to a person or another target of its own: held, delivered, " +
			"unclaimed, read, answered or failed, in any order, the last kept. Run by the extension's program.",
		Details: "The sending session sees it with the tool inbox_sent_status, and `nestbox inbox read` and the JSON of `nestbox inbox` give it as remote; it is never " +
			"brought into a conversation. `--note` is one line, cut at 300 characters.\n\n" +
			answers,
		Flags: options(envelope.TypeProgress)})
	d.Command(decl.Command{Name: "api status-of", Brief: "say how a message of an extension stands",
		Synopsis: "nestbox api status-of [--message-id <id>] [--source-msg-id <own-id>] [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api status-of --extension nightly --source-msg-id run-41", Doc: "Say how the message stands that was sent with this id of the extension's own."}}, Flags: options(envelope.TypeStatusOf),
		Help: "Say how a message stands that the extension sent or brought in, by its id or by the extension's own id of it: unread, unclaimed and why, read, expired or failed, " +
			"what nestbox does next with it, and the answer to it.",
		Details: answers})
	d.Command(decl.Command{Name: "api inbox-list", Brief: "list the messages for an extension",
		Synopsis: "nestbox api inbox-list [--state <state>] [--from <sender>] [--all] [--since <time>] [--until <time>] [--limit <n>] [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api inbox-list --extension notes", Doc: "List what waits for the extension notes."}}, Flags: options(envelope.TypeInboxList),
		Help:    "List the messages that are for the extension or one of its targets: the unread and the failed ones, the oldest first.",
		Details: "With `--all` the ended ones too, the newest first. Without options nothing is read from standard input.\n\n" + answers})
	d.Command(decl.Command{Name: "api inbox-read", Brief: "read a message for an extension",
		Synopsis: "nestbox api inbox-read --message-id <id> [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api inbox-read --extension notes --message-id " + id, Doc: "Read one message for the extension notes."}}, Flags: options(envelope.TypeInboxRead),
		Help:    "Give one message for the extension whole. It changes nothing of the message.",
		Details: whose + answers})
	d.Command(decl.Command{Name: "api inbox-claim", Brief: "take a message for an extension",
		Synopsis: "nestbox api inbox-claim --message-id <id> [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api inbox-claim --extension notes --message-id " + id, Doc: "Take one message, so that no program is run for it."}}, Flags: options(envelope.TypeInboxClaim),
		Help:    "Take a message for the extension, which is then not handed over to it, and give it whole.",
		Details: whose + answers})
	d.Command(decl.Command{Name: "api inbox-mark", Brief: "mark a message for an extension",
		Synopsis: "nestbox api inbox-mark --message-id <id> --state <read|unread> [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api inbox-mark --extension notes --message-id " + id + " --state unread", Doc: "Have one message handed over again."}}, Flags: options(envelope.TypeInboxMark),
		Help:    "Mark a message for the extension: `read`, it is not handed over; `unread`, it is handed over again.",
		Details: whose + answers})
	d.Command(decl.Command{Name: "api inbox-reassign", Brief: "give a message for an extension to a folder",
		Synopsis: "nestbox api inbox-reassign --message-id <id> --to <target> [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api inbox-reassign --extension notes --message-id " + id + " --to docs", Doc: "Give one message to the folder docs."}}, Flags: options(envelope.TypeInboxReassign),
		Help:    "Give a message for the extension to a folder that it may send to, or to a session there.",
		Details: whose + answers})
	d.Command(decl.Command{Name: "api inbox-reply", Brief: "answer a message for an extension",
		Synopsis: "nestbox api inbox-reply --message-id <id> --text <text> [--title <title>] [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{{Line: "nestbox api inbox-reply --extension notes --message-id " + id + ` --text "It is noted."`, Doc: "Answer one message."}}, Flags: options(envelope.TypeInboxReply),
		Help:    "Answer a message for the extension. The answer goes where the message came from.",
		Details: whose + "With `-` as its text, `--text` reads the text from standard input.\n\n" + answers})
}
