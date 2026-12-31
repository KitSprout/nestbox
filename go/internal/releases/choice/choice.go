// Package choice finds which release of nestbox a host comes to, and by which
// update: with its services running, or by a conversion. It reads what the releases
// sign about themselves, fetches no program and changes nothing.
package choice

import (
	"context"
	"errors"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/releases"
)

// In is what the choice goes by.
type In struct {
	Src     *releases.Source
	Running string
	Oldest  string // the lowest version of a running part; "" when none is known
	// Skip are the versions set aside: refused, bad or held. A refused one is passed over
	// only while the site has for it what it was refused with.
	Skip map[string]Aside
	// Extensions says whether an extension is installed; it is asked for a conversion
	// alone.
	Extensions func() bool
	// Want is the one version looked for, whatever the ones below it are; "" for the
	// highest.
	Want string
}

// The states of a version that is set aside.
const (
	Refused = "refused" // its content failed the verification
	Bad     = "bad"     // it did not run here
	Held    = "held"    // it runs, but something stands against its use
)

// Aside is a version set aside: its state, the reason, and for a refused one the mark
// of what the site had for it.
type Aside struct{ State, Reason, Mark string }

// isSet says whether nothing the site has changes what speaks against it.
func (a Aside) isSet() bool { return a.State == Bad || a.State == Held }

// out is what is found where the version set aside is the one that would be taken.
func (a Aside) out(version string, waits *Conversion) *Out {
	if a.State == Held {
		return &Out{Version: version, Outcome: api.OutcomeHeld, Reason: a.Reason, Waiting: waits}
	}
	return &Out{Version: version, Outcome: api.OutcomeBad, Waiting: waits}
}

// Out is what was found.
type Out struct {
	// Version is the release taken by itself, with the services running, and
	// Outcome what became of it, a word of coredecl's with its Reason; all ""
	// when only Waiting was found.
	Version, Outcome, Reason string
	Refused                  *releases.RefusedError
	// Take is the release to take by itself, whose outcome is not known yet.
	Take *releases.Contents
	// Waiting is the highest release when it needs a conversion.
	Waiting *Conversion
	// Gone: the version wanted is not on the site.
	Gone bool
}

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

// DataTooOld: the release does not convert this version's data, and no release
// between does.
const DataTooOld = "data_too_old"

// WayOut says what is done first where a conversion has a Code; page is where First is
// downloaded. The notice of that release, 'nestbox update' and 'nestbox install --version'
// say it in these words.
func (w *Conversion) WayOut(page func(version string) string) string {
	if w.Code == DataTooOld {
		return ByHand(w.First, page(w.First))
	}
	return ByInstall(w.First)
}

// ByInstall is the way out where a release on the way was refused: the choice of First
// reads no release above it, and First is verified.
func ByInstall(first string) string { return "run 'nestbox install --version " + first + "' first" }

// ByHand is the one where no release converts the data.
func ByHand(first, page string) string {
	return "download nestbox " + first + " from " + page + " and run its 'install' first"
}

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
		return Out{Outcome: api.OutcomeUpToDate}, nil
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
	var asideWaits *Out // the highest one that needs a conversion, where it is set aside
	for _, r := range list {
		if in.Want != "" && r.Version != in.Want {
			break
		}
		if releases.ValidVersion(in.Running) && releases.Compare(r.Version, in.Running) <= 0 {
			break
		}
		aside := in.Skip[r.Version]
		if aside.State == Refused && in.AsRefused(ctx, r, aside) {
			return Out{Version: r.Version, Outcome: api.OutcomeRefused, Reason: aside.Reason, Waiting: waits}, nil
		}
		c, err := read(ctx, r)
		if err != nil {
			out, err := RefusedOr(r, err)
			out.Waiting = waits
			return out, err
		}
		if in.converts(c) {
			switch {
			case waits != nil || asideWaits != nil: // only the highest counts
			case aside.isSet():
				asideWaits = aside.out(r.Version, nil)
			default:
				if waits, err = byWay(ctx, in, read, list, c); err != nil {
					return Out{}, err
				}
			}
			continue
		}
		if aside.isSet() {
			return *aside.out(r.Version, waits), nil
		}
		return Out{Version: r.Version, Take: &c, Waiting: waits}, nil
	}
	switch {
	case waits != nil:
		return Out{Waiting: waits}, nil
	case asideWaits != nil:
		return *asideWaits, nil
	}
	return Out{Version: list[0].Version, Outcome: api.OutcomeUpToDate}, nil
}

// AsRefused says whether the site still has for a refused release what it was refused
// with; so it does where that cannot be read now, which is told by the next check.
func (in In) AsRefused(ctx context.Context, r releases.Release, a Aside) bool {
	mark, err := in.Src.Mark(ctx, r)
	return err != nil || mark == a.Mark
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
	w := &Conversion{Target: target, Extensions: in.Extensions()}
	var versions []string
	at, known := map[string]releases.Release{}, map[string]releases.Contents{}
	for _, r := range list {
		if r.Described() { // one without a release.json converts nothing
			versions, at[r.Version] = append(versions, r.Version), r
		}
	}
	way, ok, err := Way(in.Running, *target.Info, versions, func(v string) (releases.Info, error) { // the data is as this version writes it
		c, err := read(ctx, at[v])
		if err != nil {
			return releases.Info{}, err
		}
		known[v] = c
		return *c.Info, nil
	})
	var ref *releases.RefusedError
	switch {
	case errors.As(err, &ref):
		w.Code, w.First = ref.Reason, target.Info.ConvertsFrom
	case err != nil:
		return nil, err
	case !ok:
		w.Code, w.First = DataTooOld, target.Info.ConvertsFrom
	default:
		for _, v := range way {
			w.ByWay = append(w.ByWay, known[v])
		}
	}
	return w, nil
}

// Way are the releases by way of which data as the version data writes it comes to target, in
// order; none where target converts it itself, and ok is false where there is no way. versions
// are the releases there are, the highest first, and read is what each declares.
func Way(data string, target releases.Info, versions []string, read func(version string) (releases.Info, error)) (way []string, ok bool, err error) {
	for releases.ValidVersion(data) && releases.Compare(data, target.ConvertsFrom) < 0 {
		next := ""
		for _, v := range versions {
			if releases.Compare(v, target.Version) >= 0 || releases.Compare(v, data) <= 0 {
				continue
			}
			in, err := read(v)
			if err != nil {
				return nil, false, err
			}
			if releases.Compare(in.ConvertsFrom, data) <= 0 {
				next = v
				break
			}
		}
		if next == "" {
			return nil, false, nil
		}
		way, data = append(way, next), next
	}
	return way, true, nil
}

// RefusedOr is the outcome of a release that failed verification; any other
// failure is the check's.
func RefusedOr(r releases.Release, err error) (Out, error) {
	var ref *releases.RefusedError
	if errors.As(err, &ref) {
		return Out{Version: r.Version, Outcome: api.OutcomeRefused, Reason: ref.Reason, Refused: ref}, nil
	}
	return Out{Version: r.Version}, err
}
