package parties

import "testing"

// With no [[dispatch]] rule the key is unset, which a table shows as "-",
// the one form of an empty value.
func TestTheDispatchRulesDefaultIsUnset(t *testing.T) {
	t.Parallel()
	if got := keyDispatch.Default(); got != "unset" {
		t.Errorf("the default reads %q", got)
	}
}
