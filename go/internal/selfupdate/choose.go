package selfupdate

import (
	"context"
	"errors"
	"os"
	"slices"

	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
)

// conversion is a release that this host does not come to with its services
// running: some part of nestbox that runs here is below its
// minimum_compatible. All services stop for the switch, and the data is
// converted.
type conversion struct {
	Target releases.Contents
	// ByWay are the releases that convert the data before the target does, in
	// order, where the target does not convert this version's data itself.
	ByWay []releases.Contents
	// Code is why the switch cannot be made: dataTooOld, or why a release it
	// would go by way of was refused; "" when it can.
	Code string
	// Extensions says whether an extension is installed.
	Extensions bool
}

const (
	// dataTooOld: the release does not convert this version's data, and no
	// release between does.
	dataTooOld = "data_too_old"
	// reasonConversion is why a release waits for the user.
	reasonConversion = "conversion"
)

// oldestPart is the lowest version among the parts of nestbox that run: the
// keeper, this warden, and for each running service the version whose plugin
// it has. A part whose version is not known, or is not a release's, is left
// out.
func (m *Module) oldestPart() string {
	f := m.c.Facts()
	parts := []string{m.c.Version(), f.Keeper().Version}
	for _, folder := range f.Folders() {
		parts = append(parts, m.servicePlugin(folder))
	}
	oldest := ""
	for _, v := range parts {
		if releases.ValidVersion(v) && (oldest == "" || releases.Compare(v, oldest) < 0) {
			oldest = v
		}
	}
	return oldest
}

// converts says whether this host comes to the release c only by a
// conversion.
func (in checkIn) converts(c releases.Contents) bool {
	return c.Info != nil && below(in.oldest, c.Info.MinimumCompatible)
}

// below says whether a host whose oldest running part is of version oldest
// is below a release's minimum; one where no part's version is known is.
func below(oldest, minimum string) bool {
	return oldest == "" || releases.Compare(oldest, minimum) < 0
}

// runCheck is the check's worker. It finds the highest release this host
// comes to with its services running, and the highest one of all when that
// needs a conversion; which it is, the release.json says, and no executable is
// fetched for it. A refused release is never passed over for a lower
// one.
func runCheck(ctx context.Context, in checkIn) (checkOut, error) {
	list, err := in.src.List(ctx)
	if errors.Is(err, releases.ErrNoRelease) {
		return checkOut{Outcome: outcomeCurrent}, nil
	}
	if err != nil {
		return checkOut{}, err
	}
	if in.want != "" {
		list = slices.DeleteFunc(list, func(r releases.Release) bool { return releases.Compare(r.Version, in.want) > 0 })
		if len(list) == 0 || list[0].Version != in.want {
			return checkOut{Gone: true}, nil
		}
	}
	read := in.reader()
	var waits *conversion
	badWaits := ""
	for _, r := range list {
		if releases.ValidVersion(in.running) && releases.Compare(r.Version, in.running) <= 0 {
			break
		}
		state := in.skip[r.Version]
		if state == stateRefused {
			return checkOut{Version: r.Version, Outcome: outcomeRefused, Waiting: waits}, nil
		}
		if state == stateBad && !r.Described() {
			return checkOut{Version: r.Version, Outcome: outcomeBad, Waiting: waits}, nil
		}
		c, err := read(ctx, r)
		if err != nil {
			out, err := refusedOr(r, err)
			out.Waiting = waits
			return out, err
		}
		if in.converts(c) {
			switch {
			case waits != nil || badWaits != "": // only the highest counts
			case state == stateBad:
				badWaits = r.Version
			default:
				if waits, err = byWay(ctx, in, read, list, c); err != nil {
					return checkOut{}, err
				}
			}
			continue
		}
		if state == stateBad {
			return checkOut{Version: r.Version, Outcome: outcomeBad, Waiting: waits}, nil
		}
		return checkOut{Version: r.Version, Take: &c, Waiting: waits}, nil
	}
	switch {
	case waits != nil:
		return checkOut{Waiting: waits}, nil
	case badWaits != "":
		return checkOut{Version: badWaits, Outcome: outcomeBad}, nil
	}
	return checkOut{Version: list[0].Version, Outcome: outcomeCurrent}, nil
}

