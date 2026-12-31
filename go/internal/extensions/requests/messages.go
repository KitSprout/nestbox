package requests

import (
	"nestbox/internal/decl"
	"nestbox/internal/manifest/envelope"
)

// declareMessages declares the commands by which an extension's program looks after its
// messages. That which sends one is declared where interface 1 has it too.
func declareMessages(d *decl.Decl) {
	command := func(name, brief, synopsis, help, details string, of decl.ProtocolType, examples ...decl.Example) {
		if details != "" {
			details += "\n\n"
		}
		d.Command(decl.Command{Name: "api " + name, Brief: brief, Synopsis: "nestbox api " + name + synopsis + " [--extension <name>]", Kind: decl.CommandQuery,
			Group: "extensions", NoFields: true, Examples: examples, Flags: options(of), Help: help, Details: details + answers})
	}
	const id, whose = "msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y", "It is a message whose receiver the extension is, or one of its targets; any other is not found."
	command("status-of", "say how a message of an extension stands", " [--message-id <id>] [--source-msg-id <own-id>]",
		"Say how a message stands that the extension sent or brought in, by its id or by the extension's own id of it: unread, unclaimed and why, read, expired or failed, "+
			"what nestbox does next with it, and the answer to it.", "", envelope.TypeStatusOf,
		decl.Example{Line: "nestbox api status-of --extension nightly --source-msg-id run-41", Doc: "Say how the message stands that was sent with this id of the extension's own."})
	command("inbox-list", "list the messages for an extension", " [--state <state>] [--from <sender>] [--all] [--since <time>] [--until <time>] [--limit <n>]",
		"List the messages that are for the extension or one of its targets: the unread and the failed ones, the oldest first.",
		"With `--all` the ended ones too, the newest first. Without options nothing is read from standard input.", envelope.TypeInboxList,
		decl.Example{Line: "nestbox api inbox-list --extension notes", Doc: "List what waits for the extension notes."})
	command("inbox-read", "read a message for an extension", " --message-id <id>",
		"Give one message for the extension whole. It changes nothing of the message.", whose, envelope.TypeInboxRead,
		decl.Example{Line: "nestbox api inbox-read --extension notes --message-id " + id, Doc: "Read one message for the extension notes."})
	command("inbox-claim", "take a message for an extension", " --message-id <id>",
		"Take a message for the extension, which is then not handed over to it, and give it whole.", whose, envelope.TypeInboxClaim,
		decl.Example{Line: "nestbox api inbox-claim --extension notes --message-id " + id, Doc: "Take one message, so that no program is run for it."})
	command("inbox-mark", "mark a message for an extension", " --message-id <id> --state <read|unread>",
		"Mark a message for the extension: `read`, it is not handed over; `unread`, it is handed over again.", whose, envelope.TypeInboxMark,
		decl.Example{Line: "nestbox api inbox-mark --extension notes --message-id " + id + " --state unread", Doc: "Have one message handed over again."})
	command("inbox-reassign", "give a message for an extension to a folder", " --message-id <id> --to <target>",
		"Give a message for the extension to a folder that it may send to, or to a session there.", whose, envelope.TypeInboxReassign,
		decl.Example{Line: "nestbox api inbox-reassign --extension notes --message-id " + id + " --to docs", Doc: "Give one message to the folder docs."})
	command("inbox-reply", "answer a message for an extension", " --message-id <id> --text <text> [--title <title>]",
		"Answer a message for the extension. The answer goes where the message came from.", whose+" With `-` as its text, `--text` reads the text from standard input.", envelope.TypeInboxReply,
		decl.Example{Line: "nestbox api inbox-reply --extension notes --message-id " + id + ` --text "It is noted."`, Doc: "Answer one message."})
}
