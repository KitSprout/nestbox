package bundle

import (
	"strings"
	"testing"
)

func TestMaskSecretsKeepsCommentsAndOtherKeys(t *testing.T) {
	in := "# the token is below\nname = \"x\"\nPassword='p'\nlist = [\"a\"]\nsecret_list = [\"a\", [\"b\"]]\nafter = 1\n"
	got, err := MaskSecrets(in)
	want := "# the token is below\nname = \"x\"\nPassword= \"[masked]\"\nlist = [\"a\"]\nsecret_list = \"[masked]\"\nafter = 1\n"
	if err != nil || got != want {
		t.Errorf("got:\n%s\nwant:\n%s\n%v", got, want, err)
	}
}

func TestMaskSecretsMasksEveryLineOfAMultiLineString(t *testing.T) {
	in := "token = \"\"\"\nfirst\nsecond\"\"\"\napi-key = '''one\ntwo'''\nkey = \"\"\"a\"\"\"\nafter = 1\n"
	got, err := MaskSecrets(in)
	want := "token = \"[masked]\"\napi-key = \"[masked]\"\nkey = \"\"\"a\"\"\"\nafter = 1\n"
	if err != nil || got != want {
		t.Errorf("got:\n%s\nwant:\n%s\n%v", got, want, err)
	}
}

func TestMaskSecretsFailsRatherThanKeepAPartOfASecret(t *testing.T) {
	for name, in := range map[string]string{
		"an open string":  "token = \"\"\"\nfirst\n",
		"an open list":    "secret = [\"a\",\n",
		"a line too long": "token = \"t\"\nnote = \"" + strings.Repeat("x", 2<<20) + "\"\npassword = \"p\"\n",
	} {
		if got, err := MaskSecrets(in); err == nil || got != "" {
			t.Errorf("%s: %v, got %.80q", name, err, got)
		}
	}
}
