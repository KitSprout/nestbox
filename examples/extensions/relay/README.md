# relay

An example inbox extension of Nestbox: it carries the inbox's messages to people elsewhere and brings theirs back. A
real one talks to a server; this one uses a shared folder that stands in for it, so that both sides can be read and
written by hand. It is a manifest and one Python program, with a background service and no command of its own.

    mkdir -p ~/relay                                    # the shared folder
    nestbox extensions add examples/extensions/relay    # shows what it carries, asks for its settings

The menu asks for the shared folder. `Claude can send it messages` says which folders' sessions may write to people
through it.

- **People.** The other side lists them in `people.json`, `{"people": [{"name": "amy", "title": "Amy", "folders":
  ["docs"]}]}`. The service registers the list with `nestbox api people` at its start and when the list changes; it
  looks at the folder every 30 seconds. `nestbox inbox targets` then lists `person:amy` and `person:amy/docs`.
- **Writing to a person.** A session writes with the inbox's own tool, `inbox_send` with `to` `person:amy`. Nestbox
  hands the message to the extension, which keeps it at once as `out/<id>.json` and ends. The service says
  `delivered` with `nestbox api progress` once it is there, and passes on what the other side writes to
  `progress/<id>.json`, such as `{"state": "read"}`. The sending session sees it with `inbox_sent_status`.
- **A person's message.** The other side writes `in/<any name>.json`: `{"person": {"name": "amy", "title": "Amy",
  "device": "laptop"}, "title": "...", "text": "...", "to": "notes", "id": "its own id"}`; `title` can be left out. The
  service writes it into the inbox with `nestbox api send` and the field `person`; a folder that is not there is left
  out and the message written again, with a line saying so, so that none is lost. With `reply_to`, the id of a message sent to that person from this
  host, it is their answer to it.
- **Answers and states.** A session's `inbox_reply` to a person's message comes as another file in `out/`, with the
  person's own id of the message in `source_msg_id`. Each change of a person's message's state in the inbox (read,
  expired or deleted) is one line of `states.log`.

The extension relays and nothing more: who is shown how, the states and the delivery into conversations are the
inbox's.

The program is tested without Nestbox, from this folder, with a stand-in for `nestbox api`:

    python3 tests/test_relay.py
