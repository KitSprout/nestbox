package requests

import (
	"nestbox/internal/decl"
	"nestbox/internal/manifest/envelope"
)

// declareMessages declares the commands by which an extension's program looks after its
// messages. That which sends one is declared where interface 1 has it too.
func declareMessages(d *decl.Decl) {
	const id, whose = "msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", "It is a message whose receiver the extension is, or one of its targets; any other is not found.\n\n"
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
