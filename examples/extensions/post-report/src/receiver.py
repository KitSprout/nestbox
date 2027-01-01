#!/usr/bin/env python3
"""A small receiver of nestbox's reports, to start from.

    receiver.py serve [--port 8765] [--listen 127.0.0.1] [--file reports.db] [--token-file <file>]
    receiver.py totals [--file reports.db]

It keeps what the reports of any number of computers hold in one SQLite file. The one rule: what a report has under a key
replaces all that was kept of the same computer under that key. So a report that comes twice changes nothing, and one that
is given again corrects what was there. It needs Python 3.8 and nothing else.
"""
import argparse
import hmac
import http.server
import json
import socketserver
import sqlite3
import sys

# The key of a row, by the part it is in. An hour of tokens is one: all its rows go together.
KEYS = {'accounts': ('account',), 'usage': ('account', 'read_at'), 'tokens': ('hour',), 'folder_days': ('folder', 'day')}
LIMIT = 32 << 20  # bytes of one report; a week of a busy computer is under 100 KB


def open_file(path):
    db = sqlite3.connect(path)
    db.execute('CREATE TABLE IF NOT EXISTS hosts (id TEXT PRIMARY KEY, until TEXT, host TEXT)')
    db.execute('CREATE TABLE IF NOT EXISTS kept (host TEXT, part TEXT, key TEXT, line TEXT)')
    db.execute('CREATE INDEX IF NOT EXISTS kept_key ON kept (host, part, key)')
    return db


def current(report):
    """A report in the form of now: the envelope that an extension is given, or what `nestbox report --json` prints. One of
    a computer whose nestbox is older names an account by its login, and is read as well."""
    if report.get('type') == 'report' and report.get('protocol') == 2 or report.get('schema') == 2:
        return report
    if report.get('kind') != 'report' or report.get('schema') != 1:
        raise ValueError('not a report in the form this receiver knows')
    report = dict(report, accounts=report['logins'])
    for part in ('accounts', 'usage', 'tokens'):
        report[part] = dict(report[part], rows=[dict(row, account=row['login']) for row in report[part]['rows']])
    return report


def keep(db, report):
    """Keeps one report, whole or not at all."""
    report = current(report)
    host = report['host']['id']
    with db:
        db.execute('INSERT INTO hosts VALUES (?, ?, ?) ON CONFLICT (id) DO UPDATE SET until = excluded.until, host = excluded.host '
                   'WHERE excluded.until >= until', (host, report['until'], json.dumps(report['host'])))
        for part, names in KEYS.items():
            # A part that is off or could not be read has no rows, and what was kept stays.
            rows = {}
            for row in report[part]['rows']:
                rows.setdefault(json.dumps([row[n] for n in names]), []).append(row)
            for key, lines in rows.items():
                db.execute('DELETE FROM kept WHERE host = ? AND part = ? AND key = ?', (host, part, key))
                db.executemany('INSERT INTO kept VALUES (?, ?, ?, ?)', [(host, part, key, json.dumps(line)) for line in lines])


def account(row):
    return row['account'] if 'account' in row else row['login']


def totals(db):
    """The calls, the tokens, the estimate of their cost and the calls in rows without one, by computer, account and model."""
    hosts = {h: json.loads(doc)['name'] for h, doc in db.execute('SELECT id, host FROM hosts')}
    emails = {}
    # A file of an earlier receiver has the accounts under 'logins', and names each by its login.
    for (line,) in db.execute("SELECT line FROM kept WHERE part IN ('logins', 'accounts') ORDER BY part DESC"):
        row = json.loads(line)
        emails[account(row)] = row['email'] or account(row)
    out = {}
    for host, line in db.execute("SELECT host, line FROM kept WHERE part = 'tokens'"):
        row = json.loads(line)
        key = (hosts[host], emails.get(account(row), account(row) or 'unknown'), row['model'])
        have = out.setdefault(key, [0] * 7)
        for i, n in enumerate((row['calls'], row['input'], row['output'], row['cache_write_5m'] + row['cache_write_1h'], row['cache_read'])):
            have[i] += n
        cost = row.get('cost_usd')  # null where a price was not known; a report of an older nestbox has none
        if cost is None:
            have[6] += row['calls']
        else:
            have[5] += cost
    return sorted(out.items())


class Server(http.server.ThreadingHTTPServer):
    def server_bind(self):
        # Python's own asks for the name of the address, which takes half a minute where nothing answers for it.
        socketserver.TCPServer.server_bind(self)
        self.server_name, self.server_port = self.server_address[:2]


def server(address, path, token=''):
    class Handler(http.server.BaseHTTPRequestHandler):
        def do_POST(self):
            size = int(self.headers.get('Content-Length') or 0)
            if token and not hmac.compare_digest((self.headers.get('Authorization') or '').encode(), ('Bearer ' + token).encode()):
                return self.end(401, 'the token is not the one this receiver has')
            if not 0 < size <= LIMIT:
                return self.end(413, 'no report, or one too large')
            db = open_file(path)
            try:
                keep(db, json.loads(self.rfile.read(size)))
            except (ValueError, KeyError, TypeError, AttributeError) as e:
                return self.end(400, 'not a report: %s' % e)
            finally:
                db.close()
            self.end(204, '')

        def end(self, code, text):
            body = text.encode()
            self.send_response(code)
            if code != 204:
                self.send_header('Content-Type', 'text/plain; charset=utf-8')
                self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    return Server(address, Handler)


def main(argv):
    p = argparse.ArgumentParser(description='Receive and keep the reports of nestbox.')
    sub = p.add_subparsers(dest='command', required=True)
    serve = sub.add_parser('serve', help='receive reports until Ctrl+C')
    serve.add_argument('--port', type=int, default=8765)
    serve.add_argument('--listen', default='127.0.0.1', help='the address to listen on; only this computer without it')
    serve.add_argument('--token-file', help='a file with the token every report has to come with')
    show = sub.add_parser('totals', help='show the tokens and their cost by computer, account and model')
    for s in (serve, show):
        s.add_argument('--file', default='reports.db')
    a = p.parse_args(argv)
    if a.command == 'totals':
        for (host, account, model), n in totals(open_file(a.file)):
            cost = 'about %.2f USD' % n[5] + (', %d calls without a cost' % n[6] if n[6] else '')
            print('%s  %s  %s  %d calls, %d input, %d output, %d cache write, %d cache read, %s' % (host, account, model, *n[:5], cost))
        return
    token = ''
    if a.token_file:
        with open(a.token_file, encoding='utf-8') as f:
            token = f.read().strip()
        if not token:
            sys.exit('error: the token file is empty')
    s = server((a.listen, a.port), a.file, token)
    print('Receiving at http://%s:%d/report' % s.server_address[:2], flush=True)
    try:
        s.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == '__main__':
    main(sys.argv[1:])
