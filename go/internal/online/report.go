package online

import (
	"nestbox/internal/clock"
	"nestbox/internal/core/reportdoc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// reportPart gives the folders' days a report's period touches.
func (m *Module) reportPart(p reportdoc.Period, out *reportdoc.Parts) {
	if !m.recording() {
		out.FolderDays = reportdoc.NotKept[reportdoc.FolderDay]()
		return
	}
	m.settleAll() // today's row is up to date
	var rows []reportdoc.FolderDay
	err := m.c.Tx(func(tx *store.Tx) error {
		days, err := queryDays(tx, clock.Calendar(m.c.Now()), `day_end > ? AND day_start < ? ORDER BY day_start, folder, day`,
			p.Since.UnixMilli(), p.Until.UnixMilli())
		for _, d := range days {
			rows = append(rows, reportdoc.FolderDay(d))
		}
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("online.report", logx.Code(err, "db_read"), "the folders' days could not be read for a report")
		out.FolderDays = reportdoc.NotRead[reportdoc.FolderDay]("db_read")
		return
	}
	out.FolderDays = reportdoc.Given(rows)
}
