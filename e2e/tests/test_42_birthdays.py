"""Birthdays and contact dates (#254): the generated, read-only "Birthdays"
calendar over REST and CalDAV, its public feed, a shared address book with the
reader's own setting, GET /api/v1/contact-dates/upcoming and the MCP tool
list_upcoming_birthdays.

The suite has its own accounts (an owner, a reader, and a third one for the
tests that change dates and read alarms), so the calendar and the lists hold
exactly its contacts. Dates are laid out from the server's own "today" (the upcoming
route reports it), never on Feb 29 with a year, so it runs on any day."""

import io
import json
import zipfile
from datetime import date, timedelta
from types import SimpleNamespace

import pytest

from harness.checks import jpath
from harness.data import PROPFIND_COLLECTION, ical_lines, ics_event, vcard
from harness.session import ZERO_UUID, SetupFailed
from harness.xml import lp

DESCRIPTION = "birthday calendar (REST, CalDAV, feed), shared books, /contact-dates/upcoming, MCP list_upcoming_birthdays"

ITEM_KEYS = {"contact_id", "name", "address_book_id", "address_book_name", "label", "kind", "date",
             "next_occurrence", "years", "days_until"}


def near(today: date, days: int) -> date:
    """The day DAYS ahead, or the one after when that is Feb 29."""
    d = today + timedelta(days=days)
    return d + timedelta(days=1) if (d.month, d.day) == (2, 29) else d


def server_today(u) -> date:
    """The server's "today" for U, as GET /contact-dates/upcoming reports it."""
    r = u.api("GET", "/contact-dates/upcoming")
    try:
        return date.fromisoformat(r.jdict()["today"])
    except (KeyError, TypeError, ValueError):
        raise SetupFailed(f"GET /contact-dates/upcoming does not say what today is (HTTP {r.status})", r) from None


@pytest.fixture(autouse=True)
def fresh_today(bd):
    """Every test sees the current day, also when the run crosses midnight."""
    bd.today = server_today(bd.owner)


@pytest.fixture(scope="module")
def ch(e2e):
    """A third account with its own book, for the tests that change dates and read alarms."""
    u = e2e.create_user("bdaych")
    u.require_dav()
    return SimpleNamespace(user=u, book=u.mk_addressbook(e2e.uniq("bday-changes"))["UUID"])


@pytest.fixture(scope="module", autouse=True)
def bd(e2e):
    """An owner with one address book shared read-only with a reader. In it:
    Ada (a birthday with a year and a wedding anniversary), Noel (no year,
    written over CardDAV as phones do) and Leo (Feb 29)."""
    owner, reader = e2e.create_user("bday"), e2e.create_user("bdayr")
    owner.require_dav()
    today = server_today(owner)
    book = owner.mk_addressbook(e2e.uniq("bday-book"))
    soon, later = near(today, 5), near(today, 8)
    ada = owner.mk_contact(book["UUID"], "Ada Example", dates=[
        {"label": "Birthday", "date": f"1990-{soon:%m-%d}"},
        {"label": "Wedding anniversary", "date": f"2015-{later:%m-%d}", "reminder": "none"},
    ])
    r = owner.dav("PUT", f"{owner.home_ab}{book['Path']}/noel.vcf",
                  vcf=vcard("noel", "Noel Yearless", f"BDAY;X-APPLE-OMIT-YEAR=1604:1604-{later:%m-%d}"))
    if r.status not in (201, 204):
        raise SetupFailed(f"PUT of a vCard failed (HTTP {r.status})", r)
    owner.mk_contact(book["UUID"], "Leo Leap", birthday="2000-02-29")
    r = owner.api("POST", f"/addressbooks/{book['UUID']}/shares",
                  json={"user_identifier": reader.email, "permission": "read"})
    if r.status != 201 or not r.jdict().get("id"):
        raise SetupFailed(f"sharing the address book failed (HTTP {r.status})", r)
    return SimpleNamespace(owner=owner, reader=reader, today=today, soon=soon, later=later, book=book["UUID"],
                           ada=ada["id"], share=r.jdict()["id"])


