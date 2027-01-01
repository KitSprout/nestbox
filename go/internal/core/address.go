package core

import (
	"nestbox/internal/core/records"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

// Hosts are the names that this host has and had, the present one first.
func Hosts(c Core) []string {
	out := []string{c.Host()}
	_ = c.Tx(func(tx *store.Tx) error { out = records.Hosts(c, tx); return nil })
	return out
}

// Address is an address as a sentence of this host shows it, without the host's name.
func Address(c Core, address string) string { return textfmt.Address(Hosts(c), address) }
