These stream-json samples are reconstructed, not captured: they follow the
documented shape of the /usage report (usage_report on the assistant message
that delivers /usage, its rate_limits.limits rows) and a check on Claude Code
2.1.323 that returned a weekly_all row and a Fable-scoped weekly row resetting
at the same time, with num_turns 0 and total_cost_usd 0; the ids and figures
are made up. How a rate-limited /usage, a changed format and a model turn
really look has not been seen; replace these with real output, de-identified,
once a machine shows them.

usage-report-2.1.328.jsonl follows the shape Claude Code 2.1.328 printed, with
made-up ids, figures and times: a session row beside the two weekly ones,
fractional reset times, and a result line whose "type" comes last.