# --- helpers --------------------------------------------------------------------

def birthday_calendar(u) -> dict:
    """The user's generated calendar ({} unless there is exactly one)."""
    cals = [c for c in u.api("GET", "/calendars/").jdict().get("calendars") or [] if c.get("generated") is True]
    return cals[0] if len(cals) == 1 else {}


def titles(u, cal_uuid, bd) -> list[str] | None:
    """"YYYY-MM-DD title" of every event of the calendar, sorted; None when the list fails."""
    r = u.api("GET", f"/calendars/{cal_uuid}/events?start={bd.today - timedelta(days=500)}T00:00:00Z"
                     f"&end={bd.today + timedelta(days=900)}T00:00:00Z")
    events = r.jdict().get("events")
    return sorted(f"{e['start'][:10]} {e['summary']}" for e in events) if isinstance(events, list) else None


def years_of(bd, month: int, day: int) -> list[date]:
    """The days a birthday falls on from one year back to two years ahead (Feb 29 on Feb 28 in other years)."""
    out, d = [], bd.today - timedelta(days=370)
    while d <= bd.today + timedelta(days=740):
        leapling = (month, day) == (2, 29) and d.month == 2 and (d + timedelta(days=1)).month == 3
        if leapling or (d.month, d.day) == (month, day):
            out.append(d)
        d += timedelta(days=1)
    return [d for d in out if shift(bd.today, -1) <= d <= shift(bd.today, 2)]


def shift(d: date, years: int) -> date:
    try:
        return d.replace(year=d.year + years)
    except ValueError:  # Feb 29
        return date(d.year + years, 2, 28)


def expected(bd) -> list[str]:
    ada = [f"{d} Ada Example ({d.year - 1990} years)" for d in years_of(bd, bd.soon.month, bd.soon.day)]
    noel = [f"{d} Noel Yearless" for d in years_of(bd, bd.later.month, bd.later.day)]
    leo = [f"{d} Leo Leap ({d.year - 2000} years)" for d in years_of(bd, 2, 29)]
    return sorted(ada + noel + leo)


# --- the calendar -----------------------------------------------------------------

def test_calendar(t, bd, st):
    """the generated Birthdays calendar: colour, kind, one all-day event per contact and year, ages"""
    r = bd.owner.api("GET", "/calendars/")
    if not t.status(r, 200):
        return
    cal = birthday_calendar(bd.owner)
    if not t.true(cal, "exactly one generated calendar is listed", r):
        return
    st.cal = cal
    for key, want in {"name": "Birthdays", "color": "#ffc107", "kind": "events", "subscribed": False}.items():
        t.eq(cal.get(key), want, f"calendar {key}")
    t.eq(titles(bd.owner, cal["uuid"], bd), expected(bd),
         "every birthday per year with the age when the year is known, Feb 29 on Feb 28 in other years, "
         "and no anniversary")


def test_calendar_edits(t, bd, st):
    """the calendar can be renamed and recoloured, but not deleted, shared or written to over REST"""
    t.need(st, "cal")
    uuid = st.cal["uuid"]
    r = bd.owner.api("PATCH", f"/calendars/{uuid}", json={"name": "Geburtstage", "color": "#aa00aa"})
    if t.status(r, 200):
        t.json(r, "name", "Geburtstage")
        t.json(r, "color", "#aa00aa")
    t.status(bd.owner.api("DELETE", f"/calendars/{uuid}", json={"confirmation": "DELETE"}), 400, msg="delete")
    t.status(bd.owner.api("POST", f"/calendars/{uuid}/shares",
                          json={"user_identifier": bd.reader.email, "permission": "read"}), 400, msg="share")
    t.status(bd.owner.api("POST", f"/calendars/{uuid}/events", json={
        "summary": "Intruder", "start": f"{bd.today}T10:00:00Z", "end": f"{bd.today}T11:00:00Z"}), 403, msg="create")
    t.eq(birthday_calendar(bd.owner).get("name"), "Geburtstage", "still there, renamed")
    t.eq(titles(bd.owner, uuid, bd), expected(bd), "the events are unchanged")


