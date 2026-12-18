package ccsettings

import (
	"errors"
	"testing"
)

func fileContent(scope Scope, path, data string) Content {
	c := Content{File: File{Scope: scope, Path: path}}
	if data != "" {
		c.Exists, c.Data = true, []byte(data)
	}
	return c
}

func TestASandboxInTheLocalFileIsInEffectFromThatFile(t *testing.T) {
	t.Parallel()
	e := Combine([]Content{
		fileContent(Local, "/p/.claude/settings.local.json", `{"sandbox":{"enabled":true}}`),
		fileContent(User, "/h/.claude/settings.json", `{"sandbox":{"enabled":false}}`)}, nil, "")
	s := Sandbox(e)
	if !s.InEffect || s.Source != "/p/.claude/settings.local.json" || s.CanBypass || s.Unknown {
		t.Fatalf("sandbox %+v", s)
	}
}

func TestWithNoSandboxTheServiceCarriesTheBypassMark(t *testing.T) {
	t.Parallel()
	e := Combine([]Content{fileContent(User, "/h/s.json", `{"model":"x"}`)}, nil, "")
	if s := Sandbox(e); s.InEffect || !s.CanBypass || s.Unknown {
		t.Fatalf("sandbox %+v", s)
	}
}

func TestADenyRuleOnTheCommandToolTakesTheMarkAway(t *testing.T) {
	t.Parallel()
	for _, rule := range []string{"Bash", "Bash(*)"} {
		e := Combine([]Content{
			fileContent(Shared, "/p/s.json", `{"permissions":{"deny":["`+rule+`"]}}`)}, nil, "")
		if s := Sandbox(e); s.CanBypass {
			t.Errorf("%s: the commands are not reachable, so no mark: %+v", rule, s)
		}
	}
	e := Combine([]Content{
		fileContent(Shared, "/p/s.json", `{"permissions":{"deny":["Bash(rm *)"]}}`)}, nil, "")
	if s := Sandbox(e); !s.CanBypass {
		t.Errorf("a deny rule on some commands leaves the rest open: %+v", s)
	}
}

func TestUnreadableManagedSettingsLeaveItUnknown(t *testing.T) {
	t.Parallel()
	e := Combine([]Content{fileContent(User, "/h/s.json", `{}`)}, errors.New("denied"), "")
	if s := Sandbox(e); !s.Unknown || s.CanBypass || s.InEffect {
		t.Fatalf("sandbox %+v", s)
	}
	e = Combine([]Content{fileContent(User, "/h/s.json", `{"sandbox":{"enabled":true}}`)},
		errors.New("denied"), "")
	if s := Sandbox(e); !s.InEffect || s.Unknown {
		t.Fatalf("a sandbox some readable level turns on is in effect: %+v", s)
	}
}
