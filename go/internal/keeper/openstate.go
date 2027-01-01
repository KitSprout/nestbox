package keeper

import (
	"os"

	"nestbox/internal/keeper/statefile"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// takesOlder says whether the keeper of version, which finds j at its start,
// takes the state over from the file of the first form although it has one of
// its own: the version it takes over from wrote that one last, and its own is
// from an earlier time.
func takesOlder(j *switchlog.Journal, version string) bool {
	return j.UnderWay() && j.Stage == switchlog.StageKeeper && j.To == version && statefile.WroteOlder(j.From)
}

// openState is the state a keeper starts from. Where it comes from the file of
// the first form, it is written into the keeper's own before anything else is
// done; that file stays as it is, for the version that wrote it.
func (k *keeper) openState(j *switchlog.Journal) (statefile.State, error) {
	own, older := k.cfg.Layout.KeeperFile(), k.cfg.Layout.KeeperState()
	if _, err := os.Lstat(own); err == nil && !takesOlder(j, k.cfg.Version) {
		return statefile.Load(own)
	}
	st, ok, err := statefile.LoadOlder(older)
	if err == nil && !ok {
		return statefile.Load(own)
	}
	if err != nil {
		return st, err
	}
	if err := statefile.Save(own, st); err != nil {
		k.log.WarnErr("keeper.state", logx.Code(err, "state_write_failed"), "The state taken over from an earlier version could not be written yet.")
		k.owes = true
		k.settleLater()
		return st, nil
	}
	k.log.Info("keeper.state", "The state was taken over from the file of an earlier version.", "specs", len(st.Desired.Specs),
		"disabled", len(st.Desired.Disabled), "holds", len(st.Desired.Holds), "records", len(st.PendingRecords))
	return st, nil
}