def test_caldav(t, bd, st):
    """CalDAV: read-only privileges, the event with its 09:00 reminder, PUT and DELETE are 403"""
    t.need(st, "cal")
    col = f"{bd.owner.home_cal}{st.cal['path']}/"
    r = bd.owner.dav("PROPFIND", col, depth=0, xml=PROPFIND_COLLECTION)
    if not t.status(r, 207):
        return
    t.xpath(r, lp("current-user-privilege-set", "**", "read"), "read privilege")
    t.xpath(r, f"not({lp('current-user-privilege-set', '**', 'write')})", "no write privilege")
    obj = f"{col}birthday-{bd.ada}-{bd.soon.year}.ics"
    r = bd.owner.dav("GET", obj)
    if not t.status(r, 200):
        return
    t.contains(r, f"UID:birthday-{bd.ada}-{bd.soon.year}@calcard", "the UID is stable per contact and year")
    t.contains(r, f"DTSTART;VALUE=DATE:{bd.soon:%Y%m%d}")
    t.contains(r, "TRIGGER:PT9H", "the default reminder, same day at 09:00")
    before = r.text
    t.status(bd.owner.dav("PUT", obj, ics=before.replace("Ada", "Eve")), 403, msg="PUT over an event")
    t.status(bd.owner.dav("PUT", f"{col}new.ics", ics=ics_event("new", "New", "20300101T100000Z", "20300101T110000Z")),
             403, msg="PUT of a new event")
    t.status(bd.owner.dav("DELETE", obj), 403, msg="DELETE of an event")
    t.status(bd.owner.dav("DELETE", col), 403, msg="DELETE of the collection")
    t.eq(bd.owner.dav("GET", obj).text, before, "the event is untouched")


def test_reminder_preference(t, bd, st):
    """the birthday_reminder preference rewrites the reminder of every event at once"""
    t.need(st, "cal")
    obj = f"{bd.owner.home_cal}{st.cal['path']}/birthday-{bd.ada}-{bd.soon.year}.ics"

    def choose(value):
        r = bd.owner.api("PATCH", "/users/me/preferences", json={"preferences": {"birthday_reminder": value}})
        return t.status(r, 200, msg=value)

    if choose("day_before_0900"):
        t.contains(bd.owner.dav("GET", obj), "TRIGGER:-PT15H", "the day before at 09:00")
    if choose("none"):
        r = bd.owner.dav("GET", obj)
        if t.status(r, 200):
            t.not_contains(r, "VALARM", "no reminder")
    choose("same_day_0900")
    t.status(bd.owner.api("PATCH", "/users/me/preferences", json={"preferences": {"birthday_reminder": "weekly"}}), 400,
             msg="an unknown option")


def test_feed(t, e2e, bd, st):
    """the public feed serves the birthdays, privately cached; a regenerated or disabled link is 404"""
    t.need(st, "cal")
    base = f"/calendars/{st.cal['uuid']}/public"
    r = bd.owner.api("POST", base, json={"enabled": True})
    old = r.jdict().get("token")
    if not t.status(r, 200) or not t.true(old, "the answer carries the token", r):
        return
    r = e2e.raw("GET", f"/public/calendar/{old}.ics")
    if t.status(r, 200):
        t.contains(r, f"SUMMARY:Ada Example ({bd.soon.year - 1990} years)")
        t.contains(r, "SUMMARY:Noel Yearless\r\n", "no age without a year")
        t.not_contains(r, "nniversary", "only birthdays")
        t.header(r, "Cache-Control", "private")
        t.true("public" not in r.hdr("Cache-Control"), "a secret link must not sit in a shared cache", r)
    r = bd.owner.api("POST", f"{base}/regenerate")
    new = r.jdict().get("token")
    if not t.status(r, 200) or not t.true(new and new != old, "a new token", r):
        return
    t.status(e2e.raw("GET", f"/public/calendar/{old}.ics"), 404, msg="the old link")
    t.status(e2e.raw("GET", f"/public/calendar/{new}.ics"), 200, msg="the new link")
    t.status(bd.owner.api("POST", base, json={"enabled": False}), 200)
    t.status(e2e.raw("GET", f"/public/calendar/{new}.ics"), 404, msg="disabled")


