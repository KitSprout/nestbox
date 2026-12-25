# jobs

An example extension of Nestbox that receives and sends messages. In a conversation you say "ask jobs to run build";
Claude sends `build` to the extension, Nestbox runs its program, that runs the script `build` from a folder you chose,
and how it ended comes back as the answer. It is a manifest and one shell script, and has no command of its own.

    mkdir -p ~/jobs                                    # your scripts: each a file that can be run
    nestbox extensions add examples/extensions/jobs    # shows what it sends and gets, asks for its settings

The menu asks where the scripts are and which folders it sends messages to. Choose the folders you will ask it from, and
set `Its messages come into conversations` to `At the next turn`: then an answer comes into the conversation that asked
when you next speak there. Without that it waits in the inbox, for `nestbox inbox` or until you ask Claude for it.
`Claude can send it messages` says from which folders it may be asked at all.

- A message is the name of one script in that folder and nothing else; for any other text the answer lists the names.
- An answer holds the exit code, the time taken and the end of the output. The whole output is kept for a month in the
  extension's data folder.
- One script runs at a time, and after 30 minutes it is asked to end; other messages wait their turn. A script that
  runs while Nestbox restarts can go on by itself, without that limit and beside the next one.
- **A script is started once for a message**, also when Nestbox is restarted meanwhile and hands the message over again:
  the answer is then sent again, or says that the script was started before. To run it again, send a new message.

A script of yours that runs by itself can send with the same extension, for example from cron:

    0 2 * * *  "$HOME/bin/backup" || "$HOME/.local/bin/nestbox" api send --from jobs --text "The backup failed"

With more than one folder chosen, name one with `--to <folder>`.

The program is tested without Nestbox, from this folder, with a stand-in for `nestbox api send`:

    sh tests/test.sh

[Writing an extension](../../../docs/extensions.md#messages) describes both directions.
