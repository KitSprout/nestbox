package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/store"
)

// installForms looks at the forms of the data on this host for install. The
// data is of the version bin/nestbox names, since that link moves only with
// the data; one before the oldest version this program converts from is too
// old, also where its forms have the same numbers.
func installForms(lay layout.Layout) func(context.Context) (config.DataForms, error) {
	return func(context.Context) (config.DataForms, error) {
		forms := hostForms(lay)
		if those := forms.TooNew(); len(those) > 0 {
			by := ""
			for _, f := range those {
				if f.WrittenBy != "" {
					by = f.WrittenBy
				}
			}
			return config.DataForms{State: config.DataTooNew, Forms: dataFormsOf(those), By: by}, nil
		}
		first := ConvertsFrom()
		if those := forms.TooOld(); len(those) > 0 {
			for _, f := range those {
				if f.NeverConverted() {
					why := &store.OlderError{WrittenBy: f.WrittenBy, Form: f.Form, Reader: f.Reads, Data: lay.Data}
					return config.DataForms{State: config.DataTooOld, Why: why.Error()}, nil
				}
			}
			return config.DataForms{State: config.DataTooOld, Forms: dataFormsOf(those), By: first}, nil
		}
		for _, f := range forms {
			if f.Problem != "" {
				return config.DataForms{}, fmt.Errorf("%s: %s", f.Label, f.Problem)
			}
		}
		if forms.NeedConversion() {
			if v := linkedVersion(lay); releases.ValidVersion(v) && releases.ValidVersion(first) && releases.Compare(v, first) < 0 {
				return config.DataForms{State: config.DataTooOld, By: first}, nil
			}
			return config.DataForms{State: config.DataOlder}, nil
		}
		return config.DataForms{}, nil
	}
}

func dataFormsOf(those decl.HostForms) []config.DataForm {
	var out []config.DataForm
	for _, f := range those {
		out = append(out, config.DataForm{Name: f.Name, Have: f.Form, Reads: f.Reads})
	}
	return out
}

// linkedVersion is the version whose program bin/nestbox names, "" for none.
func linkedVersion(lay layout.Layout) string {
	link, err := os.Readlink(lay.Bin())
	if err != nil {
		return ""
	}
	v := filepath.Base(filepath.Dir(link))
	if lay.NestboxExe(v) != link {
		return ""
	}
	return v
}

// installSetSize is how many bytes the copy made before a conversion holds.
func installSetSize(lay layout.Layout) func(context.Context) (int64, error) {
	return func(context.Context) (int64, error) { return dataSetSize(lay) }
}

// dataSetSize is installSetSize for the warden too, which looks before an
// update that converts.
func dataSetSize(lay layout.Layout) (int64, error) {
	s := &switching{lay: lay, clk: clock.Real(), version: version, decls: programDecls()}
	files, err := s.dataFiles()
	if err != nil {
		return 0, err
	}
	var size int64
	for _, p := range files {
		if fi, err := os.Stat(s.place(p)); err == nil {
			size += fi.Size()
		}
	}
	for _, p := range []string{databasePath, databasePath + "-wal"} {
		if fi, err := os.Stat(s.place(p)); err == nil {
			size += fi.Size()
		}
	}
	return size, nil
}

// installSettings are the settings install works with before it converts
// anything: those in force on this host, read in their earlier form too, and
// the defaults where they cannot be read.
func installSettings(lay layout.Layout) *settings.Set {
	reg, err := programRegistry()
	if err != nil {
		return nil
	}
	copies, raw, err := confirmedFiles(lay)
	if err == nil {
		for _, m := range []map[settings.File][]byte{copies, raw} {
			for f, b := range m {
				for form, ferr := settings.FormatOf(b); ferr == nil && form < settings.FormatVersion; form, ferr = settings.FormatOf(b) {
					if form == 0 {
						form = 1
					}
					next, _, cerr := settings.Convert(f, b, form)
					if cerr != nil {
						break
					}
					b = next
				}
				m[f] = b
			}
		}
		if set, _ := reg.ParseOver(copies, raw); set != nil {
			return set
		}
	}
	set, _ := reg.Parse(nil)
	return set
}

// keeperProcs are the processes that the state of the keeper that bin/nestbox
// names tells of; none where it cannot be read.
func keeperProcs(lay layout.Layout) stopping.KeeperProcs {
	st, err := statefile.ReadOf(lay, linkedVersion(lay))
	if err != nil {
		return stopping.KeeperProcs{}
	}
	ref := func(r statefile.ProcRef) stopping.ProcRef {
		return stopping.ProcRef{PID: r.PID, PGID: r.PGID, Start: r.Start, Run: r.Run}
	}
	out := stopping.KeeperProcs{Services: map[ipc.Service]stopping.ProcRef{}}
	if st.Warden != nil {
		w := ref(*st.Warden)
		out.Warden = &w
	}
	for svc, r := range st.Services {
		out.Services[svc] = ref(r)
	}
	return out
}