# --- upcoming dates -----------------------------------------------------------------

def test_upcoming(t, e2e, bd):
    """GET /contact-dates/upcoming: shape, order, years only when known, the reader sees the shared book"""
    t.status(e2e.anon("GET", "/contact-dates/upcoming"), 401)
    for u in (bd.owner, bd.reader):
        r = u.api("GET", "/contact-dates/upcoming?days=9")
        if not t.status(r, 200):
            continue
        j = r.jdict()
        t.eq(set(j), {"dates", "count", "today", "until", "truncated"}, "raw JSON with exactly these keys")
        t.eq(j.get("until"), str(date.fromisoformat(j["today"]) + timedelta(days=9)), "until = today + days")
        t.true(all(set(d) == ITEM_KEYS for d in j["dates"]), "every item carries every key", r)
        # Leo's Feb 29 may fall into the nine days; the others always do.
        got = [(d["name"], d["label"], d["kind"], d["next_occurrence"], d["years"], d["address_book_id"])
               for d in j["dates"] if d["name"] != "Leo Leap"]
        t.eq(got, [
            ("Ada Example", "Birthday", "birthday", str(bd.soon), bd.soon.year - 1990, bd.book),
            ("Ada Example", "Wedding anniversary", "other", str(bd.later), bd.later.year - 2015, bd.book),
            ("Noel Yearless", "Birthday", "birthday", str(bd.later), None, bd.book),
        ], f"the dates of {u.key}")
        t.eq([d["days_until"] for d in j["dates"]], sorted(d["days_until"] for d in j["dates"]), "sorted by days until")
    r = bd.owner.api("GET", "/contact-dates/upcoming?days=366&limit=1")
    t.jq(r, lambda j: j["count"] == 1 and j["truncated"] is True, "limit cuts the list and says so")
    for query, msg in {"days=0": "Invalid 'days' value", "days=367": "Invalid 'days' value",
                       "days=x": "Invalid 'days' value", "limit=0": "Invalid 'limit' value",
                       "limit=501": "Invalid 'limit' value"}.items():
        r = bd.owner.api("GET", f"/contact-dates/upcoming?{query}")
        if t.status(r, 400, msg=query):
            t.json(r, "error", msg)


def test_rollover(t, ch):
    """a date that has passed this year is listed at its next occurrence, today's as today"""
    u = ch.user
    today = server_today(u)
    gone = today - timedelta(days=1)
    if (gone.month, gone.day) == (2, 29):
        gone -= timedelta(days=1)
    ids = {"passed": u.mk_contact(ch.book, "Pia Passed", birthday=f"1990-{gone:%m-%d}")["id"]}
    if (today.month, today.day) != (2, 29):
        ids["today"] = u.mk_contact(ch.book, "Tom Today", birthday=f"1980-{today:%m-%d}")["id"]
    r = u.api("GET", "/contact-dates/upcoming?days=366")
    if t.status(r, 200) and t.eq(r.jdict().get("today"), str(today), "no midnight between the two requests"):
        got = {d["contact_id"]: (d["next_occurrence"], d["years"], d["days_until"]) for d in r.jdict()["dates"]}
        nxt = date(gone.year + 1, gone.month, gone.day)
        t.eq(got.get(ids["passed"]), (str(nxt), nxt.year - 1990, (nxt - today).days),
             "yesterday's birthday is next year's")
        if "today" in ids:
            t.eq(got.get(ids["today"]), (str(today), today.year - 1980, 0), "today's birthday is still today's")


# --- changes, reminders and alarms ---------------------------------------------------

def alarms_for(t, u, name) -> list[tuple] | None:
    """(object_type, trigger_at, summary) of the alarms of the next 7 days that mention NAME."""
    until = f"{server_today(u) + timedelta(days=20)}T00:00:00Z"  # clamped to now + 7 days
    r = u.api("GET", f"/alarms/upcoming?until={until}")
    if not t.status(r, 200):
        return None
    return sorted((a["object_type"], a["trigger_at"], a["summary"]) for a in r.jdict()["alarms"] if name in a["summary"])


