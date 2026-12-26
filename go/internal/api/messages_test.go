package api

import "testing"

func TestAJobThatIsWaitedForIsNamedInWords(t *testing.T) {
	t.Parallel()
	for job, want := range map[string]string{"login_renewal": "the login renewal to end", "backup": "the backup to end",
		"usage_read": "the usage reading to end", "switch": "the update on trial to end", "a_later_one": "the a later one to end"} {
		if got := JobEnd(job); got != want {
			t.Errorf("%s: %q, want %q", job, got, want)
		}
	}
}
