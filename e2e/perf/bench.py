"""The benchmark run: load the fixed data, time each scenario, write JSON.

Only the time from sending a request to the last byte of its answer is
measured (``Resp.elapsed``). Everything else — building bodies, creating the
objects a repetition needs, checking the answer — happens outside it. Every
answer is checked; the first wrong one stops the run.

The exception is an HTTP 500: v1.2.0 answers "database is locked" now and then
on SQLite (#291). Its time is never used; the repetition is done again and the
500 is counted, printed and stored in the result. No timed request is repeated
silently.
"""

from __future__ import annotations

import gc
import json
import math
import platform
import re
import statistics
import time
from dataclasses import dataclass, field
from pathlib import Path
from typing import Callable
from urllib.parse import urlencode

import httpx

from harness import out
from harness.data import PROPFIND_COLLECTION, PROPFIND_LIST, ics_calendar, sync_body
from harness.http import Resp
from harness.session import E2E, User, abort_run
from harness.xml import el, evaluate, lp, xstr

from . import dataset

SCHEMA = 1
CHANGES = 20           # changed objects per "sync after changes"
MULTIGET = 100         # objects per multiget
APP_PASSWORDS = 3      # active app passwords of the account in the auth scenarios
MAX_ERRORS = 10        # HTTP 500 answers per scenario before the run gives up
PAGE = 100             # contacts per REST page (the server's maximum)

BASIC, BEARER = "app password", "bearer token"


class BenchError(Exception):
    """The run cannot go on: a wrong answer, or a failed preparation."""

    def __init__(self, msg: str, resp: Resp | None = None):
        super().__init__(msg + (f"\n{resp.dump()}" if resp is not None else ""))


class ServerError(BenchError):
    """HTTP 500, or an import that reports a locked database."""


@dataclass
class Options:
    size: str
    repetitions: int
    warmup: int
    settle: int
    birthdays: bool
    database: str
    label: str
    output: Path | None      # None: results/<version>-<time>.json


@dataclass
class Step:
    """One timed request of a scenario. ``send`` gets what ``before``
    returned; ``check`` returns the number of objects in the answer."""
    auth: str
    send: Callable[[object], Resp]
    check: Callable[[Resp, object], int]
    title: str = ""
    id: str = ""


@dataclass
class Series:
    id: str
    title: str
    auth: str
    samples: list[float] = field(default_factory=list)   # ms
    objects: int = 0
    bytes: int = 0
    errors: int = 0              # answers with HTTP 500, not in samples

    def result(self) -> dict:
        return {"id": self.id, "title": self.title, "auth": self.auth, **summary(self.samples),
                "objects": self.objects, "response_bytes": self.bytes, "server_errors": self.errors,
                "samples_ms": [round(s, 3) for s in self.samples]}


def p95(samples: list[float]) -> float:
    """Nearest-rank 95th percentile (of 20 samples: the second largest)."""
    return sorted(samples)[max(0, math.ceil(0.95 * len(samples)) - 1)]


def summary(samples: list[float]) -> dict:
    return {"median_ms": round(statistics.median(samples), 3), "p95_ms": round(p95(samples), 3),
            "min_ms": round(min(samples), 3), "max_ms": round(max(samples), 3)}


# --- checks -----------------------------------------------------------------------

def expect(cond: bool, msg: str, r: Resp) -> None:
    if not cond:
        raise BenchError(f"wrong answer: {msg}", r)


def status(r: Resp, *want: int) -> None:
    if r.status == 429:
        raise BenchError("the server limits the request rate (HTTP 429). Start it with CALDAV_RATE_LIMIT_ENABLED=false; "
                         "a benchmark must not wait and retry.", r)
    if r.status == 500 and 500 not in want:
        raise ServerError("HTTP 500", r)
    if r.status == 413:
        raise BenchError("the request is too large for the server or a proxy before it (HTTP 413). The benchmark "
                         f"sends at most {dataset.MAX_IMPORT_BYTES} bytes: raise the proxy's limit (nginx: "
                         "client_max_body_size) or CALDAV_MAX_REQUEST_SIZE.", r)
    if r.status in (502, 503, 504):
        raise BenchError(f"a proxy before the server gave up (HTTP {r.status}). Use the server's own address, or raise "
                         "the proxy's timeouts.", r)
    expect(r.status in want, f"expected HTTP {'/'.join(map(str, want))}, got {r.status or 'no answer'}", r)