def birthday_event(t, u, contact_id, year) -> list[str]:
    """The unfolded iCalendar lines of a contact's birthday event ([] with a failure recorded)."""
    cal = birthday_calendar(u)
    r = u.dav("GET", f"{u.home_cal}{cal.get('path')}/birthday-{contact_id}-{year}.ics")
    return ical_lines(r.text) if t.status(r, 200, msg=f"the birthday event of {year}") else []


def test_changed_birthday(t, ch):
    """changing a contact's birthday moves its events, ages and reminder; removing it removes them"""
    u = ch.user
    today = server_today(u)
    old, new = near(today, 2), near(today, 4)
    c = u.mk_contact(ch.book, "Mia Moved", birthday=f"1990-{old:%m-%d}")
    url, cal = f"/addressbooks/{ch.book}/contacts/{c['id']}", birthday_calendar(u)
    if not t.true(cal, "the account has a birthday calendar"):
        return
    window = SimpleNamespace(today=today)

    def mine():
        return [x for x in titles(u, cal["uuid"], window) or [] if "Mia Moved" in x]

    def want(day, born):
        return [f"{d} Mia Moved ({d.year - born} years)" for d in years_of(window, day.month, day.day)]

    t.eq(mine(), want(old, 1990), "before the change")
    t.eq(alarms_for(t, u, "Mia Moved"), [("event", f"{old}T09:00:00Z", f"Mia Moved ({old.year - 1990} years)")],
         "one reminder, on the day at 09:00")
    if not t.status(u.api("PATCH", url, json={"birthday": f"1991-{new:%m-%d}"}), 200):
        return
    t.eq(mine(), want(new, 1991), "every event moved to the new day with the new age, none stayed behind")
    lines = birthday_event(t, u, c["id"], new.year)
    t.true(f"DTSTART;VALUE=DATE:{new:%Y%m%d}" in lines, f"CalDAV serves the new day: {lines}")
    t.eq(alarms_for(t, u, "Mia Moved"), [("event", f"{new}T09:00:00Z", f"Mia Moved ({new.year - 1991} years)")],
         "the reminder moved along")
    if t.status(u.api("PATCH", url, json={"birthday": ""}), 200, msg="removing the birthday"):
        t.eq(mine(), [], "no event is left")
        t.eq(alarms_for(t, u, "Mia Moved"), [], "and no reminder")


def test_date_reminders(t, ch):
    """each date's own reminder wins over the default; other dates have an alarm of their own, birthdays only their event's"""
    u = ch.user
    day = near(server_today(u), 3)
    before, md = day - timedelta(days=1), f"{day:%m-%d}"
    c = u.mk_contact(ch.book, "Rita Reminder", dates=[
        {"label": "Birthday", "date": f"1990-{md}", "reminder": "day_before_0900"},
        {"label": "Anniversary", "date": f"2015-{md}"},
        {"label": "Name day", "date": f"2016-{md}", "reminder": "day_before_0900"},
        {"label": "Moving day", "date": f"2017-{md}", "reminder": "none"},
    ])
    q = u.mk_contact(ch.book, "Quinn Quiet", dates=[{"label": "Birthday", "date": f"1990-{md}", "reminder": "none"}])
    lines = birthday_event(t, u, c["id"], day.year)
    t.true("TRIGGER:-PT15H" in lines, f"the birthday's own reminder, the day before at 09:00: {lines}")
    lines = birthday_event(t, u, q["id"], day.year)
    t.true(lines and "BEGIN:VALARM" not in lines, f"a birthday with reminder none has no VALARM: {lines}")
    t.eq(alarms_for(t, u, "Quinn Quiet"), [], "and no alarm")
    t.eq(alarms_for(t, u, "Rita Reminder"), sorted([
        ("event", f"{before}T09:00:00Z", f"Rita Reminder ({day.year - 1990} years)"),
        ("contact_date", f"{day}T09:00:00Z", "Anniversary: Rita Reminder"),
        ("contact_date", f"{before}T09:00:00Z", "Name day: Rita Reminder"),
    ]), "the birthday once (from its event), the anniversary by default on the day, the name day the day before")
    r = u.api("GET", f"/alarms/upcoming?until={day + timedelta(days=10)}T00:00:00Z")
    a = next((a for a in r.jdict().get("alarms") or [] if a["summary"] == "Anniversary: Rita Reminder"), {})
    t.eq((a.get("object_id"), a.get("address_book_uuid"), a.get("start_date"), a.get("all_day"), a.get("calendar_uuid")),
         (c["id"], ch.book, str(day), True, ""), "a contact date's alarm names the contact and its book, no calendar")


