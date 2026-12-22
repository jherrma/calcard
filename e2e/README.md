# CalCard end-to-end suite

Black-box tests for a **deployed** CalCard server, written in Python with
pytest, httpx and lxml. They talk to the server over HTTP only — no database or
process access, no server code imported — so they run against anything from a
local `go run` to the production container (`herrj/calcard`).

```bash
cd e2e
python3 -m venv .venv && .venv/bin/pip install -r requirements.txt
cp .env.example .env         # set CALCARD_URL
.venv/bin/python run         # all suites
.venv/bin/python run dav_caldav sharing   # selected suites, in that order
.venv/bin/python run --list  # what exists
```

With [uv](https://docs.astral.sh/uv/) no venv is needed:
`uv run --with-requirements requirements.txt ./run dav_caldav`. With the venv
activated (`. .venv/bin/activate`), `./run …` works directly.

**What this suite is for.** It is the *deployment check*: it proves that a
running server — a release image, a staging box, a reverse-proxied production
setup — behaves as documented, from the outside. Behaviour is pinned first by
the Go suites (`server/`: unit/handler tests, and the in-process HTTP suite in
`server/integration`, which run on every pull request); many of the F-series
regressions are tested both there and here on purpose, so that a deployment
that differs from the developer's machine (proxy, PostgreSQL, configuration)
is caught too. When a behaviour changes, change the Go tests first; add an e2e
test when the behaviour is visible over HTTP and could break in deployment.
CI runs this suite on every pull request against `master` (the `e2e` job of
`.github/workflows/ci.yml`): it builds the server from the pull request, starts
it in the job on `127.0.0.1:8080` with SQLite in a fresh data directory,
`CALDAV_RATE_LIMIT_ENABLED=false`,
`CALDAV_SUBSCRIPTIONS_ALLOW_PRIVATE_HOSTS=true` and
`CALDAV_SUBSCRIPTIONS_ALLOW_INSECURE_URLS=true` (MCP and subscriptions on, as
by default, no SMTP), waits for `GET /health`, installs `requirements.txt`
with pip on Python 3.13 and runs `python run` in `e2e/` with
`CALCARD_URL=http://127.0.0.1:8080` and no `.env`. `E2E_EXPECT_SKIPS` and
`E2E_STRICT_CLEANUP=true` make the job fail on an unexpected SKIP and on test
data it could not remove. The server log is printed when the job fails.

Every run registers fresh, uniquely named test users, works only with data it
created, and deletes it again at the end — also when a test fails or the run is
interrupted. Exit code: `0` all good, `1` at least one test FAILed, a known bug
no longer reproduces (XPASS), a test outside `E2E_EXPECT_SKIPS` was skipped or
(with `E2E_STRICT_CLEANUP`) a cleanup failed, `2` the run could not start (bad
config, server unreachable, registration disabled, unknown suite), `130`
interrupted (Ctrl-C / SIGTERM).

To compare the speed of two versions, see [`perf/README.md`](perf/README.md): a
separate benchmark with its own entry point (`perf/run`), not part of `./run`.

## Prerequisites

| Requirement | Needed for |
|---|---|
| Python ≥ 3.10 | everything |
| `pytest`, `httpx` (+ `httpcore`), `lxml` — pinned in [`requirements.txt`](requirements.txt) | everything: test runner, HTTP client, XPath on WebDAV responses |

`./run` checks the packages and tells you how to install them if one is missing.
The local iCalendar feed for the subscription tests and the backup-ZIP
inspection use the standard library only.

### What the target server must allow

- **Self-registration enabled** (`registration_enabled: true`, i.e.
  `CALDAV_REGISTRATION_DISABLED` unset/false). The suite cannot create users any
  other way — the API has no admin user management, so no admin credentials are
  needed (or used).
- SMTP may be on or off. New accounts can log in either way; with SMTP their
  `email_verified` stays false (the suite cannot open the mailed link), and
  each registration sends an activation mail to the test address
  (`E2E_EMAIL_DOMAIN`, default `example.test`).

Registration is checked up front via `GET /api/v1/system/settings`, *before* any
user is created, and the run aborts (exit code 2) with instructions if it is off.

- Rate limiting may stay on: on HTTP 429 the suite waits `Retry-After` and
  retries (the summary shows how many times). With a low per-IP limit a full run
  takes several minutes longer; for a quick run raise `CALDAV_RATE_LIMIT_REQUESTS`
  on the target or turn the limiter off.
- MCP (`CALDAV_MCP_ENABLED`) and subscriptions (`CALDAV_SUBSCRIPTIONS_ENABLED`)
  are detected; when disabled every test of their suite reports SKIP.

- Its clock must be within 5 minutes of the client's: the alarms suite places
  its events hours from the client's *now*.

## Running

```
./run [options] [suite...] [-- pytest-args...]

  --list            list available suites and exit
  -v, -vv           log every request (-vv also logs bodies)
  --strict          count known server bugs (KFAIL) and cleanup problems as failures
  --keep-data       do not delete the test users / data at the end (debugging)
  --results FILE    also write one "OUTCOME<TAB>suite/test" line per test to FILE
```

Suites run in the order given (default: all, in file order). Anything after
`--` goes to pytest unchanged, e.g. `./run dav_caldav -- -k etag -x`. `./run` is
a thin wrapper: `cd e2e && pytest` (or `pytest tests/test_55_dav_caldav.py`)
runs the same tests with the same output, summary and exit codes;
`E2E_SUITES`, `E2E_STRICT`, `E2E_VERBOSE` … then come from the environment or
`.env`.

**A single test usually cannot run alone.** Many tests build on earlier ones of
their suite, so `-- -k name` (or `pytest file::test`) skips them with
"precondition not met" and the run still exits 0: it proved nothing. Run the
whole suite (`./run dav_caldav`), read the SKIP lines, or set
`E2E_EXPECT_SKIPS=none` to make such a run fail.

## Configuration

`e2e/.env` (git-ignored; copy `.env.example`, which documents every key) holds
`KEY=VALUE` lines. It is parsed, not executed. **Variables set in the shell win
over the file**, so `CALCARD_URL=https://staging.example.com ./run` needs no
file at all. `E2E_ENV_FILE=/path/to/file` selects another file.

| Key | Default | Meaning |
|---|---|---|
| `CALCARD_URL` | — | Base URL, e.g. `https://cal.example.com` or `http://192.168.1.10:8080` |
| `CALCARD_HOST` / `CALCARD_PORT` / `CALCARD_SCHEME` | — / — / http (https on 443) | Alternative to `CALCARD_URL`; the host may also be `host:port` or a full URL |
| `E2E_INSECURE` | `false` | accept self-signed / untrusted TLS certificates |
| `E2E_TIMEOUT` / `E2E_CONNECT_TIMEOUT` | `30` / `10` | per-request limits (s) |
| `E2E_HEALTH_WAIT` | `60` | wait this long for `GET /health` before giving up (s) |
| `E2E_USER_PREFIX` / `E2E_EMAIL_DOMAIN` | `e2e` / `example.test` | test users are `<prefix>-<run id>-<key>@<domain>`. The prefix is lowercase letters, digits and `-`, **at most 20 characters**: names derived from it must fit the server's 50-character DAV credential usernames, and a longer prefix is refused at start-up (exit code 2) |
| `E2E_PASSWORD` | random per run | password of the test users |
| `E2E_SUITES` / `E2E_SKIP_SUITES` | all / none | suite selection (space or comma separated); `./run` arguments override `E2E_SUITES` |
| `E2E_VERBOSE` | `0` | `1` logs every request, `2` also bodies (same as `-v` / `-vv`) |
| `E2E_BODY_PREVIEW` | `1200` | body characters printed for a failing check |
| `E2E_STRICT` | `false` | count known server bugs (KFAIL) and cleanup problems as failures (`--strict`) |
| `E2E_STRICT_CLEANUP` | `false` | only the second half of that: the run fails when test data could not be removed |
| `E2E_EXPECT_SKIPS` | — | the tests that may be skipped, as `<suite>/<test function>` (space or comma separated); any other SKIP fails the run and is listed under *Unexpected skips*. `none` allows no skip; unset, a SKIP never fails the run. A name that matches no test is a configuration error (exit code 2). A listed test may also run |
| `E2E_KEEP_DATA` | `false` | skip cleanup, for debugging (`--keep-data`) |
| `E2E_RESULTS_FILE` | — | write the per-test results there (`--results`) |
| `E2E_RATE_LIMIT_RETRIES` / `E2E_RATE_LIMIT_MAX_WAIT` | `6` / `90` | 429 handling |
| `E2E_RATE_LIMIT_BURST` | `false` | opt-in login-limiter test (see below) |
| `E2E_FEED` | `auto` | `off` (or `false` / `no` / `0`) skips the subscription fetch tests; `auto` (or `true` / `on` / `1`) runs them; anything else is a configuration error |
| `E2E_FEED_HOST` / `E2E_FEED_BIND` / `E2E_FEED_PORT` | auto | where the local feed server listens and how the server reaches it |
| `NO_COLOR` | — | disable colours (also off when stdout is not a terminal) |

## Output

```
== dav_caldav: MKCALENDAR, PUT/GET/DELETE + ETags, REPORTs, PROPPATCH, COPY/MOVE
  PASS  dav_caldav/PUT with If-None-Match: * creates (201 + ETag) (12ms)
  FAIL  dav_caldav/…
        ✗ expected HTTP 412, got 204
          > PUT http://…/dav/…/x.ics  [basic e2e-…-u1@example.test]
          < HTTP 204 …
  KFAIL dav_caldav/MKCALENDAR / MKCOL on an existing collection is refused (405) [known server bug F03, see e2e/FINDINGS.md]
  SKIP  subscriptions/… — server refuses private/loopback feed hosts (SSRF guard …)
…
PASS 370  FAIL 0  SKIP 3  KFAIL 0  XPASS 0  (429 retries: 0, re-logins after a revoked token: 3)
```

| Result | Meaning |
|---|---|
| PASS | the server behaves as documented / as the RFC requires |
| FAIL | it does not — a regression or a broken test; the run exits 1 |
| SKIP | not run, with the reason (feature disabled, external system needed, opt-in, an earlier step it builds on failed). Does not fail the run unless `E2E_EXPECT_SKIPS` is set |
| KFAIL | fails because of a **known server bug** listed in `FINDINGS.md`: every failed check is one of the test's *pinning* checks and the server answered exactly as documented (see [Known bugs in a test](#known-bugs-in-a-test)). The test asserts the *correct* behaviour so the bug stays visible. Does not fail the run unless `--strict` |
| XPASS | a known bug no longer reproduces: the run **fails** (exit 1) until the `known("F<nn>")` marker is removed and `FINDINGS.md` updated |

A failed check prints the request and the response (status, key headers, body
preview) and only fails *that* test; the run continues. With `--strict` the
known-bug markers only label the tests: a bug that still reproduces is a FAIL
(tagged with its F-number), a fixed one a plain PASS.

`re-logins after a revoked token` counts how often a user's REST session had to
be renewed (see [Sessions](#sessions-and-the-account-wide-logout)). A few are
normal: the auth suite's own throwaway accounts log out, and the cleanup then
re-authenticates them to delete them.

## Suites

| File | Suite | Covers |
|---|---|---|
| `tests/test_00_system.py` | system | `/health`, `/ready`, system settings, auth methods, about/open-source, security headers, unknown routes, SPA serving |
| `tests/test_10_auth.py` | auth | registration + validation, login, refresh rotation, logout (its access token is dead on REST, DAV and MCP), password change, forgot-password (the same answer for a known and an unknown address), reset/verify edges, setup on a configured server (409), OAuth surface, account deletion |
| `tests/test_15_credentials.py` | credentials | app passwords (scopes, revocation, isolation), CalDAV / CardDAV credentials (read vs read-write, protocol confinement, expiry, duplicates, lowercase-only usernames) |
| `tests/test_20_profile.py` | profile | profile get/patch, preferences, the set-once `timezone-default`, full backup export (ZIP content) |
| `tests/test_30_calendars.py` | calendars | calendar CRUD, validation, isolation, export, last-calendar guard, delete leaves nothing behind (a synced client's old token 404s, a calendar re-created at the same path or name is empty), `kind` (#170: create `tasks`/`both`/`events`/default, unknown kind 400, `event_count` 0 for a task list, PATCH widens to `both` and advances the getctag, narrowing 409) |
| `tests/test_35_events.py` | events | event CRUD, validation, If-Match, all-day, recurrence (expand, BYDAY, scope=this / this_and_future for update and delete), move, `GET /events/upcoming` (order, limit, `truncated`, shared calendars, 400 texts); event routes never serve a task (a task's UUID is an unknown event on every verb, no event create or move into a task list, no dated task in an event listing) |
| `tests/test_36_tasks.py` | tasks | tasks (#170): create/get/list (filters, paging, UTC `due`, all-day `due_date`), PATCH (null removes, no-op keeps the ETag), complete/uncomplete, the hard DELETE, refusals (400 texts, one 404 body for every miss, 412), repeating tasks (409, DAV bytes unchanged), sharing, `GET /tasks` and `GET /tasks/summary` (exact counts for a scratch user as of a fixed 2030 time), reminders relative to the due date, SEQUENCE, plain text, the REST ↔ DAV round trip (fields, ETags, foreign properties kept) and sync of deletions. Skipped as a whole against a server that predates #170 |
| `tests/test_37_alarms.py` | alarms | alarms / reminders (#169): `GET /alarms/upcoming` (auth, shape, `Cache-Control: no-store`, the default window, `until` and its +7 d clamp, 400 `Invalid 'until' value`, the 24 h look-back, own vs shared vs foreign calendars), the event `reminders` field (create, read back, replace, `[]` / `null` removal, validation texts, DAV-written VALARMs flagged non-editable and never removed, the limit of 10, an all-day move shifting an absolute one), all-day alarms in the calendar owner's time zone, one alarm per occurrence of a series, task alarms, and `POST /alarms/acknowledge` (204, per-user, idempotent, every 400 text, the 500-key limit). Events lie hours from now, so the suite does not depend on the date. |
| `tests/test_38_import_export.py` | import_export | .ics / .vcf import (raw body, JSON, multipart, duplicate handling skip / replace / duplicate, more objects than one write batch), export round trip, an import skipping the items a calendar's kind does not store (and a task list exporting its VTODOs) |
| `tests/test_40_addressbooks.py` | addressbooks | address book + contact CRUD, paging, photos (1 MB limit), move, contact search, last-book guard |
| `tests/test_42_birthdays.py` | birthdays | birthdays and contact dates (#254), with three accounts of its own: the generated Birthdays calendar (one event per contact and year, ages, no-year and Feb 29 birthdays, rename/recolour, refused delete/share/event writes over REST and CalDAV), the `birthday_reminder` preference as VALARMs, its public feed (`Cache-Control: private`, regenerate, disable), `GET /contact-dates/upcoming`, the reader's `PUT /addressbooks/:id/birthday-calendar`, a changed birthday (its event moves), a date already past this year, reminders per date and their alarms, a deleted contact and a revoked share, the backup without the generated calendar, and the MCP tool `list_upcoming_birthdays`. Dates are laid out from the server's own `today` |
| `tests/test_45_search.py` | search | unified search: all groups, no date window, recurring series, types, bounds, limits, isolation; tasks are never event hits, calendar hits carry `kind` |
| `tests/test_50_dav_discovery.py` | dav_discovery | `/.well-known/caldav|carddav` (GET and PROPFIND), OPTIONS/DAV header, principal, home sets, collection properties at Depth 0/1 |
| `tests/test_55_dav_caldav.py` | dav_caldav | MKCALENDAR / MKCOL, PUT/GET/HEAD/DELETE with ETag, If-Match, If-None-Match, UID conflicts, VTODO, the component set per calendar kind (PROPFIND, 403 `supported-calendar-component`, a VTODO-only MKCALENDAR is a task list), recurrence overrides, calendar-query (incl. the VTODO time-range), calendar-multiget, PROPPATCH, COPY/MOVE, REST↔DAV consistency, collection DELETE (old sync token 404s, re-created collection empty) |
| `tests/test_60_dav_carddav.py` | dav_carddav | the same for CardDAV: MKCOL, vCard 3/4, comma lists, addressbook-query / -multiget, photos over DAV, collection DELETE |
| `tests/test_70_dav_sync.py` | dav_sync | WebDAV-Sync: initial / empty / create / modify / delete deltas (one response per resource, with the ETag a GET returns), REST changes in DAV deltas, invalid tokens, `<limit>` truncation (507), ctag |
| `tests/test_75_dav_authz.py` | dav_authz | 401 shapes, malformed Authorization, accepted credential kinds, and cross-user isolation on every DAV verb (PROPFIND, REPORT, GET, PUT, DELETE, PROPPATCH, MKCALENDAR, traversal) |
| `tests/test_80_sharing.py` | sharing | calendar + address-book shares over REST and DAV (read vs read-write, owner-only collection writes, moves and imports into a read-only book, revocation, cascades), public calendar links (ETag/304, tasks in the feed), deleted owners |
| `tests/test_90_mcp.py` | mcp | MCP tokens, `POST /mcp` handshake/sessions, all tools cross-checked over REST (incl. creating, renaming and deleting calendars and address books, the calendar `kind` and the seven task tools), resources, JSON-RPC errors, the task tools refusing what REST refuses (repeating tasks, a read share, an event's id, an event calendar), `get_events` with one or no window bound (the earliest 200, `truncated`), misspelt tool arguments refused without side effects, batches, isolation (incl. owner-only collection management), revocation, token expiry |
| `tests/test_95_subscriptions.py` | subscriptions | URL validation, feed mirroring, read-only enforcement (REST, DAV, MCP), refresh deltas, unconditional manual refresh, changed URL, disabling, no alarms from a feed, failing feeds, isolation |
| `tests/test_99_ratelimit.py` | ratelimit | limiter headers; opt-in login-limiter burst |

Tests inside a suite run in file order, and some build on earlier ones (create →
read → update → delete). They hand ids and ETags to each other through the
module-scoped `st` fixture; a test whose predecessor failed is SKIPPED with
"precondition not met" rather than failing a second time.

## What is skipped, and why

| Test | Reason |
|---|---|
| web UI at `/` | when the target serves no SPA (e.g. a bare `go run`); the Docker image does |
| security headers | when `CALDAV_SECURITY_HEADERS_ENABLED=false` (or a proxy strips them) |
| subscription fetch tests | when no feed can be served from this machine (`E2E_FEED=off`, no usable local address) or the server refuses/cannot reach it: `allow_insecure_urls=false` (the local feed is plain http), `allow_private_hosts=false` (SSRF guard — a LAN/loopback feed is "private"), or no route back. URL validation always runs. To run them, start the server with `CALDAV_SUBSCRIPTIONS_ALLOW_PRIVATE_HOSTS=true` and `CALDAV_SUBSCRIPTIONS_ALLOW_INSECURE_URLS=true` and make sure `E2E_FEED_HOST` is reachable from it |
| forgot-password | when the target has SMTP: it would send a mail to the test address |
| rate-limit headers | when rate limiting is off on the target |
| login-limiter burst | opt-in (`E2E_RATE_LIMIT_BURST=true`): it sends ~11 failed logins for a throwaway, never-registered address, which also spends part of *this IP's* login allowance (20/min by default) for one window. Runs as the last suite |
| MCP / subscriptions suites | when the feature is disabled on the target (404 on its routes): every test of the suite is skipped with that reason. With MCP off, the birthdays suite skips its MCP test too. The alarms suite never skips: alarms are always on, so a 404 there is a failure |
| a test after a failed step | `t.need(st, …)` skips a test whose predecessor did not produce what it builds on ("precondition not met"); the predecessor's FAIL already fails the run, so read the first failure, not the skips |

A SKIP fails a run only when `E2E_EXPECT_SKIPS` is set and does not name the
test. Against a server where MCP or subscriptions are off, whole suites skip, so
a green run there proves less: the CI job runs with both on and allows only
three SKIPs (the web UI, the rate-limit headers, the opt-in burst).

Not covered at all (no test, skipped or otherwise): an OAuth/OIDC login, which
needs an external identity provider and a browser (the provider listing and
unknown-provider handling are tested), and the password-reset and
e-mail-verification round trips. They need the mailbox (an external system);
the endpoints' edge cases (anti-enumeration, bogus tokens) *are* tested.

COPY and MOVE are not implemented by the server (go-webdav answers 501); the
suite asserts that clean refusal and that the source stays in place.

## Data the suite leaves behind

Everything a test creates is registered on a cleanup stack and removed when the
session ends (calendars, address books, shares, public links, subscriptions,
app passwords, DAV credentials, MCP tokens), then the test accounts are deleted
through `DELETE /api/v1/users/me`, which also removes everything the account
still owns (calendars, address books, shares, credentials). What stays: the
user row itself is only **soft-deleted**, so the user rows (a dozen or more per
run) remain in the database, with the e-mail address and username replaced by
`deleted:<uuid>`.

None of it is reachable by anyone after the run. Only the display names
(`E2E …`) still show which rows these are; `E2E_USER_PREFIX` does not.

A cleanup step that fails (including an account that cannot be deleted because
the suite can no longer authenticate as it) is listed under *Cleanup problems*
in the summary: an account is only considered deleted after the server answered
the `DELETE /users/me` with 200/204. With `E2E_STRICT_CLEANUP=true` it fails the
run.

## Writing a test

A suite is a module `tests/test_NN_name.py` with a `DESCRIPTION` string; each
test is a function whose **docstring is its name in the results**. Fixtures:
`e2e` (the run: `raw`, `anon`, `req`, `uniq`, `cred_user`, `defer`, `create_user`,
`feed`), `u1` / `u2` (shared users), `t` (checks), `st` (state shared by the
suite's tests). `e2e.uniq(label)` is `<prefix>-<run id>-<label>`; a CalDAV/CardDAV
credential username must be lowercase letters `a`–`z` only, so use
`e2e.cred_user(label)` for those (the run tag spelled in letters, plus a label
of at most 12 lowercase letters).

```python
from harness.checks import known
from harness.data import PROPFIND_COLLECTION
from harness.xml import lp


def test_example(t, e2e, u1, u2):
    """PATCH renames, DAV shows the new name, the peer sees nothing"""
    cal = u1.mk_calendar(e2e.uniq("example"))          # cleanup registered
    r = u1.api("PATCH", f"/calendars/{cal['uuid']}", json={"name": "renamed", "color": "#00aa55"})
    if not t.status(r, 200):                            # stop this test if it failed
        return
    t.json(r, "name", "renamed")
    r = u1.dav("PROPFIND", f"{u1.home_cal}{cal['path']}/", depth=0, xml=PROPFIND_COLLECTION)
    t.status(r, 207)
    t.xpath(r, f"{lp('displayname')}[.='renamed']")
    t.status(u2.api("GET", f"/calendars/{cal['uuid']}"), 404)   # act as the second user


@known("F03")  # a documented server bug: KFAIL now, XPASS (= failure) once fixed
def test_mkcol_existing(t, u1):
    """MKCOL on an existing collection is refused (405)"""
    r = u1.dav("MKCOL", col)
    t.bug.status(r, 405, was=201)      # the pinning check: see "Known bugs in a test"
```

- **Requests** (`harness/session.py`, `harness/http.py`): `u.api` (REST under
  `/api/v1`, the user's JWT), `u.dav` (Basic auth with the user's app password),
  `e2e.raw` / `e2e.anon` (no credentials), `e2e.req` (any URL). Options:
  `json=` (object or raw string), `xml=`, `ics=`, `vcf=`, `data=` + `ctype=`,
  `files=` (multipart), `depth=`, `headers=`, `bearer=`, `basic=(user, pw)`,
  `retry=False` (no 429 handling), `path_as_is=True` (send `..` unnormalized).
  The result is a raw `Resp`: `status`, `content` (bytes), `text`, `json()`
  (plain `json.loads`), `hdr(name)`. **Never decode responses into typed models**
  — a model would silently drop unexpected fields, and an unexpected field is
  exactly what a leak looks like (F01 was found by scanning the raw body).
- **Users**: `u1` / `u2` are shared by all suites; `e2e.create_user("KEY")`
  makes a scratch user (deleted at the end). Fields: `email`, `password`,
  `username`, `token`, `apppw`, `home_cal`, `home_ab`; `u.require_dav()` creates
  the DAV app password in a suite fixture. **Never log out, refresh-rotate or
  change the password of `u1` / `u2`** — use a scratch user (see below).
- **Suite setup** (resources every test of a suite uses) lives in a
  module-scoped autouse fixture. If it fails, every test of that suite FAILs
  with the setup error and the other suites still run.
- **Factories** register their own cleanup and return the raw JSON:
  `u.mk_calendar(name)` (an event calendar; `kind="tasks"` or `kind="both"` for
  a collection that must take VTODOs), `u.mk_addressbook(name)`, `u.mk_event(cal_uuid, …)`,
  `u.mk_contact(ab_uuid, …)`. For anything else call
  `e2e.defer("description", e2e.cleanup_api, user, "DELETE", path)`.
- **Bodies** (`harness/data.py`): `ics_event` / `ics_vevent` / `ics_calendar`,
  `ics_todo(uid, summary)` (an undated VTODO), `ics_todo_due(uid, summary, due,
  *extra)` (a VTODO due `due`: `20300601` is a DATE, `20300601T100000Z` a
  date-time; `extra` adds lines such as `STATUS:…`, `DTSTART:…`, `PRIORITY:…`),
  `ics_todo_rrule(uid, summary, due, rrule, *extra)` (a repeating task),
  `ics_vtodo(uid, summary, *props)` (a bare VTODO block, e.g. next to
  `VTIMEZONE_BERLIN` for a `DUE;TZID=Europe/Berlin` task), `ical_lines(body)`
  (an iCalendar body unfolded into content lines), `vcard`, `sync_body` and the
  PROPFIND bodies. A query string with a UTC offset goes through
  `urllib.parse.urlencode` so its `+` is sent as `%2B` (a raw `+` arrives as a
  space).
- **Pin the exact status** with `t.status` wherever the server's answer is
  documented (a foreign collection is a 404, a refused request a 400, …).
  `t.status_class` and `t.status_not` are for probes where several answers are
  legitimate, such as junk paths outside `/api` and `/dav` (#277).
- **Checks** (`harness/checks.py`) record a failure and return `False` — they do
  not stop the test, so later steps (and cleanups) still run: `t.status(r, 201, 204)`,
  `t.status_class(r, "4xx")`, `t.status_not`, `t.json(r, "data.items[0].id", value)`,
  `t.jq(r, lambda j: …, msg)`, `t.nonempty`, `t.contains` / `t.not_contains`,
  `t.match(r, regex)`, `t.header(r, name, substring)`, `t.header_eq`,
  `t.eq` / `t.ne` / `t.true`, `t.xpath(r, expr)`, `t.xpath_count`,
  `t.xml_wellformed`. Build XPath namespace-agnostically with `lp("a", "b")`
  (`//*[local-name()='a']/…`) and `el("name")`; `xstr` / `xml_text` / `xcount`
  read values.
- **Flow**: `t.need(st, "name")` skips when an earlier step did not produce a
  value; `t.skip("reason")` skips; `t.abort(msg, r)` fails and stops.
- Names must be unique per run: use `e2e.uniq("label")` (prefix + run id).
- `t.contains` / `t.not_contains` refuse an empty needle (`'' in body` is always
  true, so such a check would prove nothing). `t.status_not`, `t.not_contains`
  and `t.header_absent` fail when there was no response at all, and
  `t.not_contains` on a 5xx too: a broken server hides everything.
  `t.nonempty` refuses `[]`, `{}`, `0` and `false` as well as `""` and `null`.

### Known bugs in a test

`@known("F<nn>")` marks a test that fails because of a documented server bug
(document it in `FINDINGS.md`); `t.known("F<nn>")` does the same from inside a
test when the bug only applies under a runtime condition. The checks that state
the bug go through **`t.bug`** — the *pinning* checks — and say what the server
is documented to do instead, so that only the documented bug can produce a KFAIL:

```python
@known("F12")
def test_notfound_status(t, u1):
    """unknown calendar is a 404 on every verb"""
    r = u1.api("PATCH", f"/calendars/{ZERO_UUID}", json={"name": "x"})
    t.bug.status(r, 404, was=400)   # documented: 400; any other status is a FAIL
```

Every check of `t` is available on `t.bug`. `status` takes the documented
status code(s) as `was=`; the others take a boolean, e.g.
`t.bug.true(n == 1, "no duplicate", was=n > 1)`; without `was` (e.g.
`t.bug.xpath(r, expr)`) failing the check *is* the documented bug.

The test is a strict `xfail(raises=KnownBug)`. `KnownBug` is raised only when
*every* failed check is a pinning check that saw the documented behaviour.
Everything else in a known test is an ordinary **FAIL**: a failed precondition
check, a factory's `SetupFailed`, a crash (`TypeError`, …), a 401, a pinning
check that saw neither the correct nor the documented response, and a known test
that returns before any pinning check ran. When the bug is fixed the pinning
checks pass: XPASS, and the run fails until the marker is removed.

### Sessions and the account-wide logout

Since #189 a logout with a live refresh token (or a bearer), a password change
and a password reset revoke **every** access token of the account, not just
one session's. So:

- `u.api(...)` recovers once from a REST 401 whose message says the *token* was
  rejected (`token revoked`, `token expired`, `invalid or expired token`): it
  refreshes (or logs in again) and repeats the request. Any other 401 — a wrong
  password in the body, a missing token — comes back unchanged, so
  authentication tests see exactly what the server said. To assert on one
  specific token, send it yourself: `e2e.req(..., bearer=token)`.
- Tests that log in, refresh, log out or change a password use their own
  scratch account (the auth suite has `ULOG`, `UA` and `UDEL`), never `u1` /
  `u2`, so other suites keep their sessions.

## Known server bugs

None open. Every finding the suite has made so far (F01–F31) is fixed; details are in [`FINDINGS.md`](FINDINGS.md). Their tests are ordinary regression tests now. A new bug is documented there and marked with `known("F<nn>")` until it is fixed.