def members(r: Resp, ok_only: bool = True) -> dict[str, str]:
    """href → getetag of every member resource in a multistatus (collections,
    whose href ends in '/', left out)."""
    status(r, 207)
    nodes = evaluate(r, lp("multistatus", "response"))
    expect(nodes is not None, "not a well-formed multistatus", r)
    found = {}
    for n in nodes:
        href = n.xpath(f"string({el('href')})")
        if href.endswith("/"):
            continue
        etag = n.xpath(f"string({el('propstat')}[contains({el('status')}, ' 200 ')]/{el('prop')}/{el('getetag')})")
        expect(not ok_only or bool(etag), f"no ETag for {href}", r)
        found[href] = etag
    return found


def sync_token(r: Resp) -> str:
    token = xstr(r, f"/{el('multistatus')}/{el('sync-token')}")
    expect(bool(token), "no sync token", r)
    return token


def check_members(n: int) -> Callable:
    def check(r: Resp, _ctx) -> int:
        got = len(members(r))
        expect(got == n, f"expected {n} objects, got {got}", r)
        return got
    return check


def check_sync(n: int) -> Callable:
    def check(r: Resp, _ctx) -> int:
        got = check_members(n)(r, None)
        sync_token(r)
        return got
    return check


def check_data(uids: set[str], node: str) -> Callable:
    """Every object with its data (calendar-data / address-data): exactly UIDS."""
    def check(r: Resp, _ctx) -> int:
        members(r)
        blobs = [str(x) for x in evaluate(r, f"{lp('response', 'propstat', 'prop', node)}/text()") or []]
        got = sorted(ln[4:].strip() for b in blobs for ln in b.splitlines() if ln.startswith("UID:"))
        expect(got == sorted(uids), f"expected the data of {len(uids)} objects, got {len(got)} (or other ones)", r)
        return len(got)
    return check


def rows(r: Resp, *path: str) -> list:
    """A list in a 200 JSON answer."""
    status(r, 200)
    value = r.jdict()
    for p in path:
        value = value.get(p) if isinstance(value, dict) else None
    expect(isinstance(value, list), f"no list '{'.'.join(path)}'", r)
    return value


# --- the run ----------------------------------------------------------------------

