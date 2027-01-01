package core

// NotifyEnding is sent when the warden ends as it was asked to, before its database is
// closed: what a module holds in memory alone can still be written down. It is handled at
// once; nothing that a handler posts, or leaves to a worker, is done any more. A warden that
// is killed does not send it.
const NotifyEnding = "ending"