def test_backup(t, ch):
    """the full backup leaves the generated Birthdays calendar out"""
    u = ch.user
    cal = birthday_calendar(u)
    r = u.api("GET", "/users/me/export")
    if not t.status(r, 200) or not t.true(cal, "the account has a birthday calendar"):
        return
    try:
        zf = zipfile.ZipFile(io.BytesIO(r.content))
        names, calendars = zf.namelist(), [c["name"] for c in json.loads(zf.read("metadata.json"))["calendars"]]
    except (zipfile.BadZipFile, KeyError, ValueError, TypeError) as e:
        return t.fail(f"the backup cannot be read: {e!r}")
    t.true("calendars/Personal.ics" in names and "Personal" in calendars, f"control: a normal calendar is in it: {names}")
    t.eq([n for n in names if cal["name"] in n], [], "no file for the generated calendar")
    t.true(cal["name"] not in calendars, f"nor an entry in metadata.json: {calendars}")


# --- the MCP tool --------------------------------------------------------------------

def tool(t, e2e, token, args) -> tuple[bool, str]:
    """list_upcoming_birthdays → (is_error, payload text)."""
    r = e2e.req("POST", f"{e2e.base}/mcp", bearer=token, headers={"Accept": "application/json, text/event-stream"},
                json={"jsonrpc": "2.0", "id": 1, "method": "tools/call",
                      "params": {"name": "list_upcoming_birthdays", "arguments": args}})
    t.status(r, 200)
    return jpath(r.json(), "result.isError") is True, jpath(r.json(), "result.content[0].text") or ""


def mcp_token(t, e2e, u) -> str:
    """A fresh MCP token of U; skips the test when MCP is disabled on the target."""
    r = e2e.raw("POST", "/mcp", json='{"jsonrpc":"2.0","id":1,"method":"ping"}')
    if r.status in (404, 405):
        t.skip(f"POST /mcp is not routed (HTTP {r.status}): MCP disabled on the target (CALDAV_MCP_ENABLED=false)")
    r = u.api("POST", "/mcp-tokens/", json={"name": e2e.uniq("bday-mcp")})
    if r.status != 201 or not r.jdict().get("token"):
        t.abort("no MCP token", r)
    e2e.defer("revoke MCP token", e2e.cleanup_api, u, "DELETE", f"/mcp-tokens/{r.jdict()['id']}")
    return r.jdict()["token"]


def test_mcp_tool(t, e2e, bd):
    """list_upcoming_birthdays: birthdays only, 183 days by default, other dates on request, errors"""
    token = mcp_token(t, e2e, bd.reader)
    err, text = tool(t, e2e, token, {"days": 9, "address_book_id": bd.book})
    if t.eq(err, False, text):
        out = json.loads(text)
        got = [(b["name"], b["birthday"], b["next_occurrence"], b["age"]) for b in out["birthdays"] if b["name"] != "Leo Leap"]
        t.eq(got, [("Ada Example", f"1990-{bd.soon:%m-%d}", str(bd.soon), bd.soon.year - 1990),
                   ("Noel Yearless", f"--{bd.later:%m-%d}", str(bd.later), None)], "birthdays, not the anniversary")
        t.eq(out["birthdays"][0]["days_until"], (date.fromisoformat(out["birthdays"][0]["next_occurrence"])
                                                 - date.fromisoformat(out["today"])).days, "days_until")
    err, text = tool(t, e2e, token, {})
    if t.eq(err, False, text):
        out = json.loads(text)
        t.eq(date.fromisoformat(out["until"]) - date.fromisoformat(out["today"]), timedelta(days=183), "default horizon")
    err, text = tool(t, e2e, token, {"days": 9, "include_other_dates": True})
    if t.eq(err, False, text):
        t.true("Wedding anniversary" in [d["label"] for d in json.loads(text)["dates"]], f"the other dates: {text[:300]}")
    err, text = tool(t, e2e, token, {"address_book_id": ZERO_UUID})
    t.eq((err, text), (True, f"No address book with id {ZERO_UUID} is readable by you."), "an unreadable book is an error")
    for args in ({"days": 0}, {"days": 367}, {"limit": 0}, {"days": "9"}):
        t.eq(tool(t, e2e, token, args)[0], True, f"{args} is refused")


