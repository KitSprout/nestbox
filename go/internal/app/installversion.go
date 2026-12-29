package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/extensions/disk"
	"nestbox/internal/extform"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions"
)

// installSite is the site from which `nestbox install --version` fetches: the official
// one, in the tests' own build the stand-in that its variables name and never the
// official one.
func installSite(getenv func(string) string, test bool, clk clock.Clock) (*releases.Source, error) {
	var cfg releases.Config
	reach := download.ClientConfig{Clock: clk}
	if base, repo, key, ok := nestboxSiteOf(getenv); test && ok {
		cfg.Repo, cfg.APIBase, cfg.DownloadBase, cfg.Keys = repo, base, base, append(cfg.Keys, key)
		reach.AllowHTTP = true
	} else if !test {
		keys, err := releases.BuiltinKeys()
		if err != nil {
			return nil, err
		}
		cfg.Keys = keys
	}
	if len(cfg.Keys) == 0 {
		return nil, logx.Code(errors.New("this build has no release key, by which a release is verified"), api.ReasonNoKey)
	}
	client, err := download.NewClient(reach)
	if err != nil {
		return nil, err
	}
	cfg.Client = client
	return releases.New(cfg)
}

// installClaudeSite is the site that an install fetches Claude Code from: the official one,
// or in the test build the stand-in that the variables name.
func installClaudeSite(getenv func(string) string, test bool, lay layout.Layout, clk clock.Clock) (*download.Source, error) {
	cfg, ok := claudeSiteOf(getenv)
	if !test || !ok {
		return download.Official(lay, clk, nil)
	}
	cfg.Layout, cfg.Clock = lay, clk
	return download.New(cfg)
}

// installFormsFor looks at the forms of the data on this host for a program that reads
// each up to the number in reads; a form that it does not name it does not use. What it
// converts the data by, its release says.
func installFormsFor(lay layout.Layout) func(context.Context, map[string]int) (config.DataForms, error) {
	return func(_ context.Context, reads map[string]int) (config.DataForms, error) {
		var newer, older []config.DataForm
		by := "" // the settings do not say who wrote them
		for _, f := range hostForms(lay) {
			up, uses := reads[f.Name]
			switch d := (config.DataForm{Name: f.Label, Have: f.Form, Reads: up}); {
			case f.Problem != "":
				return config.DataForms{}, errors.New(f.Label + ": " + f.Problem)
			case !f.Present || !uses:
			case f.Form > up:
				newer = append(newer, d)
				by = cmp.Or(f.WrittenBy, by)
			case f.Form < up:
				older = append(older, d)
			}
		}
		switch {
		case len(newer) > 0:
			return config.DataForms{State: config.DataTooNew, Forms: newer, By: by}, nil
		case len(older) > 0:
			return config.DataForms{State: config.DataOlder, Forms: older}, nil
		}
		return config.DataForms{}, nil
	}
}

// installBack is what a way back to an earlier version goes by on this host: the forms
// of the stored data, the saved copies and the versions in use.
func installBack(lay layout.Layout) func(context.Context) (goback.In, error) {
	return func(ctx context.Context) (goback.In, error) {
		in := goback.In{InUse: switchlog.Versions{Nestbox: linkedVersion(lay), Extensions: map[string]string{}}}
		formats := programFormats(programDecls())
		for _, f := range hostForms(lay) {
			if f.Name == switchlog.FormatSet && f.Problem != "" {
				continue // a list that cannot be read counts where a copy is needed
			}
			if f.Problem != "" {
				return in, errors.New(f.Label + ": " + f.Problem)
			}
			if f.Present {
				// The copy's own list goes with the copy.
				goes := f.Name == switchlog.FormatSet || slices.ContainsFunc(formats, func(d decl.Format) bool { return d.Name == f.Name && d.Copied })
				in.Forms = append(in.Forms, goback.Form{Name: f.Name, Have: f.Form, InCopy: goes})
			}
		}
		names, err := switchlog.SetNames(lay)
		if err != nil {
			return in, err
		}
		for _, name := range names {
			l, err := switchlog.ReadList(lay.BackupSet(name))
			in.Copies = append(in.Copies, goback.Copy{Name: name, List: l, Err: err})
		}
		rows, unread := installedExtensions(lay, anyReader)
		for name, r := range rows {
			in.InUse.Extensions[name] = r.Version // "" for one in a folder of the user's
			if r.Version == "" && r.Source.Kind != extform.FromFolder {
				in.InUse.Extensions[name] = "(version not known)"
			}
		}
		in.InUse.ClaudeCode, err = claudeInUse(ctx, lay)
		if err = errors.Join(unread, err); err != nil {
			err = &config.ExtensionsUnread{Err: err} // the way back is there all the same
		}
		return in, err
	}
}

