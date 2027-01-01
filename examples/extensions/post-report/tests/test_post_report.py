"""Tests of the script and the receiver together, without nestbox:

    python3 tests/test_post_report.py
"""
import copy
import json
import http.server
import os
import subprocess
import sys
import tempfile
import threading
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
SRC = os.path.join(HERE, '..', 'src')
sys.path.insert(0, SRC)
import receiver  # noqa: E402


def tokens(hour, account, calls):
    return {'hour': hour, 'account': account, 'model': 'large', 'calls': calls, 'input': 1, 'output': 10 * calls, 'cache_write_5m': 1,
            'cache_write_1h': 2, 'cache_read': 100, 'cost_usd': 0.25 * calls}


def ok(rows):
    return {'state': 'ok', 'reason': None, 'rows': rows}


REPORT = {
    'protocol': 2, 'type': 'report', 'id': 'rep-1', 'since': '2026-12-01T09:00:00Z', 'until': '2026-12-01T11:12:00Z', 'every': '1h', 'time_zone': 'UTC',
    'host': {'id': 'a1', 'name': 'laptop', 'system': 'macos', 'user': 'dana', 'nestbox': '0.5.0', 'claude_code': '2.1.352',
             'login': {'login': 'default', 'account': 'aaaa1111', 'state': 'valid', 'expires': {'earlier': None, 'later': None}}},
    'accounts': ok([{'account': 'aaaa1111', 'email': 'dana@example.com', 'organization': None, 'plan': 'Claude Max'}]),
    'usage': ok([{'account': 'aaaa1111', 'login': 'default', 'plan': 'Claude Max', 'read_at': '2026-12-01T09:10:00Z', 'state': 'ok', 'reason': None, 'quotas': []}]),
    'tokens': ok([tokens('2026-12-01T09:00:00Z', 'aaaa1111', 2), tokens('2026-12-01T10:00:00Z', None, 3)]),
    'folder_days': ok([]),
}