class Bench:
    def __init__(self, e2e: E2E, opts: Options):
        self.e2e = e2e
        self.opts = opts
        self.size = dataset.SIZES[opts.size]
        self.series: dict[tuple[str, str], Series] = {}
        self.server_version = ""
        self.setup_errors = 0        # HTTP 500 answers to untimed requests

    # --- requests -----------------------------------------------------------------
    def rest(self, u: User, method: str, path: str, **kw) -> Resp:
        """One REST request, never repeated (u.api would log in again on a 401)."""
        return self.e2e.http.request(method, f"{self.e2e.base}/api/v1{path}", bearer=u.token, retry=False, **kw)

    def dav(self, u: User, auth: str, method: str, path: str, **kw) -> Resp:
        cred = {"basic": (u.email, u.apppw)} if auth == BASIC else {"bearer": u.token}
        return self.e2e.http.request(method, f"{self.e2e.base}{path}", retry=False, **cred, **kw)

    def prepare(self, send: Callable[[], Resp], *want: int) -> Resp:
        """An untimed request. It is repeated on an HTTP 500 (#291), counted."""
        for attempt in range(5):
            r = send()
            if r.status != 500:
                break
            self.setup_errors += 1
            time.sleep(0.2 * (attempt + 1))
        status(r, *want)
        return r

    def new_user(self, key: str) -> User:
        time.sleep(1)     # let "last used" writes of earlier DAV requests finish
        return self.e2e.create_user(key)

    def remove_users(self) -> None:
        """Delete the accounts with everything they own. The harness's own
        cleanup, which follows, reports the ones that are left."""
        time.sleep(1)
        for u in self.e2e.users.values():
            for attempt in range(5):
                if u.delete_account() or self.e2e._last_cleanup_status != 500:
                    break
                self.setup_errors += 1
                time.sleep(1)

    # --- measuring ----------------------------------------------------------------
    def measure(self, id: str, title: str, u: User, steps: list[Step], *, before: Callable[[int], object] | None = None,
                after: Callable[[object], None] | None = None) -> None:
        """Warm-up plus repetitions of STEPS, in order."""
        own = [(s, self.series.setdefault((s.id or id, s.auth), Series(s.id or id, s.title or title, s.auth)))
               for s in steps]
        i = done = errors = 0
        while done < self.opts.warmup + self.opts.repetitions:
            u.ensure_token()
            ctx = before(i) if before else None
            i += 1
            answers: list[tuple[Series, Resp, int]] = []
            for step, series in own:
                gc.collect()
                gc.disable()
                try:
                    r = step.send(ctx)
                finally:
                    gc.enable()
                try:
                    answers.append((series, r, step.check(r, ctx)))
                except ServerError as e:
                    series.errors += 1
                    errors += 1
                    out.warn(f"{series.title} ({series.auth}): {str(e).splitlines()[0]}; not counted, measured again")
                    if errors > MAX_ERRORS:
                        raise BenchError(f"{series.id} ({series.auth}): more than {MAX_ERRORS} server errors. {e}") from None
                    break
                except BenchError as e:
                    raise BenchError(f"{series.id} ({series.auth}): {e}") from None
            else:
                done += 1
                if done > self.opts.warmup:
                    for series, r, objects in answers:
                        series.samples.append(r.elapsed * 1000)
                        series.objects, series.bytes = objects, len(r.content)
            if after:
                after(ctx)
        for _, s in own:
            v = summary(s.samples)
            out.line(f"  {s.title:<46} {s.auth:<13} median {v['median_ms']:>9.1f} ms   p95 {v['p95_ms']:>9.1f} ms")

    def one(self, id: str, title: str, auth: str, send: Callable, check: Callable, **kw) -> None:
        """A scenario of one request, as the benchmark user."""
        self.measure(id, title, self.u, [Step(auth, send, check)], **kw)

    def results(self) -> list[dict]:
        """In the order of the first run, both sign-ins of a scenario together."""
        order = {id: k for k, id in enumerate(dict.fromkeys(id for id, _ in self.series))}
        return [s.result() for s in sorted(self.series.values(), key=lambda s: order[s.id])]

    # --- preparation --------------------------------------------------------------
    def preflight(self) -> None:
        r = self.prepare(lambda: self.e2e.anon("GET", "/system/settings"), 200)
        if r.hdr("X-RateLimit-Limit"):
            abort_run("Rate limiting is on at the target. Restart the server with CALDAV_RATE_LIMIT_ENABLED=false "
                      "(a benchmark must not run into the limit).")
        settings = r.jdict().get("data", {})
        self.server_version = str(settings.get("version") or "unknown")
        out.info(f"server version {self.server_version}")
        if settings.get("smtp_enabled"):
            out.warn("the server sends e-mail: every test account gets an activation mail to an address that does not "
                     "exist, and it bounces. Unset CALDAV_SMTP_HOST for the benchmark.")
        if settings.get("admin_configured"):
            out.warn("this server is already set up. Is it a throwaway instance with an empty data directory? Other "
                     "data changes the times, and the benchmark puts load on the server.")
        if proxy := r.hdr("Server") or r.hdr("Via"):
            out.warn(f"a proxy answers for the server ({proxy}): the times include it. Use the server's own address.")

    def new_calendar(self, u: User, name: str) -> dict:
        return self.prepare(lambda: u.api("POST", "/calendars/", json={"name": name, "color": "#3366cc"}),
                            201).jdict()

    def new_book(self, u: User, name: str) -> dict:
        return self.prepare(lambda: u.api("POST", "/addressbooks/", json={"name": name}), 201).jdict()

    def check_import(self, n: int) -> Callable:
        def check(r: Resp, _ctx) -> int:
            status(r, 200)
            j = r.jdict()
            if "locked" in json.dumps(j.get("errors") or ""):
                raise ServerError("the import reports a locked database", r)
            expect(j.get("imported") == n and not j.get("failed") and not j.get("skipped"), f"expected {n} imported", r)
            return n
        return check

    def import_calendar(self, u: User, uuid: str, body: str) -> Resp:
        return self.rest(u, "POST", f"/calendars/{uuid}/import", data=body, ctype="text/calendar")

    def import_book(self, u: User, uuid: str, body: str) -> Resp:
        return self.rest(u, "POST", f"/addressbooks/{uuid}/import", data=body, ctype="text/vcard")

    def load(self) -> None:
        n = self.size
        out.line(f"loading {n.events} events and {n.contacts} contacts")
        u = self.u = self.new_user("perf")
        u.require_dav()   # exactly one app password: v1.2.0 may compare each
        self.cal, self.book = self.new_calendar(u, "Benchmark"), self.new_book(u, "Benchmark")
        for bodies, send, uuid, total in (
                (dataset.calendar_imports(n.events), self.import_calendar, self.cal["uuid"], n.events),
                (dataset.contact_imports(n.contacts), self.import_book, self.book["UUID"], n.contacts)):
            for k, body in enumerate(bodies):
                u.ensure_token()
                self.check_import(min(dataset.IMPORT_CHUNK, total - k * dataset.IMPORT_CHUNK))(send(u, uuid, body), None)
        self.cal_url = f"{u.home_cal}{self.cal['path']}/"
        self.book_url = f"{u.home_ab}{self.book['Path']}/"
        self.event_href = self.hrefs(self.cal_url, n.events, dataset.event_uid)
        self.contact_href = self.hrefs(self.book_url, n.contacts, dataset.contact_uid)
        if self.opts.settle:
            out.line(f"waiting {self.opts.settle} s (start-up jobs, database statistics)")
            time.sleep(self.opts.settle)

    def hrefs(self, url: str, n: int, uid: Callable[[int], str]) -> list[str]:
        """href of object i. An import names the resource after the UID."""
        found = members(self.dav(self.u, BEARER, "PROPFIND", url, depth=1, xml=PROPFIND_LIST))
        by_name = {h.rsplit("/", 1)[1].rsplit(".", 1)[0]: h for h in found}
        try:
            return [by_name[uid(i)] for i in range(n)]
        except KeyError as e:
            raise BenchError(f"imported object {e} is missing in {url}") from None

    # --- scenarios ----------------------------------------------------------------
    def run(self) -> None:
        # Everything without a password check first, then the DAV scenarios
        # again with an app password. Mixing them favours v1.2.0: its 0.2 s
        # password check wakes the CPU up for the short request after it.
        self.load()
        self.dav_scenarios(BEARER)
        self.rest_reads()
        self.rest_writes()
        self.imports()
        self.dav_scenarios(BASIC)
        self.authentication()

    def dav_scenarios(self, auth: str) -> None:
        self.propfind(auth)
        self.sync_reads(auth)
        self.reports(auth)
        self.single_objects(auth)
        self.sync_changes(auth)

    @staticmethod
    def revision(auth: str, i: int) -> int:
        """Number of a change, different for every one: storing the same body
        twice could be less work."""
        return i + (1 if auth == BEARER else 1_000_001)

    def propfind(self, auth: str) -> None:
        out.line(f"PROPFIND, {auth}")
        u, n = self.u, self.size

        def depth0(r: Resp, _ctx) -> int:
            status(r, 207)
            expect(evaluate(r, f"count({lp('response')})") == 1 and bool(xstr(r, lp("sync-token"))),
                   "expected the calendar alone, with its sync token", r)
            return 1

        def home(r: Resp, _ctx) -> int:
            status(r, 207)
            hrefs = evaluate(r, f"{lp('response')}/{el('href')}/text()") or []
            expect(self.cal_url in hrefs, "the benchmark calendar is missing", r)
            return len(hrefs)

        self.one("propfind_calendar_depth0", "PROPFIND depth 0, calendar", auth, lambda _: self.dav(
            u, auth, "PROPFIND", self.cal_url, depth=0, xml=PROPFIND_COLLECTION), depth0)
        self.one("propfind_home_depth1", "PROPFIND depth 1, calendar home", auth, lambda _: self.dav(
            u, auth, "PROPFIND", u.home_cal, depth=1, xml=PROPFIND_COLLECTION), home)
        self.one("propfind_calendar_depth1", f"PROPFIND depth 1, {n.events} events", auth, lambda _: self.dav(
            u, auth, "PROPFIND", self.cal_url, depth=1, xml=PROPFIND_LIST), check_members(n.events))
        self.one("propfind_book_depth1", f"PROPFIND depth 1, {n.contacts} contacts", auth, lambda _: self.dav(
            u, auth, "PROPFIND", self.book_url, depth=1, xml=PROPFIND_LIST), check_members(n.contacts))

    def sync(self, auth: str, url: str, token: str = "") -> Resp:
        return self.dav(self.u, auth, "REPORT", url, xml=sync_body(token))

    def sync_reads(self, auth: str) -> None:
        out.line(f"Sync, {auth}")
        for kind, url, n in (("calendar", self.cal_url, self.size.events), ("book", self.book_url, self.size.contacts)):
            what = f"{n} {'events' if kind == 'calendar' else 'contacts'}"
            self.one(f"sync_{kind}_initial", f"initial sync, {what}", auth,
                     lambda _: self.sync(auth, url), check_sync(n))
            token = sync_token(self.sync(BEARER, url))
            self.one(f"sync_{kind}_unchanged", f"sync without changes, {what}", auth,
                     lambda _: self.sync(auth, url, token), check_sync(0))

    def reports(self, auth: str) -> None:
        out.line(f"REPORT, {auth}")
        u = self.u
        start, end = (f"{d:%Y%m%dT%H%M%SZ}" for d in dataset.MONTH)
        month = set(dataset.month_occurrences(self.size.events))
        query = ('<c:calendar-query xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:caldav">'
                 "<d:prop><d:getetag/><c:calendar-data/></d:prop><c:filter><c:comp-filter name=\"VCALENDAR\">"
                 f'<c:comp-filter name="VEVENT"><c:time-range start="{start}" end="{end}"/></c:comp-filter>'
                 "</c:comp-filter></c:filter></c:calendar-query>")
        self.one("calendar_query_month", f"calendar-query, one month ({len(month)} events)", auth, lambda _: self.dav(
            u, auth, "REPORT", self.cal_url, depth=1, xml=query), check_data(month, "calendar-data"))

        def multiget(ns: str, name: str, data: str, hrefs: list[str]) -> str:
            return (f'<c:{name} xmlns:d="DAV:" xmlns:c="urn:ietf:params:xml:ns:{ns}"><d:prop><d:getetag/><c:{data}/>'
                    f"</d:prop>{''.join(f'<d:href>{h}</d:href>' for h in hrefs)}</c:{name}>")

        ev = multiget("caldav", "calendar-multiget", "calendar-data", self.event_href[:MULTIGET])
        self.one("calendar_multiget", f"calendar-multiget, {MULTIGET} events", auth, lambda _: self.dav(
            u, auth, "REPORT", self.cal_url, depth=1, xml=ev),
            check_data({dataset.event_uid(i) for i in range(MULTIGET)}, "calendar-data"))
        ct = multiget("carddav", "addressbook-multiget", "address-data", self.contact_href[:MULTIGET])
        self.one("book_multiget", f"addressbook-multiget, {MULTIGET} contacts", auth, lambda _: self.dav(
            u, auth, "REPORT", self.book_url, depth=1, xml=ct),
            check_data({dataset.contact_uid(i) for i in range(MULTIGET)}, "address-data"))

    def put_event(self, auth: str, i: int, revision: int) -> Resp:
        return self.dav(self.u, auth, "PUT", self.event_href[i], ics=ics_calendar(dataset.vevent(i, revision=revision)))

    def put_contact(self, auth: str, i: int, revision: int) -> Resp:
        return self.dav(self.u, auth, "PUT", self.contact_href[i], vcf=dataset.contact(i, revision=revision))

    def single_objects(self, auth: str) -> None:
        out.line(f"Single objects over DAV, {auth}")
        u = self.u

        def got(r: Resp, _ctx) -> int:
            status(r, 200)
            expect(f"UID:{dataset.event_uid(1)}" in r.text and bool(r.hdr("ETag")), "not the event asked for", r)
            return 1

        self.one("dav_get_event", "GET event", auth, lambda _: self.dav(
            u, auth, "GET", self.event_href[1]), got)

        for id, title, put, href, marker in (
                ("dav_put_event", "PUT event (update)", self.put_event, self.event_href[1], "SEQUENCE:"),
                ("dav_put_contact", "PUT contact (update)", self.put_contact, self.contact_href[1], "revision ")):

            def stored(r: Resp, revision) -> int:
                status(r, 201, 204)
                g = self.prepare(lambda: self.dav(u, BEARER, "GET", href), 200)
                # Unfolded: a long line may be stored folded.
                expect(f"{marker}{revision}\r\n" in g.text.replace("\r\n ", ""), "the change was not stored", g)
                return 1

            self.one(id, title, auth, lambda revision: put(auth, 1, revision), stored,
                     before=lambda i: self.revision(auth, i))

    def sync_changes(self, auth: str) -> None:
        out.line(f"Sync after changes, {auth}")
        for kind, url, put, hrefs in (("calendar", self.cal_url, self.put_event, self.event_href),
                                      ("book", self.book_url, self.put_contact, self.contact_href)):
            changed = set(hrefs[2:2 + CHANGES])

            def check(r: Resp, _ctx) -> int:
                expect(set(members(r)) == changed, f"expected exactly the {CHANGES} changed objects", r)
                sync_token(r)
                return CHANGES

            def before(i: int) -> str:
                """The current token, then the changes."""
                r = self.dav(self.u, BEARER, "PROPFIND", url, depth=0, xml=PROPFIND_COLLECTION)
                status(r, 207)
                token = xstr(r, lp("sync-token"))
                expect(bool(token), "no sync token", r)
                for k in range(2, 2 + CHANGES):
                    self.prepare(lambda: put(BEARER, k, self.revision(auth, i)), 201, 204)
                return token

            what = "events" if kind == "calendar" else "contacts"
            self.one(f"sync_{kind}_changes", f"sync, {CHANGES} changed {what}", auth,
                     lambda token: self.sync(auth, url, token), check, before=before)

    def rest_step(self, id: str, title: str, path: str, check: Callable) -> None:
        self.measure(id, title, self.u, [Step(BEARER, lambda _: self.rest(self.u, "GET", path), check)])

    def rest_reads(self) -> None:
        out.line("REST API")
        n = self.size
        start, end = (f"{d:%Y-%m-%dT%H:%M:%SZ}" for d in dataset.MONTH)
        month = dataset.month_occurrences(n.events)
        occurrences = sorted(uid for uid, k in month.items() for _ in range(k))

        def calendars(r: Resp, _ctx) -> int:
            cals = rows(r, "calendars")
            mine = [c for c in cals if c.get("uuid") == self.cal["uuid"]]
            expect(len(mine) == 1 and mine[0].get("event_count") == n.events, "calendar missing or wrong event_count", r)
            return len(cals)

        def events(r: Resp, _ctx) -> int:
            got = sorted(e.get("uid") for e in rows(r, "events"))
            expect(got == occurrences, f"expected {len(occurrences)} occurrences, got {len(got)}", r)
            return len(got)

        def exactly(k: int, *path: str) -> Callable:
            def check(r: Resp, _ctx) -> int:
                got = len(rows(r, *path))
                expect(got == k, f"expected {k} rows, got {got}", r)
                return got
            return check

        hits_e, hits_c = min(PAGE, dataset.needles(n.events)), min(PAGE, dataset.needles(n.contacts))

        def search(r: Resp, _ctx) -> int:
            exactly(hits_c, "contacts", "items")(r, None)
            return hits_c + exactly(hits_e, "events", "items")(r, None)

        self.rest_step("rest_calendars", "list calendars", "/calendars/", calendars)
        self.rest_step("rest_events_month", f"events of one month ({len(occurrences)})",
                       f"/calendars/{self.cal['uuid']}/events?{urlencode({'start': start, 'end': end})}", events)
        self.rest_step("rest_events_upcoming", "upcoming events (7)",
                       f"/events/upcoming?{urlencode({'from': start, 'limit': 7})}", exactly(7, "events"))
        self.rest_step("rest_contacts_page", f"contacts, first page ({PAGE})",
                       f"/addressbooks/{self.book['UUID']}/contacts?limit={PAGE}", exactly(PAGE, "Contacts"))
        self.rest_step("rest_contacts_search", "contact search",
                       f"/contacts/search?q={dataset.NEEDLE}&limit={PAGE}", exactly(hits_c, "contacts"))
        self.rest_step("rest_search", "global search", f"/search?q={dataset.NEEDLE}&limit={PAGE}", search)

    def rest_writes(self) -> None:
        u = self.u
        events = f"/calendars/{self.cal['uuid']}/events"
        contacts = f"/addressbooks/{self.book['UUID']}/contacts"
        found = rows(self.rest(u, "GET", f"{contacts}?limit=1"), "Contacts")[0]["id"]

        def created(r: Resp, ctx: dict) -> int:
            status(r, 201)
            expect(bool(r.jdict().get("id")) and r.jdict().get("summary") == "Benchmark event", "not the new event", r)
            ctx["id"] = r.jdict()["id"]
            return 1

        def updated(r: Resp, name) -> int:
            status(r, 200)
            expect(r.jdict().get("formatted_name") == name, "the change is not in the answer", r)
            return 1

        body = {"summary": "Benchmark event", "start": "2030-06-15T10:00:00Z", "end": "2030-06-15T11:00:00Z",
                "timezone": "UTC", "all_day": False}
        self.measure("rest_event_create", "create event", u,
                     [Step(BEARER, lambda _: self.rest(u, "POST", events, json=body), created)],
                     before=lambda _: {},
                     after=lambda ctx: self.prepare(
                         lambda: self.rest(u, "DELETE", f"{events}/{ctx['id']}"), 200, 204) if ctx else None)
        self.measure("rest_contact_update", "update contact", u,
                     [Step(BEARER, lambda name: self.rest(u, "PATCH", f"{contacts}/{found}",
                                                          json={"formatted_name": name}), updated)],
                     before=lambda i: f"Benchmark Contact {i}")

    def authentication(self) -> None:
        out.line(f"Password check over DAV ({APP_PASSWORDS} app passwords)")
        u = self.new_user("perfauth")

        def new_password() -> tuple[str, str]:
            r = self.prepare(lambda: u.api("POST", "/app-passwords/", json={
                "name": "benchmark", "scopes": ["caldav", "carddav"]}), 200, 201)
            data = r.jdict().get("data") or {}
            expect(bool(data.get("id") and data.get("password")), "no app password", r)
            return data["id"], data["password"]

        for _ in range(APP_PASSWORDS - 1):
            new_password()

        def request(ctx) -> Resp:
            return self.e2e.http.request("PROPFIND", f"{self.e2e.base}{u.home_cal}", basic=(u.email, ctx[1]),
                                         depth=0, xml=PROPFIND_COLLECTION, retry=False)

        def check(r: Resp, _ctx) -> int:
            status(r, 207)
            expect(xstr(r, f"({lp('response')}/{el('href')})[1]") == u.home_cal, "not the calendar home", r)
            return 1

        self.measure("", "", u, [
            Step(BASIC, request, check, "first request with a new app password", "auth_first"),
            Step(BASIC, request, check, "second request with that app password", "auth_repeated")],
            before=lambda _: new_password(),
            after=lambda ctx: self.prepare(lambda: u.api("DELETE", f"/app-passwords/{ctx[0]}"), 200, 204))

    def import_step(self, id: str, title: str, u: User, n: int, create: Callable, send: Callable, path: str) -> None:
        """Every repetition fills a new, empty collection and deletes it again."""
        self.measure(id, title, u, [Step(BEARER, lambda uuid: send(u, uuid), self.check_import(n))],
                     before=lambda _: create(),
                     after=lambda uuid: self.prepare(
                         lambda: u.api("DELETE", f"/{path}/{uuid}", json={"confirmation": "DELETE"}), 200, 204))

    def imports(self) -> None:
        out.line("Import into an empty collection")
        u = self.new_user("perfimport")
        n = self.size.import_objects
        events, contacts = dataset.timed_calendar_import(n), dataset.timed_contact_import(n)
        self.import_step("import_events", f"import {n} events", u, n, lambda: self.new_calendar(u, "Import")["uuid"],
                         lambda u, uuid: self.import_calendar(u, uuid, events), "calendars")
        self.import_step("import_contacts", f"import {n} contacts", u, n, lambda: self.new_book(u, "Import")["UUID"],
                         lambda u, uuid: self.import_book(u, uuid, contacts), "addressbooks")

    # --- birthdays (never compared) -------------------------------------------------
    def birthdays(self) -> dict:
        """v1.3.0's birthday features, after everything else and with an
        account of their own, so they cannot influence the compared numbers."""
        u = self.new_user("perfbirthday")
        r = self.rest(u, "GET", "/contact-dates/upcoming")
        if r.status == 404:
            out.line("Birthdays: not supported by this version, not measured")
            return {"supported": False, "scenarios": []}
        rows(r, "dates")
        out.line("Birthdays (this version only, not compared)")
        compared, self.series = self.series, {}
        try:
            n = self.size.import_objects
            body = dataset.birthday_import(n)
            self.import_step("import_contacts_birthdays", f"import {n} contacts with birthdays", u, n,
                             lambda: self.new_book(u, "Import")["UUID"],
                             lambda u, uuid: self.import_book(u, uuid, body), "addressbooks")
            self.check_import(n)(self.import_book(u, self.new_book(u, "Birthdays")["UUID"], body), None)
            # The generated calendar is brought up to date by the write or right after it.
            deadline, cal = time.time() + 120, None
            while cal is None:
                cals = rows(u.api("GET", "/calendars/"), "calendars")
                cal = next((c for c in cals if c.get("generated") is True and c.get("event_count", 0) >= n), None)
                if cal is None:
                    if time.time() > deadline:
                        raise BenchError(f"no generated Birthdays calendar with {n} or more events after 120 s")
                    time.sleep(1)

            def some(r: Resp, _ctx) -> int:
                got = len(rows(r, "dates"))
                expect(got > 0, "no upcoming birthday", r)
                return got

            self.measure("contact_dates_upcoming", "upcoming birthdays, 30 days", u, [
                Step(BEARER, lambda _: self.rest(u, "GET", "/contact-dates/upcoming?days=30&limit=100"), some)])
            url, total = f"{u.home_cal}{cal['path']}/", cal["event_count"]
            self.measure("sync_birthdays_initial", f"initial sync, {total} birthday events", u, [
                Step(BEARER, lambda _: self.dav(u, BEARER, "REPORT", url, xml=sync_body()), check_sync(total))])
            return {"supported": True, "scenarios": self.results()}
        finally:
            self.series = compared