// waysOut says what the user can do about the database that a later version wrote.
func waysOut(lay layout.Layout, env layout.Env, n *store.NewerError, log *logx.Logger) string {
	kept, err := keptCopy(lay, n.WrittenBy)
	if err != nil {
		log.WarnErr("core.start", logx.Code(err, "copies_unread"), "it is not known whether a saved copy of the data is there that this version reads")
	}
	return goback.Newer{By: n.WrittenBy, Running: version, Database: lay.DB(), Kept: kept, Newest: true, Platform: env == layout.HAAddon}.WaysOut()
}

// keptCopy says whether this program could go back from the version by to a saved copy of
// the data that it reads.
func keptCopy(lay layout.Layout, by string) (bool, error) {
	in, err := installBack(lay)(context.Background())
	if unread := (*config.ExtensionsUnread)(nil); err != nil && !errors.As(err, &unread) {
		return false, err
	}
	in.From, in.To = by, releases.Declared(version, "")
	way, err := goback.Find(in)
	if no := (*goback.RefusedError)(nil); errors.As(err, &no) && no.Code == goback.CodeDataTooNew {
		return false, nil
	}
	return err == nil && way.Copy != nil, err
}

// claudeInUse is the version of Claude Code that the services run, by the database; ""
// where it is not recorded.
func claudeInUse(ctx context.Context, lay layout.Layout) (version string, err error) {
	db, err := store.OpenReadOnly(lay.DB(), anyReader)
	if errors.Is(err, store.ErrMissing) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer db.Close()
	err = db.Tx(ctx, func(tx *store.Tx) error {
		version, err = versions.ClaudeInUse(tx.Tx)
		return err
	})
	return version, err
}

// checkExtensions has the program exe check each installed extension, or those named in
// versions, at the version given there.
func checkExtensions(lay layout.Layout, clk clock.Clock) func(context.Context, string, map[string]string) ([]placing.Resting, error) {
	return func(ctx context.Context, exe string, versions map[string]string) ([]placing.Resting, error) {
		rows, err := installedExtensions(lay, anyReader)
		if err != nil {
			return nil, &config.ExtensionsUnread{Err: err}
		}
		if len(rows) == 0 {
			return nil, nil
		}
		says, err := placing.ReadExe(ctx, clk, exe)
		if err != nil {
			return nil, err
		}
		h := manifest.ThisHost(version)
		h.LookPath = func(name string) (string, error) { return name, nil } // that program looks itself
		var installed []placing.Installed
		for _, name := range slices.Sorted(maps.Keys(rows)) {
			r := rows[name]
			if v, there := versions[name]; there {
				if r.Version = v; v != "" {
					r.Source.Kind, r.Unread = extform.FromGit, "" // the version fetched then
				}
			} else if versions != nil {
				continue
			}
			installed = append(installed, disk.Look(lay, h, name, r).Found())
		}
		host := placing.Host{Layout: lay, Clock: clk, Check: placing.CheckedBy, NameTaken: manifest.NameTaken}
		return host.Resting(ctx, exe, installed, says.Words), nil
	}
}

// installAfterEnv tells an install what the install of another program did before it went
// on with this one (outcome.After, as JSON).
const installAfterEnv = "NESTBOX_INSTALL_AFTER"

// takeAfter is what the variable says, which no process that this one starts is to see.
func takeAfter() *outcome.After {
	text := os.Getenv(installAfterEnv)
	_ = os.Unsetenv(installAfterEnv)
	var a outcome.After
	if json.Unmarshal([]byte(text), &a) != nil || a.Switch == "" {
		return nil
	}
	return &a
}

// goOnWith goes on with the install of another program in the place of this process.
func goOnWith(own *outcome.Own, opts cli.SetupOptions) error {
	var env []string
	if own.After != nil {
		b, err := json.Marshal(own.After)
		if err != nil {
			return err
		}
		env = append(env, installAfterEnv+"="+string(b))
	}
	return becomes(own.Exe, installArgs(opts), env...)
}

// installArgs is the command line of an install that goes on by another program.
func installArgs(opts cli.SetupOptions) []string {
	args := []string{"install"}
	if opts.Entry != "" {
		args = append(args, "--entry", opts.Entry)
	}
	if opts.JSON {
		args = append(args, "--json")
	}
	return args
}
