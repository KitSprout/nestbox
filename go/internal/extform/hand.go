package extform

import (
	"time"

	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
)

// Handing is one thing nestbox hands to an extension by itself, by running
// the extension's program with it on standard input: an item of the inbox or
// the report of the host.
type Handing struct {
	Extension string
	// Entry finds in the manifest what is run for it and how long that may
	// take; refused says why there is nothing.
	// Needs is the capability it is for: while that is passed over, it waits.
	Needs string
	Entry func(m *manifest.Manifest) (run []string, limit time.Duration, refused string)
	// Form makes what its program reads on standard input, for the interface that the
	// manifest is written for.
	Form func(number int) ([]byte, error)
	// Item gives the variables that tell of an item, for that interface, by their names
	// after NESTBOX_EXT_ITEM_; nil for none.
	Item func(number int) map[string]string
	// Words are the first words of nestbox's own commands: one that has such a name rests.
	Words []string
	// Log gets what is wrong and is no part of the outcome; it may be nil.
	Log *logx.Logger
}

// End is how a try to hand something over ended.
type End int

const (
	Later   End = iota // not now: tried again after a wait
	Done               // handed over
	Fault              // the program failed
	Refused            // the extension takes no such thing any more
)

// Outcome is the end of a try with its reason.
type Outcome struct {
	End    End
	Reason string
	// Unready: nothing was run, since the extension cannot be run now.
	// Elsewhere: it could be, and takes this otherwise than by a program that is run for it.
	Unready, Elsewhere bool
	// Never: it was given back without the extension having had the chance to say anything,
	// as when nestbox stopped its background service. It counts as never given.
	Never bool
}

// Said is the outcome as the contract has it, of a thing that the extension still takes.
func (o Outcome) Said() ack.Said {
	return ack.Said{Outcome: map[End]string{Later: envelope.OutcomeLater, Done: envelope.OutcomeDone, Fault: envelope.OutcomeFailed}[o.End], Reason: o.Reason}
}

// OutcomeOf is what the extension said as an outcome.
func OutcomeOf(said ack.Said) Outcome {
	return Outcome{End: map[string]End{envelope.OutcomeLater: Later, envelope.OutcomeDone: Done, envelope.OutcomeFailed: Fault}[said.Outcome], Reason: said.Reason}
}
