# relay

An example inbox extension of Nestbox: it carries the inbox's messages to people elsewhere and brings theirs back. A
real one talks to a server; this one uses a shared folder that stands in for it, so that both sides can be read and
written by hand. It is a manifest and one Python program: a background service with a channel, and no command of its own.

    mkdir -p ~/relay                                    # the shared folder
    nestbox extensions add examples/extensions/relay    # shows what it carries, asks for its settings

The menu asks for the shared folder and how often to look at it, 30 seconds unless you change it. `Sends messages to`
says into which folders people's messages may go, `Claude can send it messages` which folders' sessions may write to
people through it, and `Gets these events` which events of Nestbox it is told of.

- **People.** The other side lists them in `people.json`: `[{"name": "amy", "title": "Amy"}, {"name": "bob"}]`. The
  service registers the list with the request `targets` when its channel opens and when the list changes.
  `nestbox inbox targets` then lists `person:amy` and `person:bob`.
- **Writing to a person.** A session writes with the inbox's own tool, `inbox_send` with `to` `person:amy`. The service
  gets the message as an `item` on its channel, keeps it at once as `out/<id>.json`, with its title where it has one,
  and acknowledges it. It says `delivered` with the request `progress` once it is there, and passes on what the other side writes to
  `progress/<id>.json`, such as `{"state": "read"}`. The sending session sees it with `inbox_sent_status`.
- **A person's message.** The other side writes `in/<any name>.json`: `{"from": "amy", "sender": {"title": "Amy",
  "device": "laptop"}, "title": "...", "text": "...", "to": "notes", "id": "its own id"}`; only `from` and `text` are
  needed. The service writes it into the inbox with the request `send`; a folder that it may not write to is left out and the
  message written again, with a line saying so, so that none is lost. The file then goes to `in/done`, or to `in/refused`
  where the inbox will never take it, such as one without a text. When the inbox takes no more for now, the rest waits for
  the next look. With `reply_to`, the id of a message sent to that person from this computer, it is their answer to it; if
  that message was deleted meanwhile, the answer is written again without `reply_to`, with a line saying so.
- **Answers and states.** A session's `inbox_reply` to a person's message comes as another file in `out/`, with the
  sender and their own id of the message in `source_msg_id`, such as `amy/its own id`. Each new state of a person's message in the inbox (unclaimed,
  unread, read, expired or deleted) is one line of `states.log`.
- **Events of Nestbox.** That a folder's service is down or a login ends soon, and that it is over, is one line of
  `events.log` each.

The extension relays and nothing more: who is shown how, the states and the delivery into conversations are the
inbox's.

The program is tested without Nestbox, from this folder, with a stand-in at the other end of its channel:

    python3 tests/test_relay.py
