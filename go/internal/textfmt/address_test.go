package textfmt

import "testing"

func TestAnAddressOfThisHostIsShownWithoutItsNameAndAnyOtherAsItIs(t *testing.T) {
	hosts := []string{"studio", "attic"} // attic is an earlier name
	for address, want := range map[string]string{
		"studio/web/1": "web/1", "attic/web/1": "web/1", "studio/web": "web", "attic/web": "web",
		"studio/studio/1": "studio/1", "studio": "studio", "studio/": "studio/", "": "",
		"shed/web/1": "shed/web/1", "shed/web": "shed/web", "shed/studio/1": "shed/studio/1", "studio-2/web/1": "studio-2/web/1",
		"extension:ci": "extension:ci", "person:amy/docs": "person:amy/docs", "cse_1": "cse_1", "terminal": "terminal",
	} {
		if got := Address(hosts, address); got != want {
			t.Errorf("%q is shown as %q, want %q", address, got, want)
		}
	}
	if got := Address(nil, "studio/web/1"); got != "studio/web/1" {
		t.Errorf("without a known host: %q", got)
	}
}

func TestAStreamShowsAddressesOfItsHostWithoutTheName(t *testing.T) {
	var none *Out
	if got := none.Address("studio/web/1"); got != "studio/web/1" {
		t.Errorf("no stream: %q", got)
	}
	o := New(nil, Plain, 0)
	o.OfHost("studio", "attic")
	for address, want := range map[string]string{"studio/web/1": "web/1", "attic/web/1, reverting chg-8AAA": "web/1, reverting chg-8AAA", "terminal": "terminal", "": ""} {
		for name, s := range map[string]*Out{"it": o, "a plain one for the same host": o.Plain(nil)} {
			if got := s.Address(address); got != want {
				t.Errorf("%s shows %q as %q, want %q", name, address, got, want)
			}
		}
	}
}

func TestEachAddressOfAListIsShownWithoutTheHostAndItsTitleStays(t *testing.T) {
	got := AddressList([]string{"studio"}, "studio/web/1 (Fix docs, studio/web (new)), shed/web/2, studio/docs/3, studio/web/4 (web/4)")
	if want := "web/1 (Fix docs, studio/web (new)), shed/web/2, docs/3, web/4"; got != want {
		t.Errorf("%q, want %q", got, want)
	}
}
