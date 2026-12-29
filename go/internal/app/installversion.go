package app

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/extension"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/setup"
	"nestbox/internal/setup/outcome"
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

// installFormsFor looks at the forms of the data on this host for a program that reads
// each up to the number in reads; a form that it does not name it does not use. What it
// converts the data by, its release says.
func installFormsFor(lay layout.Layout) func(context.Context, map[string]int) (setup.DataForms, error) {
	return func(_ context.Context, reads map[string]int) (setup.DataForms, error) {
		var newer, older []setup.DataForm
		for _, f := range hostForms(lay) {
			up, uses := reads[f.Name]
			switch d := (setup.DataForm{Name: f.Label, Have: f.Form, Reads: up}); {
			case f.Problem != "":
				return setup.DataForms{}, errors.New(f.Label + ": " + f.Problem)
			case !f.Present || !uses:
			case f.Form > up:
				newer = append(newer, d)
			case f.Form < up:
				older = append(older, d)
			}
		}
		switch {
		case len(newer) > 0:
			return setup.DataForms{State: setup.DataTooNew, Forms: newer, By: linkedVersion(lay)}, nil
		case len(older) > 0:
			return setup.DataForms{State: setup.DataOlder, Forms: older}, nil
		}
		return setup.DataForms{}, nil
	}
}

// checkExtensions has the program exe check each installed extension.
func checkExtensions(lay layout.Layout, clk clock.Clock) func(context.Context, string) ([]placing.Resting, error) {
	return func(ctx context.Context, exe string) ([]placing.Resting, error) {
		rows, err := installedExtensions(lay)
		if err != nil {
			return nil, &setup.ExtensionsUnread{Err: err}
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
			installed = append(installed, extension.Look(lay, h, name, rows[name]).Found())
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
