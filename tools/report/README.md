# report

Writes one HTML page about how Nestbox does on this host: whether the folders were reachable and anything was lost
(use), how long the hooks and commands take (speed), what Nestbox takes of memory, processor and disk (resources), and
the last run of every test (tests). Each of the four is `good`, `take a look` or `not measured yet`, with one sentence
of why. Run it by hand on Linux or a Mac; it is not part of the gate or of GitHub Actions.

```
cd tools/report
go run .                 # the last 7 days, into build/report/nestbox.html, whose path it prints
go run . --days 30       # further back
go run . --out ~/a.html  # another file
```

Exit codes: 0 written, 1 not written, 2 usage error. A source that is missing does not stop it: that part says
`not measured yet`, and both the page and the command say what is missing.

The page is one file that needs nothing from the network, and nothing is sent anywhere. It names the host and its
folders: look at it before giving it to someone. The installed Nestbox is only asked and its files only read.

## Where the figures come from

| Part | Source |
| --- | --- |
| time online, restarts, events | the installed `nestbox`: `folders states`, `folders history`, `events` |
| hook signals | `logs/hooks/` in the data location |
| time of each command and hook | `build/perf/latest.json`, written by `cd tools/perf && go run .` |
| requests the running Nestbox answered | `nestbox diag perf` |
| memory and processor time | the hourly records in `logs/warden*.jsonl`; versions from 0.3.0 write them |
| disk | the files of the data location |
| tests | `build/gate/tests.json`, written by `cd tools/gate && go run . all` |

`--nestbox`, `--data`, `--perf` and `--tests` name others. The report begins where the folders' record begins when
that is later than the days asked for.

## When something needs a look

| Part | It needs a look when |
| --- | --- |
| use | less than 99% of the time online, an unplanned restart, a hook signal lost, or an event still open |
| speed | a hook takes over 100 ms in 5 of 100 runs, or `tools/perf` marked a case `slower` |
| resources | the warden and the keeper take over 150 MB together, the warden over 2% of one core, or its memory on the last day is half as much again as on the first, and 20 MB more |
| tests | a test failed, or a package, or all tests together, used 90% of the time budget or more |

The time a folder was turned off, or the host or Nestbox was not running, counts neither as online nor as offline. A
hook signal that was kept in a file until the warden read it is not lost; the page says how many of those had no answer
in time from a warden that was running. One refused because it came from a Claude Code that Nestbox does not keep is
not counted as lost either.

The limits are constants at the top of `judge.go`. The page's script only draws: every figure, sentence and judgement
is made in Go and tested there: `cd tools/report && go test ./...`.
