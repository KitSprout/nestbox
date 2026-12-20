package bundle

import "testing"

func TestMaskSecretsKeepsCommentsAndOtherKeys(t *testing.T) {
	in := "# the token is below\nname = \"x\"\nPassword='p'\nlist = [\"a\"]\nsecret_list = [\"a\", [\"b\"]]\nafter = 1\n"
	got := MaskSecrets(in)
	want := "# the token is below\nname = \"x\"\nPassword= \"[masked]\"\nlist = [\"a\"]\nsecret_list = \"[masked]\"\nafter = 1\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}