# --- shared books --------------------------------------------------------------------

def test_reader_setting(t, bd):
    """PUT …/birthday-calendar hides a shared book from the reader's calendar only; the lists still have it"""
    path = f"/addressbooks/{bd.book}/birthday-calendar"
    cal = birthday_calendar(bd.reader)
    owner_cal = birthday_calendar(bd.owner)
    if not t.true(cal and owner_cal, "both users have a birthday calendar"):
        return
    t.eq(titles(bd.reader, cal["uuid"], bd), expected(bd), "a shared book is shown by default")
    r = bd.reader.api("PUT", path, json={"show_in_birthday_calendar": False})
    if t.status(r, 200):
        t.eq(r.json(), {"show_in_birthday_calendar": False}, "raw JSON answer")
    r = bd.reader.api("GET", "/addressbooks/")
    t.jq(r, lambda j: [b["show_in_birthday_calendar"] for b in j["addressbooks"] if b["UUID"] == bd.book] == [False],
         "the address book list carries the setting")
    t.eq(titles(bd.reader, cal["uuid"], bd), [], "hidden for the reader")
    t.eq(titles(bd.owner, owner_cal["uuid"], bd), expected(bd), "the owner is unaffected")
    t.jq(bd.reader.api("GET", "/contact-dates/upcoming?days=9"), lambda j: j["count"] >= 3, "the widget still lists it")
    t.status(bd.reader.api("PUT", path, json={"show_in_birthday_calendar": True}), 200)
    t.eq(titles(bd.reader, cal["uuid"], bd), expected(bd), "shown again")
    t.status(bd.reader.api("PUT", path, json={}), 400, msg="the field is required")
    t.status(bd.owner.api("PUT", path, json={"show_in_birthday_calendar": False}), 400, msg="the caller's own book")
    t.status(bd.reader.api("PUT", f"/addressbooks/{ZERO_UUID}/birthday-calendar", json={"show_in_birthday_calendar": False}),
             404, msg="an unknown book")


def test_leaves_with_contact_and_share(t, bd):
    """a deleted contact and a revoked share leave the calendars at once"""
    cal, owner_cal = birthday_calendar(bd.reader), birthday_calendar(bd.owner)
    if not t.true(cal and owner_cal, "both users have a birthday calendar"):
        return
    without_ada = [e for e in expected(bd) if "Ada" not in e]
    if not t.status(bd.owner.api("DELETE", f"/addressbooks/{bd.book}/contacts/{bd.ada}"), 204):
        return
    t.eq(titles(bd.owner, owner_cal["uuid"], bd), without_ada, "owner, contact deleted")
    t.eq(titles(bd.reader, cal["uuid"], bd), without_ada, "reader, contact deleted")
    if not t.status(bd.owner.api("DELETE", f"/addressbooks/{bd.book}/shares/{bd.share}"), 204):
        return
    t.eq(titles(bd.reader, cal["uuid"], bd), [], "reader, share revoked")
    t.jq(bd.reader.api("GET", "/contact-dates/upcoming?days=366"), lambda j: j["count"] == 0, "nor in the widget")
    t.eq(titles(bd.owner, owner_cal["uuid"], bd), without_ada, "the owner keeps the rest")
