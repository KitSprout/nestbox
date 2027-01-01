# post-report

An example extension of Nestbox: with each reading of the usage it posts the report of this computer to an address you
choose. It is a
manifest and one shell script with `curl`, and beside them a small receiver in Python to try it with and to start from.

    examples/extensions/post-report/src/receiver.py serve    # in one terminal: receives until Ctrl+C
    nestbox extensions add examples/extensions/post-report   # in another: shows what goes out, asks for the address
    examples/extensions/post-report/src/receiver.py totals   # the tokens and their cost, by computer, account and model

The first report comes at once and covers the last seven days. The menu also offers a fixed interval instead. `nestbox report` shows what is in one, `nestbox
extensions` whether the last one was taken, and `nestbox report send post-report --since 7d` gives a period again.

| Setting | What it is |
| --- | --- |
| `url` | the address to post to |
| `token` | optional: a token the receiver asks for, sent as `Authorization: Bearer <token>` |

The report holds your accounts' e-mail addresses. The receiver listens on this computer only, unless you give it
`--listen`, and speaks http only: for other computers put a server with https before it (a reverse proxy), and use
`--token-file`.

The script and the receiver are programs of their own, and are tested without Nestbox, from this folder:

    python3 tests/test_post_report.py

[Writing an extension](../../../docs/extensions.md#the-report-of-this-computer) says what a report holds and how a
receiver keeps it.
