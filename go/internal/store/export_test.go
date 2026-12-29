package store

import "context"

// KeepAsReady makes d, with all it holds, the ready database for mods.
func KeepAsReady(d *DB, mods ...Module) error {
	b, err := serialize(context.Background(), d.sql)
	ready.Store(d.readyKey(mods), b)
	return err
}

// HasReady: a ready database is kept for mods in the form reader, written by version.
func HasReady(reader int, version string, mods ...Module) bool {
	d := &DB{form: reader, opts: Options{Version: version}}
	_, ok := ready.Load(d.readyKey(mods))
	return ok
}
