"""Offline tests of the benchmark itself: cd e2e && python -m unittest perf.selftest"""

import contextlib
import copy
import io
import json
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

from harness import out
from harness.http import Resp

from . import bench, compare, dataset


def resp(status=200, body="", elapsed=0.001, **headers) -> Resp:
    r = Resp(method="GET", url="http://test/", auth_desc="", req_body="", status=status,
             headers=list(headers.items()), content=body.encode())
    r.elapsed = elapsed
    return r


def multistatus(hrefs, etag='"1"', token="t1") -> str:
    return ('<multistatus xmlns="DAV:">' + "".join(
        f"<response><href>{h}</href><propstat><prop><getetag>{etag}</getetag></prop><status>HTTP/1.1 200 OK</status>"
        "</propstat></response>" for h in hrefs) + f"<sync-token>{token}</sync-token></multistatus>")


class Data(unittest.TestCase):
    def test_fingerprint(self):
        """A change here makes old results incomparable: raise dataset.REVISION with it."""
        self.assertEqual(dataset.fingerprint(dataset.SIZES["medium"]), "aedc34b2c7eab8c15085bc8375b490b745712842f88655145720e46c974eab41")

    def test_limits(self):
        for s in dataset.SIZES.values():
            for body in (*dataset.calendar_imports(s.events), *dataset.contact_imports(s.contacts),
                         dataset.timed_calendar_import(s.import_objects), dataset.timed_contact_import(s.import_objects),
                         dataset.birthday_import(s.import_objects)):
                self.assertLess(len(body.encode()), dataset.MAX_IMPORT_BYTES)

    def test_no_birthdays_in_compared_data(self):
        self.assertNotIn("BDAY", "".join(dataset.contact_imports(1000)) + dataset.timed_contact_import(1000))


class Checks(unittest.TestCase):
    def test_wrong_answers_fail(self):
        good = multistatus(["/c/a.ics", "/c/b.ics"])
        self.assertEqual(bench.check_sync(2)(resp(207, good), None), 2)
        for r in (resp(207, multistatus(["/c/a.ics"])), resp(207, good[:-20]), resp(200, good), resp(429), resp(0),
                  resp(504), resp(413), resp(207, multistatus(["/c/a.ics", "/c/b.ics"], etag="")),
                  resp(207, multistatus(["/c/a.ics", "/c/b.ics"], token=""))):
            with self.assertRaises(bench.BenchError) as e:
                bench.check_sync(2)(r, None)
            self.assertNotIsInstance(e.exception, bench.ServerError)

    def test_import(self):
        check = bench.Bench.check_import(None, 2)
        self.assertEqual(check(resp(200, '{"imported":2,"skipped":0,"failed":0}'), None), 2)
        with self.assertRaises(bench.BenchError):
            check(resp(200, '{"imported":1,"skipped":1,"failed":0}'), None)
        with self.assertRaises(bench.ServerError):
            check(resp(200, '{"imported":1,"failed":1,"errors":[{"error":"database is locked"}]}'), None)


class Measure(unittest.TestCase):
    def setUp(self):
        self.line, out.line = out.line, lambda *_: None
        self.addCleanup(setattr, out, "line", self.line)

    def run_with(self, answers):
        b = bench.Bench(None, SimpleNamespace(size="small", warmup=1, repetitions=3))
        user = SimpleNamespace(ensure_token=lambda: None)
        b.measure("x", "X", user, [bench.Step("a", lambda _: next(answers), lambda r, _: bench.status(r, 200) or 1)])
        return b.series["x", "a"]

    def test_warmup_and_500_are_not_counted(self):
        s = self.run_with(iter([resp(elapsed=9), resp(elapsed=.001), resp(500, elapsed=.5), resp(elapsed=.002),
                                resp(elapsed=.003)]))
        self.assertEqual([round(x) for x in s.samples], [1, 2, 3])
        self.assertEqual(s.errors, 1)

    def test_gives_up(self):
        with self.assertRaises(bench.BenchError):
            self.run_with(iter([resp(500)] * 50))
        with self.assertRaises(bench.BenchError):
            self.run_with(iter([resp(), resp(429)]))

    def test_p95(self):
        self.assertEqual(bench.p95([float(i) for i in range(1, 21)]), 19.0)
        self.assertEqual(bench.p95([5.0]), 5.0)


class Compare(unittest.TestCase):
    RESULT = {"schema": bench.SCHEMA, "label": "", "target": "http://test", "server_version": "1", "database": "x",
              "parameters": {"size": "small", "events": 1, "contacts": 1, "repetitions": 20, "data_sha256": "a"},
              "client": {}, "untimed_server_errors": 0, "birthdays_not_compared": None,
              "scenarios": [{"id": "s", "title": "S", "auth": "a", "median_ms": 100, "p95_ms": 120, "objects": 1,
                             "response_bytes": 10, "server_errors": 0}]}

    def files(self, *changes) -> list[str]:
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        names = []
        for i, change in enumerate(changes):
            r = copy.deepcopy(self.RESULT)
            change(r)
            names.append(str(Path(d.name, f"{i}.json")))
            Path(names[-1]).write_text(json.dumps(r))
        return names

    def output(self, base, new, **kw) -> str:
        with contextlib.redirect_stdout(io.StringIO()) as o, contextlib.redirect_stderr(io.StringIO()):
            compare.compare(base, new, **kw)
        return o.getvalue()

    def test_refuses_other_parameters(self):
        a, b = self.files(lambda r: None, lambda r: r["parameters"].update(data_sha256="b"))
        with self.assertRaises(compare.CompareError):
            compare.compare([a], [b])
        self.assertIn("~ same", self.output([a], [b], force=True))

    def test_verdicts(self):
        self.assertEqual(compare.verdict([100], [50]), "2.0x faster")
        self.assertEqual(compare.verdict([50], [100]), "2.0x slower")
        self.assertEqual(compare.verdict([1.0], [2.5]), "~ same")            # one round, 1.5 ms
        self.assertEqual(compare.verdict([1.0, 1.1], [2.4, 2.5]), "2.3x slower")
        self.assertEqual(compare.verdict([100, 200], [190, 210]), "~ same")  # rounds overlap

    def test_reports_500(self):
        a, b = self.files(lambda r: r["scenarios"][0].update(server_errors=3), lambda r: None)
        self.assertIn("S (a): 3 in base, 0 in new", self.output([a], [b]))


if __name__ == "__main__":
    unittest.main()
