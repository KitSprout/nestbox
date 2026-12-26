package changes

import (
	"encoding/json"
	"fmt"

	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

// convertTexts brings the settings files' texts that the database holds to
// the form of the files: those of the direct edits, one that still waits among
// them, and the confirmed ones of before.
var convertTexts = decl.Converter{Format: store.FormatName, From: 1,
	Converts: []string{"changes.content", "changes_snapshots.content"},
	Run: func(c decl.Conversion) error {
		if err := eachText(c, "changes.content", `SELECT id, content FROM changes WHERE kind = ?`, []any{KindDirectEdit},
			`UPDATE changes SET content = ? WHERE id = ?`, func(text string) (string, error) {
				var dc directContent
				if err := json.Unmarshal([]byte(text), &dc); err != nil {
					return "", err
				}
				if dc.Content == "" { // the revert of an edit holds its keys alone
					return text, nil
				}
				b, err := settings.Convert([]byte(dc.Content), 1)
				if err != nil {
					return "", err
				}
				dc.Content, dc.Hash = string(b), hashOf(b)
				out, err := json.Marshal(dc)
				return string(out), err
			}); err != nil {
			return err
		}
		return eachText(c, "changes_snapshots.content", `SELECT rowid, content FROM changes_snapshots`, nil,
			`UPDATE changes_snapshots SET content = ? WHERE rowid = ?`, func(text string) (string, error) {
				b, err := settings.Convert([]byte(text), 1)
				return string(b), err
			})
	}}

// eachText writes each text that query gives with its key as next makes it. A
// text that next cannot take stays as it is and is recorded.
func eachText(c decl.Conversion, what, query string, args []any, update string, next func(string) (string, error)) error {
	rows, err := c.Tx().Query(query, args...)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	type text struct {
		key  any
		text string
	}
	var all []text
	for rows.Next() {
		var t text
		if err := rows.Scan(&t.key, &t.text); err != nil {
			rows.Close()
			return fmt.Errorf("%s: %w", what, err)
		}
		all = append(all, t)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	for _, t := range all {
		out, err := next(t.text)
		if err != nil {
			c.Changed(what, keyText(t.key), "Its settings file does not read and stays in the former form: "+err.Error()+".", false)
			continue
		}
		if _, err := c.Tx().Exec(update, out, t.key); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	return nil
}

func keyText(k any) string {
	if b, ok := k.([]byte); ok {
		return string(b)
	}
	return fmt.Sprint(k)
}