class PostReport(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.file = os.path.join(self.dir.name, 'reports.db')

    def serve(self, token=''):
        s = receiver.server(('127.0.0.1', 0), self.file, token)
        t = threading.Thread(target=s.serve_forever)
        t.start()
        self.addCleanup(lambda: (s.shutdown(), t.join(), s.server_close()))
        return 'http://127.0.0.1:%d/report' % s.server_address[1]

    def send(self, url, report, token=None):
        env = {'PATH': os.environ['PATH'], 'NESTBOX_EXT_SET_URL': url}
        if token is not None:
            env['NESTBOX_EXT_SECRET_TOKEN'] = os.path.join(self.dir.name, 'token')
            with open(env['NESTBOX_EXT_SECRET_TOKEN'], 'w', encoding='utf-8') as f:
                f.write(token)
        text = report if isinstance(report, str) else json.dumps(report)
        return subprocess.run([os.path.join(SRC, 'send.sh')], input=text, env=env, capture_output=True, text=True)

    def calls(self):
        db = receiver.open_file(self.file)
        try:
            return {(host, account): n[0] for (host, account, _), n in receiver.totals(db)}
        finally:
            db.close()

    def test_a_report_that_comes_twice_or_again_counts_nothing_twice(self):
        url = self.serve()
        for _ in range(2):
            r = self.send(url, REPORT)
            self.assertEqual((r.returncode, r.stderr), (0, ''))
        self.assertEqual(self.calls(), {('laptop', 'dana@example.com'): 2, ('laptop', 'unknown'): 3})
        # Given again once the account is known, the hour stands under it alone.
        again = copy.deepcopy(REPORT)
        again['tokens']['rows'][1]['account'] = 'aaaa1111'
        self.assertEqual(self.send(url, again).returncode, 0)
        self.assertEqual(self.calls(), {('laptop', 'dana@example.com'): 5})

    def test_a_part_that_could_not_be_read_takes_nothing_away_and_computers_are_apart(self):
        url = self.serve()
        self.send(url, REPORT)
        later = copy.deepcopy(REPORT)
        later['tokens'] = {'state': 'unknown', 'reason': 'form_unknown', 'rows': []}
        self.assertEqual(self.send(url, later).returncode, 0)
        other = copy.deepcopy(REPORT)
        other['host'].update(id='b2', name='desktop')
        self.assertEqual(self.send(url, other).returncode, 0)
        self.assertEqual(self.calls(), {('laptop', 'dana@example.com'): 2, ('laptop', 'unknown'): 3,
                                        ('desktop', 'dana@example.com'): 2, ('desktop', 'unknown'): 3})

    def test_the_report_of_an_older_nestbox_counts_with_the_others(self):
        def older(report):
            old = copy.deepcopy(report)
            for k in ('protocol', 'type', 'id'):
                del old[k]
            old.update(schema=1, kind='report', logins=old.pop('accounts'))
            for part in ('logins', 'usage', 'tokens'):
                for row in old[part]['rows']:
                    row['login'] = row.pop('account')
            return old
        url = self.serve()
        self.assertEqual(self.send(url, older(REPORT)).returncode, 0)
        both = {('laptop', 'dana@example.com'): 2, ('laptop', 'unknown'): 3}
        self.assertEqual(self.calls(), both)
        # The same hours again from the updated computer take their place.
        self.assertEqual(self.send(url, REPORT).returncode, 0)
        self.assertEqual(self.calls(), both)
        # What an earlier receiver kept as it came is read.
        db = receiver.open_file(self.file)
        with db:
            db.execute('DELETE FROM kept')
            for part, key in (('logins', ''), ('tokens', '')):
                db.executemany('INSERT INTO kept VALUES (?, ?, ?, ?)', [('a1', part, key, json.dumps(r)) for r in older(REPORT)[part]['rows']])
        db.close()
        self.assertEqual(self.calls(), both)

    def test_what_nestbox_report_prints_can_be_posted_by_hand(self):
        printed = {k: v for k, v in REPORT.items() if k not in ('protocol', 'type', 'id')}
        self.assertEqual(self.send(self.serve(), dict(printed, schema=2)).returncode, 0)
        self.assertEqual(self.calls()[('laptop', 'dana@example.com')], 2)

    def test_what_is_not_taken_ends_with_a_code_other_than_0_and_the_reason(self):
        url = self.serve('secret')
        for name, r, code in (('no token', self.send(url, REPORT), 1), ('another token', self.send(url, REPORT, 'x'), 1),
                              ('no report', self.send(url, '{}', 'secret'), 1), ('no JSON', self.send(url, '{', 'secret'), 1),
                              ('nobody there', self.send('http://127.0.0.1:9/report', REPORT), 6)):
            self.assertEqual(r.returncode, code, name)
            self.assertIn('curl:', r.stderr, name)
        self.assertEqual(self.calls(), {})
        self.assertEqual(self.send(url, REPORT, 'secret').returncode, 0)

    def test_the_totals_are_the_calls_and_each_kind_of_token(self):
        self.send(self.serve(), REPORT)
        db = receiver.open_file(self.file)
        self.addCleanup(db.close)
        self.assertEqual(dict(receiver.totals(db))[('laptop', 'dana@example.com', 'large')], [2, 1, 20, 3, 100, 0.5, 0])

    def test_the_calls_without_a_cost_are_told_beside_the_sum_of_the_rest(self):
        report = copy.deepcopy(REPORT)
        rows = report['tokens']['rows']
        rows += [dict(rows[0], model='small'), dict(rows[1], model='small', account='aaaa1111')]
        rows[1]['cost_usd'] = None
        del rows[2]['cost_usd']  # as an older nestbox gives it
        self.send(self.serve(), report)
        db = receiver.open_file(self.file)
        self.addCleanup(db.close)
        self.assertEqual({k[1:]: n[5:] for k, n in receiver.totals(db)},
                         {('dana@example.com', 'large'): [0.5, 0], ('dana@example.com', 'small'): [0.75, 2], ('unknown', 'large'): [0, 3]})

    def test_the_receiver_starts_without_asking_for_the_name_of_its_address(self):
        # Where nothing answers for it, that takes half a minute.
        with mock.patch('socket.getfqdn', side_effect=AssertionError('asked for the name')):
            self.assertEqual(self.send(self.serve(), REPORT).returncode, 0)

    def test_an_answer_that_is_no_2xx_is_not_taken(self):
        class Moved(http.server.BaseHTTPRequestHandler):
            def do_POST(self):
                self.rfile.read(int(self.headers['Content-Length']))
                self.send_response(301)
                self.send_header('Location', 'https://example.com/report')
                self.send_header('Content-Length', '0')
                self.end_headers()
        s = http.server.HTTPServer(('127.0.0.1', 0), Moved)
        t = threading.Thread(target=s.serve_forever)
        t.start()
        self.addCleanup(lambda: (s.shutdown(), t.join(), s.server_close()))
        r = self.send('http://127.0.0.1:%d/report' % s.server_address[1], REPORT)
        self.assertEqual((r.returncode, r.stderr), (1, 'error: the address answered 301\n'))


if __name__ == '__main__':
    unittest.main()
