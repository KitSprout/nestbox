# perf

Compares how long Nestbox's programs take, from the start of the process to its end, in the working tree and in an
earlier version: the hooks and the tool process Claude Code waits for, and the commands a person waits for. Run it by
hand on Linux or a Mac, before a release and when a change may have made something slower. It is not part of the gate
or of GitHub Actions: their machines are shared, and the same program there differs from itself by more than what is
looked for here.

```
cd tools/perf
go run .                      # the working tree against the newest release tag
go run . --against v0.2.4     # against another version
go run . --runs 1000          # more runs of each case on each side (default 200)
go run . --json /tmp/a.json   # where the figures go (default build/perf/latest.json, which is never committed)
```

It takes about a minute on a fast Linux machine. Leave the machine alone meanwhile. Exit codes: 0 measured, 1 not
measured, 2 usage error; whether something is slower does not change the code.

It touches no installed Nestbox, uses no Claude login and no usage: each version runs in a temporary home of the
integration layer, with the stand-in Claude Code. Start it from a plain terminal. In a Claude Code session the warden
may take its commands for the session's own.

## How it measures

- **Three hosts side by side**: the old version, the working tree, and the working tree a second time. What the two
  equal ones differ by is the noise of the run, shown as `same version`.
- **The same build for both**: from source, as a release is built (`CGO_ENABLED=0`, `-trimpath`, `-s -w`), with only the
  link-time switch added that lets the integration layer steer its hosts. The old version's files are taken out of
  git into a temporary folder; the repository gets no worktree.
- **Every executable is a copy**: a file as the linker wrote it starts about 0.4 ms slower than its copy.
- **One run at a time, shuffled**: every round runs each case once on each host in a new order, so what else the
  machine does meets all alike.
- **As Claude Code starts them**: the hooks run with the command line of the plugin each version wrote, inside the
  stand-in's session, where the warden takes them for real ones. The run fails if a trace line says it did not.
- A case the old version does not have (a newer command) is measured and marked `not in <version>`.

## Reading the table

`old` and `new` are the median (p50) and the time 95 of 100 runs stay under (p95), in milliseconds; `change` is new
less old, of the medians. A case is marked `slower` only when it is all of

- 10% slower,
- 1 ms slower, since nobody notices less, and
- further off than the two hosts of the same version are from each other.

Every difference is printed, marked or not: with `--against` an older release, small ones that added up over several
versions show. Below about 10 ms the 1 ms decides alone.

`logs` reads the host's whole log files, which grow during the run, so it is slower with more runs. A version with cases
the other does not have also writes more records, and its `logs` can be marked `slower` for that alone: before looking
for a cause in the program, run both versions' `nestbox logs` on a copy of the same log files.

The hosts are kept up by `TestHostsForComparingVersions` in `go/internal/app/integration/`, which only this program
runs. The tool's own tests start no host: `cd tools/perf && go test ./...`.
