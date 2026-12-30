package core

import "time"

// NotifySweep is sent by the module that sweeps the logs each time its sweep
// runs, with a Sweep, so the modules that keep records of their own (usage
// records, kept blocked content, unused versions of programs) delete what is
// past its retention in the same pass, each by its own rule.
const NotifySweep = "sweep"

// NotifyTextArrived is sent once a hook says that the text it was given has reached Claude
// Code; its data is the id of the request for it (hooktext.Request.ID).
const NotifyTextArrived = "text_arrived"

// Sweep is the data of NotifySweep: the time of the sweep and the log
// retention in force (zero when it is turned off).
type Sweep struct {
	At           time.Time
	LogRetention time.Duration
}
