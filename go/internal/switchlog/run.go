package switchlog

import (
	"context"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/proc"
)

// What the driver of a switch runs of another version's program.
const (
	SaveData    = "backup"
	ConvertData = "convert"
)

// Command is one run of `nestbox switch backup` or `nestbox switch
// convert`, by the contract that two versions of nestbox keep with each
// other: the program of a version that is placed, in the data location, in
// a process group of its own, with a pipe as its input on which nothing comes
// and whose other end only this process holds, so that the command ends when its
// driver does. Exit 0 is done; anything else, and no end within ConvertLimit, is
// a failure.
type Command struct {
	Exe     string // the placed executable
	What    string // SaveData or ConvertData
	Journal string // the journal's absolute path
	Dir     string // the data location
	Env     []string
	Clock   clock.Clock
	// Started, where given, is told the process id once the command runs,
	// before Said gets its first line.
	Started func(pid int)
	// Said gets each line the command writes, as it stands, on either stream:
	// it may be called for both at once.
	Said func(line string)
}

// Ended is how a command that was started ended. Each driver tells it in its
// own words.
type Ended struct {
	proc.Ended
	// Last is the last line on the command's error output that is not blank,
	// without the space around it: the reason of one that failed.
	Last string
}

// Run runs the command to its end; the error is that of one that did not
// start. It is killed when ctx ends or the limit has passed, and whatever
// still runs of its group ends with it, also after an end of its own: nothing it
// started may go on writing into the stored data. Where that failed, KillErr
// says so.
func (c Command) Run(ctx context.Context) (Ended, error) {
	var last string
	e, err := proc.Run(ctx, proc.Command{
		Path: c.Exe, Args: []string{"switch", c.What, "--journal", c.Journal},
		Dir: c.Dir, Env: c.Env, HoldInput: true, EndGroup: true, Limit: ConvertLimit, Clock: c.Clock,
		Started: c.Started,
		Stdout:  proc.Output{Line: c.Said},
		Stderr: proc.Output{Line: func(line string) {
			if c.Said != nil {
				c.Said(line)
			}
			if l := strings.TrimSpace(line); l != "" {
				last = l
			}
		}},
	})
	return Ended{Ended: e, Last: last}, err
}

// Code is the code of a switch whose command ended as e says, or did not
// start, for the reason err. A signal that this process did not send, as when
// the host shuts down, says nothing against the version.
func (e Ended) Code(err error) string {
	if e.Why == proc.ByItself && e.Signal != 0 {
		return CodeCutOff
	}
	return CodeOf(err.Error())
}
