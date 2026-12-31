package outgoing

import (
	"strings"
	"testing"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

func TestWhoMayWriteIsSaidWithTheNameOfTheScheme(t *testing.T) {
	desk := extform.Sending{From: extform.Allowed{Folders: []string{"docs"}}, Subscribe: []manifest.Take{{Kind: manifest.TakesMessage, Label: []string{"it"}}},
		Inbox: &manifest.Inbox{Schemes: []manifest.Scheme{{Scheme: "ticket", Names: []string{"ticket", "tickets"}}}}}
	message := manifest.Thing{Kind: manifest.TakesMessage, Labels: []string{"it"}}
	for name, c := range map[string]struct {
		of  Asked
		to  string
		why string
	}{
		"a folder that may":                    {Asked{Thing: message, Session: true, Folder: "docs"}, "ticket:42", ""},
		"one that may not":                     {Asked{Thing: message, Session: true, Folder: "web"}, "ticket:42", "Sessions of web may not write to tickets through extension desk;"},
		"to the extension itself":              {Asked{Thing: message, Session: true, Folder: "web"}, "", "Sessions of web may not send to extension desk;"},
		"a person at a terminal":               {Asked{Thing: message, User: true}, "ticket:42", ""},
		"who writes nothing that it takes":     {Asked{Thing: manifest.Thing{Kind: manifest.TakesMessage}, User: true}, "ticket:42", "Extension desk takes only messages labelled it;"},
		"a reply to somebody else":             {Asked{Thing: manifest.Thing{Kind: manifest.TakesReply}, Session: true, Folder: "docs"}, "", "Extension desk takes no messages;"},
		"one to a message of its own is taken": {Asked{Thing: manifest.Thing{Kind: manifest.TakesReply}, Own: true}, "", ""},
	} {
		taken, why := c.of.Taken("desk", desk, c.to)
		if !strings.HasPrefix(why, c.why) || c.why == "" && why != "" || taken != (c.why == "" && !c.of.Own) {
			t.Errorf("%s: %v %q", name, taken, why)
		}
	}
}

func TestTheLimitOfATextIsTheLowerOneAndTheAdviceFitsWhereItGoes(t *testing.T) {
	in := &manifest.Inbox{MaxTextKB: 1, Schemes: []manifest.Scheme{{Scheme: "ticket", Names: []string{"ticket", "tickets"}}}}
	for name, c := range map[string]struct {
		size, host int
		in         *manifest.Inbox
		to, why    string
	}{
		"within both":           {1024, 64, in, "ticket:42", ""},
		"no limit":              {1 << 20, 0, nil, "", ""},
		"over the extension's":  {1025, 64, in, "ticket:42", "The message is 2 KB, over the 1 KB extension desk allows; a ticket elsewhere cannot read a file of this host, so shorten the message or split it."},
		"of the host's none":    {1025, 0, in, "", "The message is 2 KB, over the 1 KB extension desk allows; write the content to a file and send its path instead."},
		"over the host's alone": {3 << 10, 2, nil, "", "The message is 3 KB, over the 2 KB messaging.max_body_kb allows; write the content to a file and send its path instead."},
	} {
		if why := TooLarge(c.size, c.host, "desk", c.in, c.to); why != c.why {
			t.Errorf("%s: %q", name, why)
		}
	}
}
