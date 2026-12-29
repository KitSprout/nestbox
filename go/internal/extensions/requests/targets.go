package requests

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"nestbox/internal/extension"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/ack"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/store"
)

// noInbox refuses what only an inbox extension may ask.
func noInbox(x *extension.Installed) envelope.Answer {
	if slices.Contains(x.Manifest.Skipped, manifest.InboxCapability.Name) {
		return envelope.Answer{Error: envelope.Refuse(envelope.NotAllowed, "%s asks for %s", x.Name, manifest.SkippedText([]string{manifest.InboxCapability.Name}))}
	}
	return envelope.Answer{Error: envelope.Refuse(envelope.NotAllowed, "%s is no inbox extension: its manifest has no inbox", x.Name)}
}

// targets registers the targets of one scheme in place of the earlier ones. One that is
// wrong is left out and named; the others are registered.
func (s *service) targets(x *extension.Installed, a *envelope.Targets, answer func(envelope.Answer)) {
	if x.Manifest.Inbox == nil {
		answer(noInbox(x))
		return
	}
	scheme, ok := x.Manifest.Inbox.Scheme(a.Scheme)
	if !ok {
		answer(envelope.Answer{Error: envelope.Refuse(envelope.BadArguments, "scheme is %q, which is none of the manifest's inbox.schemes", a.Scheme)})
		return
	}
	list, out := TargetsOf(scheme, a.Targets)
	err := s.c.Tx(func(tx *store.Tx) error { return s.x.SetTargets(tx, x.Name, scheme.Scheme, list) })
	if err != nil {
		s.c.Log().WarnErr("extensions.targets", logx.Code(err, "db_write"), "the targets of an extension could not be kept", "extension", x.Name)
		answer(envelope.Answer{Error: envelope.Refuse(envelope.Internal, "the targets could not be kept; the ones before stay")})
		return
	}
	s.c.Log().Info("extensions.targets", "an extension registered its targets", "extension", x.Name, "scheme", scheme.Scheme, "targets", len(list), "left_out", len(out))
	answer(envelope.Answer{Of: &envelope.Registered{LeftOut: out}})
}

// TargetsOf are the targets of the list that can be registered, by the names as they are
// compared, and those that cannot with the reason. Folders count for a scheme that has them.
func TargetsOf(scheme manifest.Scheme, list []envelope.Target) (targets []extension.Target, out []envelope.LeftOut) {
	seen := map[string]bool{}
	for _, t := range list {
		name, err := manifest.TargetName(t.Name)
		if err == nil && seen[name] {
			err = errors.New("the name is there twice; the first counts")
		}
		var folders []string
		if scheme.Folders && err == nil {
			for _, f := range t.Folders {
				if strings.TrimSpace(f) == "" || strings.ContainsFunc(f, unicode.IsControl) {
					err = errors.New("one of its folders has no name, or one of more than a line")
				}
				folders = append(folders, f)
			}
		}
		if err != nil {
			out = append(out, envelope.LeftOut{Name: t.Name, Reason: err.Error()})
			continue
		}
		seen[name] = true
		targets = append(targets, extension.Target{Scheme: scheme.Scheme, Name: name, Title: oneLine(t.Title), Folders: folders})
	}
	return targets, out
}

// progress keeps how far a message for a target has come on the other side.
func (s *service) progress(x *extension.Installed, a *envelope.Progress, answer func(envelope.Answer)) {
	if x.Manifest.Inbox == nil {
		answer(noInbox(x))
		return
	}
	handed := false
	err := s.c.Tx(func(tx *store.Tx) (err error) {
		handed, err = s.x.Progressed(tx, x.Name, a.MessageID, a.State, ack.Cut(strings.Join(strings.Fields(plain(a.Note)), " ")))
		return err
	})
	switch {
	case err != nil:
		s.c.Log().WarnErr("extensions.progress", logx.Code(err, "db_write"), "how far a message has come could not be kept", "extension", x.Name)
		answer(envelope.Answer{Error: envelope.Refuse(envelope.Internal, "how far the message has come could not be kept")})
	case !handed:
		answer(envelope.Answer{Error: envelope.Refuse(envelope.NotFound, "no message %s was handed to %s for one of its targets", a.MessageID, x.Name)})
	default:
		answer(envelope.Answer{})
	}
}
