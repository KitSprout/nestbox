package keeper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// detailMax is the most of a failure's text that goes into the journal.
const detailMax = 1000

// runTarget runs `<exe> switch <verb>`, by which another version saves or
// converts the stored data, with this keeper's environment and its output in
// this keeper's log. The error of one that failed has the code for the journal.
func (k *keeper) runTarget(ctx context.Context, exe, verb string) error {
	log := k.log.With("verb", verb, "exe", exe)
	e, err := switchlog.Command{Exe: exe, What: verb, Journal: k.cfg.Layout.SwitchJournal(), Dir: k.cfg.Layout.Data,
		Env: os.Environ(), Clock: k.clk,
		Started: func(pid int) {
			log = log.With("pid", pid)
			log.Info("switch.run", "Running the other version's command.")
		},
		Said: func(line string) {
			log.Info("switch.output", "The other version's command wrote a line.", "line", line)
		}}.Run(ctx)
	if err == nil {
		if e.KillErr != nil {
			log.WarnErr("switch.run", logx.Code(e.KillErr, "kill_failed"), "What the other version's command left running could not be ended.")
		}
		log.Info("switch.ran", "The other version's command ended.", "exit", exitErrText(e.Err()))
		switch {
		case e.Why == proc.AtLimit:
			err = fmt.Errorf("nestbox switch %s had not ended after %s", verb, switchlog.ConvertLimit)
		case e.Why != proc.ByItself:
			err = ctx.Err()
		case e.Signal != 0:
			err = fmt.Errorf("nestbox switch %s was ended by a signal: %w", verb, e.Err())
		case e.Err() != nil && e.Last != "":
			err = errors.New(e.Last)
		case e.Err() != nil:
			err = fmt.Errorf("nestbox switch %s ended with %w", verb, e.Err())
		}
	}
	if err != nil {
		return logx.Code(err, e.Code(err))
	}
	return nil
}

// oneLine is s as one line of at most detailMax bytes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > detailMax {
		s = strings.ToValidUTF8(s[:detailMax], "")
	}
	return s
}
