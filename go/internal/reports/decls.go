package reports

import (
	"time"

	"nestbox/internal/core/reportdoc"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/settings"
)

// Name is the module's name; its tables are prefixed with it.
const Name = "reports"

// Fixed values.
const (
	// countTimeout bounds the count of the tokens for one report.
	//
	//nestbox:fixed report_read_timeout
	countTimeout = 5 * time.Minute
	// hourWait is how long an hour has to be over before its tokens are
	// given, so that every line of its calls is written.
	//
	//nestbox:fixed report_hour_wait
	hourWait = 10 * time.Minute
	// loginWait is how long a report waits for a read of the login.
	loginWait = 90 * time.Second
	// lateAfter is how long a report may be overdue before status marks it.
	//
	//nestbox:fixed report_late_after
	lateAfter = 24 * time.Hour
	// lookAgain is how long the module waits at most before it looks again, so
	// that a clock put right is noticed.
	lookAgain = time.Hour
	// clockSlack is how far a time may lie ahead before the clock counts as
	// having been wrong.
	clockSlack = time.Minute
	// askedSpan is the period of a report somebody asks for without since.
	askedSpan = 24 * time.Hour
)

var keyTokens = settings.Bool("report.tokens", true, decl.Host,
	settings.Confirm(decl.AtOnce),
	settings.Doc("Count the tokens used in the Claude Code folder nestbox uses, for the report an extension is given."),
	settings.Details("They are counted from Claude Code's transcripts, numbers only, and only when a report is made. They are "+
		"somewhat too low: requests Claude Code makes beside a conversation, such as reading a page, stand in no transcript."),
	settings.Example("false", "Leave the tokens out of the report."))

var migrations = []decl.Migration{
	{Version: 1, SQL: `
CREATE TABLE reports_host (id TEXT NOT NULL);
CREATE TABLE reports_progress (
	extension TEXT PRIMARY KEY,
	began INTEGER NOT NULL,
	until INTEGER NOT NULL,
	tokens INTEGER NOT NULL,
	due INTEGER NOT NULL,
	taken INTEGER NOT NULL,
	tries INTEGER NOT NULL,
	next INTEGER NOT NULL,
	reason TEXT NOT NULL
);`},
}

// Declare lists the module's declarations.
func (*Module) Declare(d *decl.Decl) {
	d.Noun("report", "The report of this host, which an extension can be given.")
	d.Key(keyTokens)
	d.Op(
		decl.Op{Name: extension.OpReport, Kind: decl.Query, Args: extension.ReportArgs{}, Reply: reportdoc.Report{},
			Doc: "Make the report of this host from a time on, as an extension is given it."},
		decl.Op{Name: extension.OpReportSend, Kind: decl.Action, Args: extension.ReportSendArgs{}, Reply: extension.ReportTried{},
			Doc: "Give an extension whose report is on the report of a period once, and answer how that ended; its interval goes on as it was."},
		decl.Op{Name: extension.OpReportTried, Kind: decl.Query, Args: extension.ReportTriedArgs{}, Reply: extension.ReportTried{},
			Doc: "Answer how the last try to give an extension its report ended, once none is under way."},
	)
	sinceFlag := decl.Flag{Name: "since", Value: "time", Doc: "from this time or this long ago on; a day without it"}
	d.Command(
		decl.Command{Name: "report", Brief: "show the report of this host", JSON: reportdoc.Report{},
			JSONNote: "This is what an extension with a report is given on standard input. Its form may still change in this version of " +
				"nestbox; `schema` then goes up. What a report has under a key replaces all that was kept of the same host under that key.",
			Examples: []decl.Example{
				{Line: "nestbox report", Doc: "See what an extension with a report would be given now."},
				{Line: "nestbox report --since 7d --json", Doc: "Write the report of the last seven days as JSON."},
			},
			Synopsis: "nestbox report [--since <time>]", Kind: decl.CommandQuery, Op: extension.OpReport, Group: "extensions",
			Render: render, Waiting: "Counting the tokens...", Flags: []decl.Flag{sinceFlag},
			Help: "Show the report of this host as an extension that asks for it is given it, and which extensions get it. Nothing is " +
				"sent.",
			Details: "The report holds this host's name, your user name, your accounts with e-mail address, organisation and plan, their " +
				"usage, the tokens used by hour, account and model, and each folder's days. It holds nothing of your conversations. " +
				"`report.tokens` turns the count of the tokens off, `nestbox extensions set` the report of one extension.\n\n" +
				"COST USD is an estimate of what the tokens would cost at the API's present prices, as Claude Code keeps them; it is no " +
				"bill. It reads - where the price of a call is not known."},
		decl.Command{Name: "report send", Brief: "give an extension a report again", JSON: extension.ReportTried{},
			Examples: []decl.Example{
				{Line: "nestbox report send ship --since 3d", Doc: "Give the extension ship the last three days again."},
			},
			Synopsis: "nestbox report send <extension> [--since <time>]", Kind: decl.CommandAction, Op: extension.OpReportSend,
			ArgFields: map[string]string{"extension": "extension"}, Group: "extensions", Render: renderSent,
			Waiting: "Giving it the report...", Flags: []decl.Flag{sinceFlag},
			Help: "Give an extension the report of a period once, for a receiver that lost what it had or to try an extension out.",
			Details: "The reports by the interval go on as they were. It is refused for an extension whose report is off.\n\n" +
				"The tokens are counted from the transcripts that are still there. Claude Code deletes old ones, after 30 days by default, " +
				"so an older period can come back smaller than it was, and the receiver then keeps the smaller figures."},
	)
	d.Table("reports_host", "reports_progress")
	d.Migration(migrations...)
}