def execute(e2e: E2E, opts: Options) -> int:
    """Run everything, clean up, write the result. Returns the exit code."""
    bench = Bench(e2e, opts)
    started, clock = time.strftime("%Y-%m-%dT%H:%M:%S%z"), time.monotonic()
    birthdays: dict | None = None
    error, code = "", 0
    try:
        e2e.start()
        bench.preflight()
        bench.run()
        birthdays = bench.birthdays() if opts.birthdays else None
    except KeyboardInterrupt:
        error, code = "interrupted", 130
    except AssertionError as e:           # SetupFailed of the harness
        error, code = str(e), 1
    except BenchError as e:
        error, code = str(e), 1
    finally:
        bench.remove_users()
        e2e.run_cleanups()
    if error:
        out.line(f"\nFAILED: {error}")
        out.line("No result file was written.")
        return code
    size = dataset.SIZES[opts.size]
    result = {
        "schema": SCHEMA,
        "label": opts.label,
        "started": started,
        "duration_s": round(time.monotonic() - clock, 1),
        "target": e2e.base,
        "server_version": bench.server_version,
        "database": opts.database,
        # compare refuses two results that differ in any of these.
        "parameters": {
            "size": opts.size, "events": size.events, "contacts": size.contacts,
            "import_objects": size.import_objects, "changes": CHANGES, "multiget": MULTIGET,
            "app_passwords": APP_PASSWORDS, "repetitions": opts.repetitions, "warmup": opts.warmup,
            "settle_s": opts.settle, "data_sha256": dataset.fingerprint(size),
        },
        "client": {"host": platform.node(), "python": platform.python_version(), "httpx": httpx.__version__},
        "untimed_server_errors": bench.setup_errors,
        "scenarios": bench.results(),
        "birthdays_not_compared": birthdays,
        "cleanup_problems": e2e.cleanup_warnings,
    }
    output = opts.output or (Path(__file__).parent / "results" / (
        re.sub(r"[^A-Za-z0-9._-]+", "-", bench.server_version) + time.strftime("-%Y%m%d-%H%M%S.json")))
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps(result, indent=1) + "\n", encoding="utf-8")
    out.line(f"\nresult written to {output} ({result['duration_s']:.0f} s)")
    timed = sum(s.errors for s in bench.series.values())
    if timed or bench.setup_errors:
        out.line(f"HTTP 500 answers: {timed} to timed requests (measured again, listed in the result), "
                 f"{bench.setup_errors} while preparing and cleaning up.")
    if e2e.cleanup_warnings:
        out.line("Some test data could not be removed (see above).")
        return 1
    return 0
