// Package choice finds which release of nestbox a host comes to, and by which
// update: with its services running, or by a conversion. It reads what the releases
// sign about themselves, fetches no program and changes nothing.
package choice

import (
	"context"
	"errors"
	"slices"

	"nestbox/internal/core/installed"
	"nestbox/internal/releases"
)

// In is what the choice goes by.
type In struct {
	Src     *releases.Source
	Exts    installed.Files // the installed extensions
	Running string
	Oldest  string            // the lowest version of a running part; "" when none is known
	Skip    map[string]string // version -> its state, for refused and bad versions
	Want    string            // the one version looked for; "" for the highest
}

// Out is what was found.
type Out struct {
	// Version is the release taken by itself, with the services running, and
	// Outcome what became of it; both "" when only Waiting was found.
	Version, Outcome string
	Refused          *releases.RefusedError
	// Take is the release to take by itself, whose outcome is not known yet.
	Take *releases.Contents
	// Waiting is the highest release when it needs a conversion.
	Waiting *Conversion
	// Gone: the version wanted is not on the site.
	Gone bool
}

// The states of a version that the choice passes over or stops at, as they are
// stored in selfupdate_versions.
const (
	StateBad     = "bad"     // failed its trial; never tried again
	StateRefused = "refused" // failed verification; not fetched again
)

// The outcomes of a check that the choice gives; the nestbox part has the others.
const (
	OutcomeCurrent = "current" // no newer release
	OutcomeRefused = "refused" // the newest release failed verification
	OutcomeBad     = "bad"     // the newest release failed its trial before
)

// Conversion is a release that this host does not come to with its services
// running: some part of nestbox that runs here is below its
// minimum_compatible. All services stop for the switch, and the data is
// converted.
type Conversion struct {
	Target releases.Contents
	// ByWay are the releases that convert the data before the target does, in
	// order, where the target does not convert this version's data itself.
	ByWay []releases.Contents
	// Code is why the switch cannot be made: DataTooOld, or why a release it
	// would go by way of was refused; "" when it can.
	Code string
	// First is, with a Code, the version to go to first by hand: the oldest one
	// whose data the target converts.
	First string
	// Extensions says whether an extension is installed.
	Extensions bool
}

const (
	// DataTooOld: the release does not convert this version's data, and no
	// release between does.
	DataTooOld = "data_too_old"
	// ReasonConversion is why a release waits for the user.
	ReasonConversion = "conversion"
)

// converts says whether this host comes to the release c only by a
// conversion.
func (in In) converts(c releases.Contents) bool {
	return Below(in.Oldest, c.Info.MinimumCompatible)
}

// Below says whether a host whose oldest running part is of version oldest
// is below a release's minimum; one where no part's version is known is.
func Below(oldest, minimum string) bool {
	return oldest == "" || releases.Compare(oldest, minimum) < 0
}

// Find is the work of a check. It finds the highest release this host
// comes to with its services running, and the highest one of all when that
// needs a conversion; which it is, the release.json says, and no executable is
// fetched for it. A refused release is never passed over for a lower
// one.
func Find(ctx context.Context, in In) (Out, error) {
	list, err := in.Src.List(ctx)
	if errors.Is(err, releases.ErrNoRelease) {
		return Out{Outcome: OutcomeCurrent}, nil
	}
	if err != nil {
		return Out{}, err
	}
	if in.Want != "" {
		list = slices.DeleteFunc(list, func(r releases.Release) bool { return releases.Compare(r.Version, in.Want) > 0 })
		if len(list) == 0 || list[0].Version != in.Want {
			return Out{Gone: true}, nil
		}
	}
	read := in.reader()
	var waits *Conversion
	badWaits := ""
	for _, r := range list {
		if releases.ValidVersion(in.Running) && releases.Compare(r.Version, in.Running) <= 0 {
			break
		}
		state := in.Skip[r.Version]
		if state == StateRefused {
			return Out{Version: r.Version, Outcome: OutcomeRefused, Waiting: waits}, nil
		}
		c, err := read(ctx, r)
		if err != nil {
			out, err := RefusedOr(r, err)
			out.Waiting = waits
			return out, err
		}
		if in.converts(c) {
			switch {
			case waits != nil || badWaits != "": // only the highest counts
			case state == StateBad:
				badWaits = r.Version
			default:
				if waits, err = byWay(ctx, in, read, list, c); err != nil {
					return Out{}, err
				}
			}
			continue
		}
		if state == StateBad {
			return Out{Version: r.Version, Outcome: OutcomeBad, Waiting: waits}, nil
		}
		return Out{Version: r.Version, Take: &c, Waiting: waits}, nil
	}
	switch {
	case waits != nil:
		return Out{Waiting: waits}, nil
	case badWaits != "":
		return Out{Version: badWaits, Outcome: OutcomeBad}, nil
	}
	return Out{Version: list[0].Version, Outcome: OutcomeCurrent}, nil
}

// reader reads what a release signs about itself, each release once.
func (in In) reader() func(context.Context, releases.Release) (releases.Contents, error) {
	known := map[string]releases.Contents{}
	return func(ctx context.Context, r releases.Release) (releases.Contents, error) {
		if c, ok := known[r.Version]; ok {
			return c, nil
		}
		c, err := in.Src.Read(ctx, r)
		if err == nil {
			known[r.Version] = c
		}
		return c, err
	}
}

// byWay is the conversion to target. While target does not convert the data
// as it stands, the data goes by way of the highest release that does.
func byWay(ctx context.Context, in In, read func(context.Context, releases.Release) (releases.Contents, error),
	list []releases.Release, target releases.Contents) (*Conversion, error) {
	w := &Conversion{Target: target, Extensions: len(in.Exts.Found()) > 0}
	data := in.Running // the data is as this version writes it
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
				w.Code, w.First, w.ByWay = ref.Reason, target.Info.ConvertsFrom, nil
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
			w.Code, w.First, w.ByWay = DataTooOld, target.Info.ConvertsFrom, nil
			return w, nil
		}
		data = next
	}
	return w, nil
}

// RefusedOr is the outcome of a release that failed verification; any other
// failure is the check's.
func RefusedOr(r releases.Release, err error) (Out, error) {
	var ref *releases.RefusedError
	if errors.As(err, &ref) {
		return Out{Version: r.Version, Outcome: OutcomeRefused, Refused: ref}, nil
	}
	return Out{Version: r.Version}, err
}
