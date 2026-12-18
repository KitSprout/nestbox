package core

import "time"

// Refused is an input nestbox refused and whose content is kept for the user
// to read later: a message refused when it was written to the inbox.
type Refused struct {
	// Kind is what was refused, "message" for a message.
	Kind   string
	Sender string
	Target string
	Time   time.Time
	// Reason is the refusal's reason code.
	Reason  string
	Content []byte
}

// KeptRef is the answer of the module that keeps refused content: the kept
// item's id, or why nothing was kept.
type KeptRef struct {
	ID          string
	NotRecorded string
}

// NotRecordedNoKeeper is KeptRef.NotRecorded when no module keeps refused
// content.
const NotRecordedNoKeeper = "no_keeper"

// KeepSink keeps a refused input's content and answers with its id. It runs
// in the loop, inside the caller's transaction when there is one, and must
// not block: the refusal is answered whatever it returns.
type KeepSink func(r Refused) KeptRef

// KeepPart registers the module that keeps refused content. There is one;
// a second registration is logged and dropped.
func KeepPart(fn KeepSink) Part {
	return Part{func(h *handle) {
		if h.w.keepSink != nil {
			h.w.log.Warn("core.keep", "keep_sink_taken", "a second module asked to keep refused content; the first stands", "module", h.module)
			return
		}
		h.w.keepSink = fn
	}}
}

// Keep hands a refused input to the module that keeps content.
func (h *handle) Keep(r Refused) KeptRef {
	if h.w.keepSink == nil {
		return KeptRef{NotRecorded: NotRecordedNoKeeper}
	}
	var ref KeptRef
	h.w.handle("core.keep", r.Kind, func() { ref = h.w.keepSink(r) })
	return ref
}
