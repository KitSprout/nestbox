package coredecl

import (
	"database/sql"
	"fmt"

	"nestbox/internal/decl"
	"nestbox/internal/store"
)

// convertServices counts the holds and the waiting actions, whose services the
// tables' own migration names by kind and name. A restart that waited for a new
// version of Claude Code or of nestbox goes: the switch that converts the data
// restarts every service, with the versions of now.
var convertServices = decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"holds", "waits"},
	Run: func(c decl.Conversion) error {
		for _, table := range []string{"holds", "waits"} {
			var n int
			if err := c.Tx().QueryRow(`SELECT count(*) FROM ` + table).Scan(&n); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
			c.Count(table, n)
		}
		gone, err := versionWaits(c.Tx())
		if err != nil {
			return fmt.Errorf("waits: %w", err)
		}
		for _, folder := range gone {
			c.Changed("waits", folder, "A restart that waited for a new version is dropped: the update restarts every service.", false)
		}
		if _, err := c.Tx().Exec(`DELETE FROM waits WHERE module IN ('claudever', 'selfupdate')`); err != nil {
			return fmt.Errorf("waits: %w", err)
		}
		return nil
	}}

// versionWaits are the folders of the actions that waited for the modules of the
// versions, one for each action.
func versionWaits(tx *sql.Tx) ([]string, error) {
	rows, err := tx.Query(`SELECT folder FROM waits WHERE module IN ('claudever', 'selfupdate') ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var folder string
		if err := rows.Scan(&folder); err != nil {
			return nil, err
		}
		out = append(out, folder)
	}
	return out, rows.Err()
}