// reader reads what a release signs about itself, each release once.
func (in checkIn) reader() func(context.Context, releases.Release) (releases.Contents, error) {
	known := map[string]releases.Contents{}
	return func(ctx context.Context, r releases.Release) (releases.Contents, error) {
		if c, ok := known[r.Version]; ok {
			return c, nil
		}
		c, err := in.src.Read(ctx, r)
		if err == nil {
			known[r.Version] = c
		}
		return c, err
	}
}

// byWay is the conversion to target. While target does not convert the data
// as it stands, the data goes by way of the highest release that does.
func byWay(ctx context.Context, in checkIn, read func(context.Context, releases.Release) (releases.Contents, error),
	list []releases.Release, target releases.Contents) (*conversion, error) {
	w := &conversion{Target: target, Extensions: anyExtension(in.lay)}
	data := in.running // the data is as this version writes it
	for releases.ValidVersion(data) && releases.Compare(data, target.Info.ConvertsFrom) < 0 {
		next := ""
		for _, r := range list {
			// One without a release.json converts nothing.
			if releases.Compare(r.Version, target.Version) >= 0 || releases.Compare(r.Version, data) <= 0 || !r.Described() {
				continue
			}
			c, err := read(ctx, r)
			var ref *releases.RefusedError
			if errors.As(err, &ref) {
				w.Code, w.ByWay = ref.Reason, nil
				return w, nil
			}
			if err != nil {
				return nil, err
			}
			if releases.Compare(c.Info.ConvertsFrom, data) <= 0 {
				next, w.ByWay = c.Version, append(w.ByWay, c)
				break
			}
		}
		if next == "" {
			w.Code, w.ByWay = dataTooOld, nil
			return w, nil
		}
		data = next
	}
	return w, nil
}

// anyExtension says whether an extension is installed, whether or not its
// manifest can be read.
func anyExtension(lay layout.Layout) bool {
	entries, err := os.ReadDir(lay.Extensions())
	if err != nil {
		return false
	}
	for _, e := range entries {
		if _, err := os.Stat(lay.ExtensionRecord(e.Name())); err == nil && extension.CheckName(e.Name()) == nil {
			return true
		}
	}
	return false
}

// conversionFound opens the notice of a release that waits for the user. An
// update run goes on with it (convert); the notice then stays until the
// version runs, whatever becomes of the update.
func (m *Module) conversionFound(w *conversion) {
	v := w.Target.Version
	if m.st.Waiting != v {
		m.endWaiting()
	}
	m.st.Waiting, m.st.WaitingMinimum = v, w.Target.Info.MinimumCompatible
	m.saveState() // first, so that a notice is never open unknown to it
	form := ""
	if w.Extensions {
		form = formExtensions
	}
	m.c.Emit(codeWaiting, events.Occurrence{Key: waitingKey(v), Form: form,
		Fields: map[string]string{"version": v, "reason": reasonConversion}})
}

// endWaiting closes the notice of the version that waits, if one does.
func (m *Module) endWaiting() {
	if m.st.Waiting == "" {
		return
	}
	m.c.Resolve(codeWaiting, "", waitingKey(m.st.Waiting))
	m.st.Waiting, m.st.WaitingMinimum = "", ""
	m.saveState()
}

// judgeWaiting closes the notice once no running part is below the version's
// minimum any more; the next check then takes it with the services running.
func (m *Module) judgeWaiting() {
	if m.st.Waiting != "" && !below(m.oldestPart(), m.st.WaitingMinimum) {
		m.endWaiting()
	}
}

func waitingKey(v string) string { return v + " " + reasonConversion }

// waiting is the version that waits for the user; "" when none does, or when
// it or a newer one runs by now.
func (m *Module) waiting() string {
	if m.st.Waiting == "" || releases.Compare(m.st.Waiting, m.c.Version()) <= 0 {
		return ""
	}
	return m.st.Waiting
}

// heldCheck carries out the check that waited for the keeper to say its
// version and what its services run.
func (m *Module) heldCheck() {
	switch {
	case !m.checkHeld:
	case m.asked != nil:
		m.checkHeld = false
		m.check(true)
	default:
		m.checkHeld = false
		m.scheduleCheck()
	}
}
