package requests

import (
	"slices"

	"nestbox/internal/decl"
	"nestbox/internal/manifest/envelope"
)

// extensionFlag says whose request it is.
var extensionFlag = decl.Flag{Name: "extension", Value: "name", Doc: "the extension, by the name it is installed under; a program that nestbox runs for it need not say it"}

const answers = "The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the " +
	"request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a " +
	"minute, and 3 for any other refusal. It needs no terminal."

func declareCommands(d *decl.Decl) {
	d.Noun("api", "What an extension's program asks of nestbox.")
	declareMessages(d)
	d.Command(decl.Command{Name: "api config", Brief: "show an extension's program what you chose for it",
		Synopsis: "nestbox api config [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{
			{Line: "nestbox api config --extension notes --json", Doc: "Give a script the settings of the extension notes."},
		},
		Flags: options(envelope.TypeConfig),
		Help: "Give an extension's program what you chose for the extension, its settings among them, and the targets it registered. Of a " +
			"secret setting it says only whether it has a value.",
		Details: answers})
	d.Command(decl.Command{Name: "api targets", Brief: "register whom an inbox extension reaches",
		Synopsis: "nestbox api targets --scheme <scheme> --targets <json> [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{
			{Line: `nestbox api targets --extension relay --scheme person --targets '[{"name": "amy", "title": "Amy"}]'`, Doc: "Register one person for the inbox extension relay, who can be written to as person:amy."},
		},
		Flags: options(envelope.TypeTargets),
		Help: "Register for an inbox extension whom or what sessions can write to through it: the whole list of one scheme of its " +
			"manifest, in place of the one before.",
		Details: "A name has letters and digits of any script, dots, underscores and hyphens, at most 64 characters. One that is wrong or " +
			"there twice is left out and named in the answer; the others are registered. Without options one JSON object with scheme and " +
			"targets is read from standard input.\n\n" + answers})
	d.Command(decl.Command{Name: "api poll", Brief: "give an extension's program the items that wait for it",
		Synopsis: "nestbox api poll [--wait <duration>] [--limit <number>] [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{
			{Line: "nestbox api poll --extension notes --json", Doc: "Give a script the oldest item that waits for the extension notes, if there is one."},
			{Line: "nestbox api poll --extension notes --wait 2m --limit 10 --json", Doc: "Give it up to ten, and wait up to two minutes for the first."},
		},
		Flags: options(envelope.TypePoll),
		Help: "Give an extension's program the items of the entries of its manifest that have no run, in the order in which they arrived: " +
			"messages, replies, new states of its own messages and events of nestbox. Without `wait` it answers at once, also with none.",
		Details: "Say with `nestbox api ack` what became of each; one that was not acknowledged is given again to whoever asks next. " +
			"Two that ask at the same time are not given the same. After a `later` nothing that came after that item is given until it " +
			"was taken.\n\n" + answers})
	d.Command(decl.Command{Name: "api ack", Brief: "say what became of what an extension was handed",
		Synopsis: "nestbox api ack --id <id> --outcome <done|later|failed> [--reason <text>] [--extension <name>]", Kind: decl.CommandQuery, Group: "extensions", NoFields: true,
		Examples: []decl.Example{
			{Line: "nestbox api ack --extension notes --id msg-01KD4T7M9Q2W5X8Z3B6C1F0G4H --outcome done", Doc: "Say that the item with this id was taken."},
			{Line: "nestbox api ack --extension mail --id rep-3f9a1c77d2e04b5a61c2d3e4 --outcome done", Doc: "Say that the report with this id was taken."},
			{Line: `nestbox api ack --extension mail --id rep-3f9a1c77d2e04b5a61c2d3e4 --outcome later --reason "the server does not answer"`, Doc: "Have it handed over again later, and say why."},
		},
		Flags: options(envelope.TypeAck),
		Help: "Say for an extension what became of an item or the report it was handed: `done`, it was taken; `later`, it is to be " +
			"handed over again later; `failed`, it cannot be done. An item that failed is handed over once more, a report is made anew and " +
			"tried again. The first word counts.",
		Details: "A program that nestbox runs says the same by its exit code; this is for one that knows before it ends, and for one that " +
			"asked with `nestbox api poll`. Once a program that nestbox ran has ended nothing waits for a word any more, and it is refused. Without options one JSON object with id, outcome and reason is read " +
			"from standard input.\n\n" + answers})
}

// options are the options of a request, whose extension comes last.
func options(t decl.ProtocolType) []decl.Flag {
	return slices.Concat(envelope.Options(t), []decl.Flag{extensionFlag})
}
