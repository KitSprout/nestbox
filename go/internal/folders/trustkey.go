package folders

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
)

// The trust key and the real path of a folder are worked out by fsx, which
// install uses as well.

func realPath(p string) (string, error) { return fsx.RealPath(p) }

// TrustQuery asks Claude Code, the program exe run with env, for its trust in
// a folder.
type TrustQuery func(ctx context.Context, exe string, env []string, dir string) (claudecli.Trust, error)

// WithTrustQuery replaces the question to Claude Code (tests).
func WithTrustQuery(f TrustQuery) Option { return func(o *Options) { o.trust = f } }

// trustKey is where the trust of a folder, given by its real path, is
// recorded: where Claude Code said when it was just asked (askTrust), else by
// its documented rule.
func (m *Module) trustKey(real string) (key string, trusted bool, err error) {
	if t, ok := m.trustSaid[real]; ok {
		return t.Root, t.Trusted, nil
	}
	key, err = fsx.TrustKey(real)
	return key, false, err
}

// askTrust asks Claude Code for its trust in the folder at real and runs then
// with the answer in trustSaid while it does. The command is not documented:
// without an answer the documented rule decides, and the log says so.
func (m *Module) askTrust(real string, then func()) {
	exe, env := "", []string(nil)
	for _, f := range append([]string{core.EntryFolder}, m.c.Facts().Folders()...) {
		if sp, ok := m.c.Facts().Spec(f); ok && sp.Exe != "" {
			exe, env = sp.Exe, sp.Env
			break
		}
	}
	ask := func(ctx context.Context) (claudecli.Trust, error) {
		if exe == "" {
			return claudecli.Trust{}, errors.New("no usable Claude Code")
		}
		t, err := m.opts.trust(ctx, exe, env, real)
		if err == nil {
			// Written as nestbox writes paths, on a disk that ignores case too.
			if r, rerr := realPath(t.Root); rerr == nil {
				t.Root = r
			}
			if t.Root != real && !under(real, t.Root) {
				err = errors.New("workspace-trust named a folder that does not hold this one")
			}
		}
		return t, err
	}
	worker(m.c, "trust_ask", ask, func(t claudecli.Trust, err error) {
		if err != nil {
			m.c.Log().Info("folders.trust", "Claude Code did not say where a folder's trust is recorded; its documented rule is followed",
				"reason", logx.CodeOf(err), "detail", err.Error())
		} else {
			m.trustSaid[real] = t
			defer delete(m.trustSaid, real)
		}
		then()
	})
}

// prepareAdd asks where the trust of the folder to be added goes, before the
// add is planned and stated.
func (m *Module) prepareAdd(r change.PlanRequest, done func()) {
	var ac AddContent
	if json.Unmarshal(r.Content, &ac) != nil || ac.Path == "" {
		done()
		return
	}
	abs, err := m.absolute(ac.Path, r.Caller)
	if err != nil {
		done()
		return
	}
	real, err := realPath(abs)
	if err != nil {
		done()
		return
	}
	m.askTrust(real, done)
}

// under reports whether path lies below dir.
func under(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !filepath.IsAbs(rel) && !hasDotDot(rel)
}

func hasDotDot(rel string) bool { return len(rel) >= 3 && rel[:3] == "../" }
