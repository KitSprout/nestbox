package claudecheck

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/decl"
)

func TestOnlyWhatIsSurelyNotThereIsLacking(t *testing.T) {
	t.Parallel()
	option := Need{Capability: "start_options", Item: "--x", Key: "folder.service.extra_flags", Folder: "web"}
	keeps := Need{Capability: "keep_environment", Key: "entry.create_session"}
	for name, c := range map[string]struct {
		found Finding
		need  Need
		lacks bool
	}{
		"an option of the help":       {Finding{Capability: "start_options", Result: Yes, By: decl.FoundByHelp, Detail: []string{"--name", "--x"}}, option, false},
		"one that is not":             {Finding{Capability: "start_options", Result: Yes, By: decl.FoundByHelp, Detail: []string{"--name"}}, option, true},
		"of a help that lacks others": {Finding{Capability: "start_options", Result: No, By: decl.FoundByHelp, Detail: []string{"--x"}}, option, false},
		"no answer":                   {Finding{Capability: "start_options", Result: Unknown}, option, false},
		"nothing found":               {Finding{}, option, false},
		"a text":                      {Finding{Capability: "keep_environment", Result: Yes, By: decl.FoundByText}, keeps, false},
		"a text that is not there":    {Finding{Capability: "keep_environment", Result: No, By: decl.FoundByText}, keeps, true},
		"a file not read":             {Finding{Capability: "keep_environment", Result: Unknown}, keeps, false},
	} {
		if got := Lacking([]Need{c.need}, In([]Finding{c.found})); (len(got) == 1) != c.lacks {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestWhatIsLackingIsSaidOnce(t *testing.T) {
	t.Parallel()
	x := func(folder string) Need {
		return Need{Capability: "start_options", Item: "--x", Key: "folder.service.extra_flags", Folder: folder}
	}
	for want, lacking := range map[string][]Need{
		"": nil,
		"it lacks the start option --x, which folder.service.extra_flags of web needs":                                                  {x("web")},
		"it lacks the start option --x, which folder.service.extra_flags of web (and 1 more) needs (and 1 more that the settings need)": {x("web"), {Capability: "keep_environment", Key: "entry.create_session"}, x("docs")},
		"it lacks the permission mode wild, which entry.permission_mode needs":                                                          {{Capability: "permission_mode", Item: "wild", Key: "entry.permission_mode"}},
		"it lacks the start option --name, which nestbox needs":                                                                         {{Capability: "start_options", Item: "--name"}},
	} {
		if got := Lacks(lacking); got != want {
			t.Errorf("%q\nnot %q", got, want)
		}
	}
}

// A version that lacks what is needed is verified, and an install says what is
// lacking and what needs it.
func TestAnInstallTakesNoVersionThatLacksWhatIsNeeded(t *testing.T) {
	t.Parallel()
	v := mustVersion(t, "2.1.347")
	exe := program(t, claudetext.KeepEnvironment, claudetext.ConsentKey, claudetext.HostPointer)
	for name, c := range map[string]struct {
		ctl   fakeControl
		needs []Need
		says  string
	}{
		"nothing lacking":        {fakeControl{Version: "2.1.347", Auth: loggedIn}, Always(), ""},
		"an option of nestbox's": {fakeControl{Version: "2.1.347", Auth: loggedIn, HelpOmit: []string{"--capacity "}}, Always(), "is not used: it lacks the start option --capacity, which nestbox needs"},
		"no method of the login": {fakeControl{Version: "2.1.347", Auth: map[string]any{"loggedIn": true}}, Always(), "whether anyone is logged in, which nestbox needs"},
		"a mode": {fakeControl{Version: "2.1.347", Auth: loggedIn}, []Need{{Capability: "permission_mode", Item: "wild", Key: "entry.permission_mode"}},
			"it lacks the permission mode wild, which entry.permission_mode needs"},
		"an error for a status": {fakeControl{Version: "2.1.347", Auth: loggedIn, AuthExit: 2}, nil, "failed verification"},
	} {
		err := Usable(context.Background(), newTestCLI(t, c.ctl), exe, v, c.needs)
		if (err == nil) != (c.says == "") || err != nil && !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	_, err := Examine(context.Background(), newTestCLI(t, fakeControl{Version: "2.1.347", Auth: loggedIn}), exe+".gone", v, nil)
	if err == nil || errors.Is(err, ErrUnverified) || errors.Is(err, claudecli.ErrNoAnswer) {
		t.Errorf("a program file that cannot be read: %v", err)
	}
}
