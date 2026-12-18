package core

// NotifyServiceRunLog is sent by the module that judges whether a service is
// online, with a ServiceRunLog, once for each run of a service whose debug log
// it has looked at: with Silent true when the log still has no line of the
// run after the time a service is given to register, and with Silent false
// when it has one (also for a run reported silent before).
const NotifyServiceRunLog = "service_run_log"

// ServiceRunLog is the data of NotifyServiceRunLog.
type ServiceRunLog struct {
	Folder string
	PID    int
	Silent bool
}
