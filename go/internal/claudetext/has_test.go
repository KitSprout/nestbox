package claudetext

import (
	"bytes"
	"testing"
	"time"
)

// What an answer or a file of Claude Code shows of its form: there, missing where it
// came whole without what is read, and untold for anything that has another cause.
func TestWhetherAnAnswerHasWhatIsRead(t *testing.T) {
	login := func(s string) Login { l, _ := ParseLogin([]byte(s)); return l }
	const whole = "Login method: Claude Max account\nSign-in ends: between 2026-12-28 and 2026-12-30\n"
	usage := func(s string) Has {
		a, _ := ParseUsage([]byte(`{"type":"control_response","response":` + s + `}`))
		return a.Has
	}
	records := func(s string) Has { return HasRecords(bytes.Split([]byte(s), []byte("\n"))) }
	for _, c := range []struct {
		what      string
		got, want Has
	}{
		{"an end", login(`{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":"2026-12-30T10:00:00Z"}`).HasEnds, HasIt},
		{"no field of an end", login(`{"loggedIn":true,"authMethod":"claude.ai"}`).HasEnds, HasNot},
		{"an end that is not known", login(`{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":null}`).HasEnds, HasUntold},
		{"no login", login(`{"loggedIn":false,"authMethod":"none","loginExpiresAt":null}`).HasEnds, HasUntold},
		{"no login and no field", login(`{"loggedIn":false,"authMethod":"none"}`).HasEnds, HasUntold},
		{"a login by a token", login(`{"loggedIn":true,"authMethod":"oauth_token"}`).HasAccount, HasUntold},
		{"an account", login(`{"loggedIn":true,"authMethod":"claude.ai","email":"a@example.com","orgId":"o"}`).HasAccount, HasIt},
		{"no address", login(`{"loggedIn":true,"authMethod":"claude.ai","orgId":"o"}`).HasAccount, HasNot},
		{"a login without an organization", login(`{"loggedIn":true,"authMethod":"claude.ai","email":"a@example.com"}`).HasAccount, HasUntold},
		{"an organization without its id", login(`{"loggedIn":true,"authMethod":"claude.ai","email":"a@example.com","orgName":"O"}`).HasAccount, HasNot},

		{"the early day", HasEarlyEnd([]byte(whole), true, time.UTC), HasIt},
		{"a text without it", HasEarlyEnd([]byte("Login method: Claude Max account\n"), true, time.UTC), HasNot},
		{"the same of a login without an end", HasEarlyEnd([]byte("Login method: Claude Max account\n"), false, time.UTC), HasUntold},
		{"an error in its place", HasEarlyEnd([]byte("Error: no network\n"), true, time.UTC), HasUntold},

		{"a record of a session", HasOpenSession([]byte(`{"sessionId":"s","status":"idle","messagingSocketPath":"/x"}`)), HasIt},
		{"one without a socket", HasOpenSession([]byte(`{"sessionId":"s","status":"idle"}`)), HasNot},
		{"one being written", HasOpenSession([]byte(`{"sessionId":"s","sta`)), HasUntold},

		{"prices", HasPrices([]byte(`{"additionalModelCostsCache":{"m":{"inputTokens":1,"outputTokens":2}}}`)), HasIt},
		{"prices in another form", HasPrices([]byte(`{"additionalModelCostsCache":{"m":{"in":1}}}`)), HasNot},
		{"a list of prices", HasPrices([]byte(`{"additionalModelCostsCache":[1]}`)), HasNot},
		{"a new host", HasPrices([]byte(`{"projects":{}}`)), HasUntold},
		{"none yet", HasPrices([]byte(`{"additionalModelCostsCache":{}}`)), HasUntold},
		{"no whole file", HasPrices([]byte(`{"additionalModel`)), HasUntold},

		{"a transcript with a title", records(`{"type":"x"}` + "\n" + `{"type":"ai-title","aiTitle":"T"}`), HasIt},
		{"one of other records", records(`{"kind":"x"}` + "\n" + `{"kind":"y"}`), HasNot},
		{"an empty one", records(""), HasUntold},
		{"no records at all", records("not JSON\n"), HasUntold},

		{"figures", usage(`{"subtype":"success","request_id":"usage","response":{"rate_limits_available":true,"rate_limits":{"limits":[]}}}`), HasIt},
		{"none for this login", usage(`{"subtype":"success","request_id":"usage","response":{"rate_limits_available":false}}`), HasIt},
		{"none this time", usage(`{"subtype":"success","request_id":"usage","response":{"rate_limits_available":true,"rate_limits":null}}`), HasIt},
		{"another answer", usage(`{"subtype":"success","request_id":"usage","response":{"limits":[]}}`), HasNot},
		{"a row in another form", usage(`{"subtype":"success","request_id":"usage","response":{"rate_limits_available":true,"rate_limits":{"limits":[{"percent":"x"}]}}}`), HasNot},
		{"a refusal", usage(`{"subtype":"error","request_id":"usage","error":"offline"}`), HasUntold},
		{"no answer", usage(`{"subtype":"success","request_id":"version","response":{}}`), HasUntold},
	} {
		if c.got != c.want {
			t.Errorf("%s: %d, want %d", c.what, c.got, c.want)
		}
	}
}
