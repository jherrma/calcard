"""Import (.ics / .vcf: raw body, JSON {data}, multipart upload, duplicate
handling) and export (calendar .ics, address book .vcf) round trips."""

from types import SimpleNamespace
from urllib.parse import unquote

import pytest

from harness.data import PROPFIND_LIST, ical_lines, ics_calendar, ics_event, ics_vevent, ics_vtodo, sync_body, vcard
from harness.xml import el, evaluate, lp, xstr

DESCRIPTION = "calendar/contact import (body, JSON, multipart, duplicates) and export"

pytestmark = pytest.mark.usefixtures("u1", "u2")


@pytest.fixture(scope="module", autouse=True)
def imp(e2e, u1):
    """U1's import calendar and address book."""
    return SimpleNamespace(cal=u1.mk_calendar(e2e.uniq("import")), ab=u1.mk_addressbook(e2e.uniq("import-book")))


def _ics_two(tag: str) -> str:
    return ("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//CalCard e2e//EN\r\n"
            f"BEGIN:VEVENT\r\nUID:{tag}-1@e2e\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20300301T090000Z\r\n"
            f"DTEND:20300301T100000Z\r\nSUMMARY:Imported one {tag}\r\nEND:VEVENT\r\n"
            f"BEGIN:VEVENT\r\nUID:{tag}-2@e2e\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20300302T090000Z\r\n"
            f"DTEND:20300302T100000Z\r\nSUMMARY:Imported two {tag}\r\nEND:VEVENT\r\n"
            "END:VCALENDAR\r\n")


def _summaries(t, u, cal_uuid):
    """Sorted summaries of the calendar's events in 2030, '|'-joined; None with a failure recorded when the list fails."""
    r = u.api("GET", f"/calendars/{cal_uuid}/events?start=2030-01-01T00:00:00Z&end=2031-01-01T00:00:00Z&expand=false")
    if not t.status(r, 200, msg="listing the calendar's events") or not t.jq(r, lambda j: isinstance(j["events"], list)):
        return None
    return "|".join(sorted(e["summary"] for e in r.json()["events"]))


def _import(u, cal_uuid, ics, query=""):
    return u.api("POST", f"/calendars/{cal_uuid}/import{query}", data=ics, ctype="text/calendar")


def test_cal_body(t, e2e, u1, imp, st):
    """calendar import from a text/calendar body"""
    r = _import(u1, imp.cal["uuid"], _ics_two(e2e.run_id))
    if not t.status(r, 200):
        return
    st.cal_imported = True
    t.json(r, "total", 2)
    t.json(r, "imported", 2)
    t.json(r, "failed", 0)
    t.eq(_summaries(t, u1, imp.cal["uuid"]), f"Imported one {e2e.run_id}|Imported two {e2e.run_id}",
         "both events must be listed")


def test_cal_skip(t, e2e, u1, imp, st):
    """re-import skips duplicates by UID (default)"""
    t.need(st, "cal_imported")
    r = _import(u1, imp.cal["uuid"], _ics_two(e2e.run_id))
    if not t.status(r, 200):
        return
    t.json(r, "imported", 0)
    t.json(r, "skipped", 2)
    t.eq(_summaries(t, u1, imp.cal["uuid"]), f"Imported one {e2e.run_id}|Imported two {e2e.run_id}",
         "no duplicates may appear")


def test_cal_replace(t, e2e, u1, imp):
    """duplicate_handling=replace overwrites by UID"""
    ics = _ics_two(e2e.run_id).replace("Imported one", "Replaced one")
    r = _import(u1, imp.cal["uuid"], ics, "?duplicate_handling=replace")
    if not t.status(r, 200):
        return
    t.json(r, "imported", 2)
    t.eq(_summaries(t, u1, imp.cal["uuid"]), f"Imported two {e2e.run_id}|Replaced one {e2e.run_id}",
         "the replaced event carries the new summary, no duplicate")


def test_cal_json_multipart(t, e2e, u1):
    """calendar import from JSON {data} and multipart upload"""
    cal2 = u1.mk_calendar(e2e.uniq("import-json"))
    r = u1.api("POST", f"/calendars/{cal2['uuid']}/import",
               json={"data": ics_event(e2e.uniq("json-import"), "From JSON", "20300401T090000Z", "20300401T100000Z")})
    if not t.status(r, 200):
        return
    t.json(r, "imported", 1)
    upload = ics_event(e2e.uniq("multipart"), "From upload", "20300402T090000Z", "20300402T100000Z")
    r = u1.api("POST", f"/calendars/{cal2['uuid']}/import", files={"file": ("upload.ics", upload, "text/calendar")})
    if not t.status(r, 200):
        return
    t.json(r, "imported", 1)
    t.eq(_summaries(t, u1, cal2["uuid"]), "From JSON|From upload")


def test_cal_invalid(t, u1, imp):
    """calendar import rejects garbage and empty bodies"""
    c = imp.cal["uuid"]
    t.status(_import(u1, c, "BEGIN:VCALENDAR garbage"), 400)
    t.status(u1.api("POST", f"/calendars/{c}/import"), 400, msg="no import data")
    t.status(u1.api("POST", f"/calendars/{c}/import", json='{"data":""}'), 400, msg="empty data")


def test_cal_duplicate(t, e2e, u1):
    """duplicate_handling=duplicate stores a second copy under a new UID"""
    cal, tag = u1.mk_calendar(e2e.uniq("import-dup")), e2e.uniq("dup")
    ics = _ics_two(tag)
    for query, n in (("", 2), ("?duplicate_handling=duplicate", 2)):
        r = _import(u1, cal["uuid"], ics, query)
        if not t.status(r, 200) or not t.json(r, "imported", n, f"import {query or 'into the empty calendar'}"):
            return
    one, two = f"Imported one {tag}", f"Imported two {tag}"
    t.eq(_summaries(t, u1, cal["uuid"]), f"{one}|{one}|{two}|{two}", "every event is there twice")
    r = u1.api("GET", f"/calendars/{cal['uuid']}/export")
    uids = [line[4:] for line in ical_lines(r.text) if line.startswith("UID:")]
    t.eq(len(set(uids)), 4, f"four different UIDs: {uids}")
    t.true({f"{tag}-1@e2e", f"{tag}-2@e2e"} <= set(uids), f"the originals keep theirs: {uids}")


# More than one write batch of the server (200 objects), and not a multiple of it.
MANY = 450


def test_cal_many(t, e2e, u1):
    """an import of several hundred events stores every one of them"""
    cal, tag = u1.mk_calendar(e2e.uniq("import-many")), e2e.uniq("many")
    names = [f"Event {i:03d}" for i in range(MANY)]
    r = _import(u1, cal["uuid"], ics_calendar(*(ics_vevent(f"{tag}-{i}@e2e", name, "20300601T100000Z", "20300601T110000Z")
                                                for i, name in enumerate(names))))
    if not t.status(r, 200):
        return
    t.eq((r.jdict().get("total"), r.jdict().get("imported"), r.jdict().get("failed")), (MANY, MANY, 0),
         "total, imported, failed")
    t.eq(_summaries(t, u1, cal["uuid"]), "|".join(names), "every event is stored, once")
    # The sync log knows them too: a DAV client gets every one.
    r = u1.dav("REPORT", f"{u1.home_cal}{cal['path']}/", depth=1, xml=sync_body())
    if t.status(r, 207):
        t.xpath_count(r, lp("response"), MANY, "objects in an initial sync")


def test_cal_overrides(t, e2e, u1):
    """import keeps recurrence exceptions (RECURRENCE-ID)"""
    rec = u1.mk_calendar(e2e.uniq("import-rec"))
    uid = f"{e2e.uniq('series')}@e2e"
    ics = ("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//CalCard e2e//EN\r\nBEGIN:VEVENT\r\n"
           f"UID:{uid}\r\nDTSTAMP:20260101T000000Z\r\nDTSTART:20300701T100000Z\r\nDTEND:20300701T110000Z\r\n"
           "RRULE:FREQ=DAILY;COUNT=3\r\nSUMMARY:Series\r\nEND:VEVENT\r\nBEGIN:VEVENT\r\n"
           f"UID:{uid}\r\nDTSTAMP:20260101T000000Z\r\nRECURRENCE-ID:20300702T100000Z\r\nDTSTART:20300702T150000Z\r\n"
           "DTEND:20300702T160000Z\r\nSUMMARY:Series (moved)\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
    r = _import(u1, rec["uuid"], ics)
    if not t.status(r, 200):
        return
    t.json(r, "failed", 0)
    # One calendar object per UID (RFC 4791 4.1): the counts are per object, so
    # the series with its override is one item, not two (F14).
    t.json(r, "total", 1, "a series with its override counts as one object")
    t.json(r, "skipped", 0, "the RECURRENCE-ID override is part of the series, not a duplicate")
    r = u1.api("GET", f"/calendars/{rec['uuid']}/events?start=2030-06-30T00:00:00Z&end=2030-07-10T00:00:00Z&expand=true")
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: len([x for x in j["events"] if x.get("uid") == uid]) == 3, "the series has 3 instances")

    def moved(j):
        e = [x for x in j["events"] if x.get("recurrence_id") == "20300702T100000Z"][0]
        return e["summary"] == "Series (moved)" and e["start"] == "2030-07-02T15:00:00Z"

    t.jq(r, moved, "the overridden instance must keep its moved time and summary")


def test_cal_vtimezone(t, e2e, u1):
    """imported TZID events keep their VTIMEZONE"""
    tz = u1.mk_calendar(e2e.uniq("import-tz"))
    uid = f"{e2e.uniq('tz')}@e2e"
    ics = ("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//CalCard e2e//EN\r\nBEGIN:VTIMEZONE\r\nTZID:Europe/Berlin\r\n"
           "BEGIN:STANDARD\r\nDTSTART:19701025T030000\r\nRRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\n"
           "TZOFFSETFROM:+0200\r\nTZOFFSETTO:+0100\r\nTZNAME:CET\r\nEND:STANDARD\r\nBEGIN:DAYLIGHT\r\n"
           "DTSTART:19700329T020000\r\nRRULE:FREQ=YEARLY;BYMONTH=3;BYDAY=-1SU\r\nTZOFFSETFROM:+0100\r\n"
           "TZOFFSETTO:+0200\r\nTZNAME:CEST\r\nEND:DAYLIGHT\r\nEND:VTIMEZONE\r\nBEGIN:VEVENT\r\n"
           f"UID:{uid}\r\nDTSTAMP:20260101T000000Z\r\nDTSTART;TZID=Europe/Berlin:20300601T100000\r\n"
           "DTEND;TZID=Europe/Berlin:20300601T110000\r\nSUMMARY:Berlin morning\r\nEND:VEVENT\r\nEND:VCALENDAR\r\n")
    r = _import(u1, tz["uuid"], ics)
    if not t.status(r, 200):
        return
    r = u1.api("GET", f"/calendars/{tz['uuid']}/events?start=2030-05-01T00:00:00Z&end=2030-07-01T00:00:00Z")
    t.jq(r, lambda j: j["events"][0]["start"] in ("2030-06-01T10:00:00+02:00", "2030-06-01T08:00:00Z"),
         "the local time must be interpreted in Europe/Berlin")
    # RFC 5545 3.2.19: every TZID used needs its VTIMEZONE in the object.
    r = u1.dav("GET", f"{u1.home_cal}{tz['path']}/{uid}.ics")
    if not t.status(r, 200):
        return
    t.contains(r, "TZID=Europe/Berlin")
    t.contains(r, "BEGIN:VTIMEZONE", "the stored object references TZID=Europe/Berlin, so it must carry its VTIMEZONE")


def test_cal_no_dtstamp(t, e2e, u1):
    """import adds the DTSTAMP an event lacks (UTC) instead of failing"""
    cal = u1.mk_calendar(e2e.uniq("import-nostamp"))
    uid = f"{e2e.uniq('nostamp')}@e2e"
    ics = ics_calendar(f"BEGIN:VEVENT\r\nUID:{uid}\r\nDTSTART:20300801T100000Z\r\nDTEND:20300801T110000Z\r\n"
                       "SUMMARY:No stamp\r\nEND:VEVENT\r\n")
    r = _import(u1, cal["uuid"], ics)
    if not t.status(r, 200):
        return
    t.json(r, "imported", 1, "RFC 5545 requires DTSTAMP, but many real exports omit it")
    t.json(r, "failed", 0)
    r = u1.api("GET", f"/calendars/{cal['uuid']}/export")
    if not t.status(r, 200):
        return
    t.contains(r, f"UID:{uid}")
    # RFC 5545 3.8.7.2: DTSTAMP is a UTC date-time.
    t.match(r, r"DTSTAMP:\d{8}T\d{6}Z\r?\n", "the added DTSTAMP must be in UTC")


def test_cal_unsafe_uid(t, e2e, u1):
    """imported UIDs with '/', '..', spaces or '?' stay reachable over CalDAV"""
    cal = u1.mk_calendar(e2e.uniq("import-uids"))
    tag = e2e.uniq("uid")
    uids = [f"{tag}/slash@e2e", f"../{tag}-up@e2e", f"{tag} space?@e2e", f"{tag}-plain@e2e"]
    ics = ics_calendar(*(ics_vevent(u, "Odd UID", "20300901T100000Z", "20300901T110000Z") for u in uids))
    r = _import(u1, cal["uuid"], ics)
    if not t.status(r, 200):
        return
    t.json(r, "imported", len(uids))
    col = f"{u1.home_cal}{cal['path']}/"
    r = u1.dav("PROPFIND", col, depth=1, xml=PROPFIND_LIST)
    if not t.status(r, 207):
        return
    hrefs = [h for h in evaluate(r, f"{lp('response', 'href')}/text()") or [] if unquote(h).rstrip("/") != col.rstrip("/")]
    found = []
    for href in hrefs:
        # A UID used verbatim as the resource name put '/' into the path (404)
        # and let ".." climb out of the collection.
        if not t.true(unquote(href).startswith(col), f"href {href} must lie inside {col}"):
            continue
        g = u1.dav("GET", href)
        if t.status(g, 200, msg=f"GET {href}"):
            found += [line[4:] for line in g.text.splitlines() if line.startswith("UID:")]
    t.eq(sorted(found), sorted(uids), "every imported event must be reachable at its href")
    t.true(any(unquote(h) == f"{col}{tag}-plain@e2e.ics" for h in hrefs), "a URL-safe UID keeps <uid>.ics")
    r = _import(u1, cal["uuid"], ics)
    if t.status(r, 200):
        t.json(r, "skipped", len(uids), "re-import matches the objects by UID, whatever their path")


def test_cal_component_skip(t, e2e, u1):
    """import into a task list skips the events, an event calendar the tasks (#170); a task list exports its VTODOs"""
    tag = e2e.uniq("kinds")
    ics = ics_calendar(ics_vevent(f"{tag}-ev@e2e", f"Imported meeting {tag}", "20300401T090000Z", "20300401T100000Z"),
                       ics_vtodo(f"{tag}-todo@e2e", f"Imported chore {tag}", "DUE:20300402T170000Z"))
    tasks = u1.mk_calendar(e2e.uniq("import-tasks"), kind="tasks")
    events = u1.mk_calendar(e2e.uniq("import-events"))
    for cal, kept, skipped, reason in ((tasks, "todo", (0, "ev", "meeting"), "This calendar does not store events"),
                                       (events, "ev", (1, "todo", "chore"), "This calendar does not store tasks")):
        r = _import(u1, cal["uuid"], ics)
        if not t.status(r, 200, msg=f"import into {cal['name']}"):
            continue
        t.eq((r.jdict().get("total"), r.jdict().get("imported"), r.jdict().get("skipped"), r.jdict().get("failed")),
             (2, 1, 1, 0), f"{cal['name']}: one imported, one skipped")
        index, uid, word = skipped
        t.eq(r.jdict().get("errors"), [{"index": index, "uid": f"{tag}-{uid}@e2e",
                                        "summary": f"Imported {word} {tag}", "error": reason}],
             f"{cal['name']}: the skipped item and the reason")
    r = u1.api("GET", f"/calendars/{tasks['uuid']}/tasks?status=all")
    t.jq(r, lambda j: [x["uid"] for x in j["tasks"]] == [f"{tag}-todo@e2e"], "the task list holds the task only")
    t.eq(_summaries(t, u1, tasks["uuid"]), "", "and no event")
    t.eq(_summaries(t, u1, events["uuid"]), f"Imported meeting {tag}", "the event calendar holds the event only")

    r = u1.api("GET", f"/calendars/{tasks['uuid']}/export")
    if t.status(r, 200, msg="export of a task list"):
        t.contains(r, "BEGIN:VTODO", "a task list's export holds its VTODOs")
        t.contains(r, f"UID:{tag}-todo@e2e")
        t.not_contains(r, "BEGIN:VEVENT")


def test_cal_roundtrip(t, e2e, u1, imp, st):
    """export → import round trip preserves UIDs and summaries"""
    t.need(st, "cal_imported")
    r = u1.api("GET", f"/calendars/{imp.cal['uuid']}/export")
    if not t.status(r, 200):
        return
    exported = r.text
    rt = u1.mk_calendar(e2e.uniq("roundtrip"))
    r = _import(u1, rt["uuid"], exported)
    if not t.status(r, 200):
        return
    t.json(r, "failed", 0)
    t.eq(_summaries(t, u1, rt["uuid"]), _summaries(t, u1, imp.cal["uuid"]), "re-imported calendar must match the original")
    r = u1.api("GET", f"/calendars/{rt['uuid']}/export")
    t.contains(r, f"UID:{e2e.run_id}-1@e2e", "UIDs survive the round trip")


def _vcf_two(tag: str) -> str:
    return (f"BEGIN:VCARD\r\nVERSION:3.0\r\nUID:{tag}-c1\r\nFN:Ada Import{tag}\r\nN:Import{tag};Ada;;;\r\n"
            f"EMAIL;TYPE=work:ada-{tag}@example.test\r\nEND:VCARD\r\n"
            f"BEGIN:VCARD\r\nVERSION:3.0\r\nUID:{tag}-c2\r\nFN:Bob Import{tag}\r\nN:Import{tag};Bob;;;\r\n"
            "TEL;TYPE=cell:+49 30 1234567\r\nEND:VCARD\r\n")


def test_vcf(t, e2e, u1, u2, imp, st):
    """contact import from a text/vcard body"""
    ab = imp.ab["UUID"]
    r = u1.api("POST", f"/addressbooks/{ab}/import", data=_vcf_two(e2e.run_id), ctype="text/vcard")
    if not t.status(r, 200):
        return
    st.vcf_imported = True
    t.json(r, "total", 2)
    t.json(r, "imported", 2)
    r = u1.api("GET", f"/addressbooks/{ab}/contacts?limit=100")
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: sorted(c["formatted_name"] for c in j["Contacts"])
         == [f"Ada Import{e2e.run_id}", f"Bob Import{e2e.run_id}"])
    r = u1.api("POST", f"/addressbooks/{ab}/import", data=_vcf_two(e2e.run_id), ctype="text/vcard")
    t.json(r, "skipped", 2, "re-importing the same UIDs is skipped")
    r = u2.api("POST", f"/addressbooks/{ab}/import", data=_vcf_two("x"), ctype="text/vcard")
    t.status(r, 404, msg="U2 importing into U1's address book")


def test_vcf_export(t, e2e, u1, u2, imp, st):
    """address book export contains the contacts"""
    t.need(st, "vcf_imported")
    ab = imp.ab["UUID"]
    r = u1.api("GET", f"/addressbooks/{ab}/export")
    if not t.status(r, 200):
        return
    t.header(r, "Content-Type", "vcard")
    t.contains(r, "BEGIN:VCARD")
    t.contains(r, f"FN:Ada Import{e2e.run_id}")
    t.contains(r, f"UID:{e2e.run_id}-c2")
    r = u2.api("GET", f"/addressbooks/{ab}/export")
    t.status(r, 404, msg="U2 exporting U1's address book")
    t.not_contains(r, f"Ada Import{e2e.run_id}")


def test_vcf_duplicates(t, e2e, u1):
    """contact import: replace overwrites by UID (same CardDAV URL, new ETag), duplicate stores a copy under a new UID"""
    ab, tag = u1.mk_addressbook(e2e.uniq("import-dup-book")), e2e.run_id
    path, uid = f"/addressbooks/{ab['UUID']}", f"{tag}-dup"

    def imp_card(name, query):
        return u1.api("POST", f"{path}/import{query}", data=vcard(uid, name), ctype="text/vcard")

    def contacts():
        r = u1.api("GET", f"{path}/contacts?limit=100")
        return r.jdict().get("Contacts") or [] if t.status(r, 200) else []

    def members():
        """href → ETag of the book's cards over CardDAV."""
        r = u1.dav("REPORT", f"{u1.home_ab}{ab['Path']}/", depth=1, xml=sync_body())
        t.status(r, 207)
        return {xstr(x, f"string({el('href')})"): xstr(x, "string(.//*[local-name()='getetag'])")
                for x in evaluate(r, lp("response")) or []}

    # A client's own file name, which the import could not derive from the UID.
    if not t.status(u1.dav("PUT", f"{u1.home_ab}{ab['Path']}/client-name.vcf", vcf=vcard(uid, "First Version")), 201):
        return
    first = members()
    r = imp_card("Second Version", "?duplicate_handling=replace")
    if t.status(r, 200):
        t.json(r, "imported", 1, "replace counts as imported")
    now = contacts()
    t.eq([(c["uid"], c["formatted_name"]) for c in now], [(uid, "Second Version")], "replaced, not added")
    second = members()
    t.eq(list(second), list(first), "a CardDAV client sees an update at the same URL")
    t.ne(second, first, "with a new ETag")
    r = imp_card("Third Version", "?duplicate_handling=duplicate")
    if t.status(r, 200):
        t.json(r, "imported", 1, "a duplicate counts as imported")
    now = contacts()
    t.eq(sorted(c["formatted_name"] for c in now), ["Second Version", "Third Version"], "the copy stands next to the original")
    t.eq(len({c["uid"] for c in now}), 2, "under a UID of its own")


def test_vcf_many(t, e2e, u1):
    """an import of several hundred contacts stores every one of them"""
    ab, tag = u1.mk_addressbook(e2e.uniq("import-many-book")), e2e.uniq("manyc")
    names = [f"Person {i:03d}" for i in range(MANY)]
    r = u1.api("POST", f"/addressbooks/{ab['UUID']}/import", ctype="text/vcard",
               data="".join(vcard(f"{tag}-{i}", name) for i, name in enumerate(names)))
    if not t.status(r, 200):
        return
    t.eq((r.jdict().get("total"), r.jdict().get("imported"), r.jdict().get("failed")), (MANY, MANY, 0),
         "total, imported, failed")
    r = u1.api("GET", f"/addressbooks/{ab['UUID']}/export")
    if t.status(r, 200):
        t.eq(sorted(line[3:] for line in ical_lines(r.text) if line.startswith("FN:")), names, "every contact is stored, once")


def test_vcf_invalid(t, e2e, u1):
    """contact import refuses cards without VERSION or with vCard 2.1, with a reason"""
    ab = u1.mk_addressbook(e2e.uniq("import-invalid"))["UUID"]
    tag = e2e.run_id
    vcf = (f"BEGIN:VCARD\r\nUID:{tag}-nover\r\nFN:No Version{tag}\r\nEND:VCARD\r\n"
           f"BEGIN:VCARD\r\nVERSION:2.1\r\nUID:{tag}-v21\r\nFN:Old Card{tag}\r\nN:Card{tag};Old;;;\r\nEND:VCARD\r\n"
           f"BEGIN:VCARD\r\nVERSION:4.0\r\nUID:{tag}-ok\r\nFN:Valid Card{tag}\r\nEND:VCARD\r\n")
    r = u1.api("POST", f"/addressbooks/{ab}/import", data=vcf, ctype="text/vcard")
    if not t.status(r, 200):
        return
    t.json(r, "total", 3)
    t.json(r, "imported", 1)
    t.json(r, "failed", 2, "a card without VERSION (RFC 6350 6.7.9) and a 2.1 card must fail")
    reasons = {e.get("uid"): e.get("error", "") for e in (r.jdict().get("errors") or [])}
    t.true("VERSION" in reasons.get(f"{tag}-nover", ""), "the missing VERSION is named", r)
    t.true("2.1" in reasons.get(f"{tag}-v21", ""), "the unsupported version is named", r)
    r = u1.api("GET", f"/addressbooks/{ab}/contacts?limit=100")
    if t.status(r, 200):
        t.jq(r, lambda j: [c["formatted_name"] for c in j["Contacts"]] == [f"Valid Card{tag}"],
             "only the valid card is stored")


def test_vcf_no_fn(t, e2e, u1):
    """contact import derives a missing FN from N"""
    ab = u1.mk_addressbook(e2e.uniq("import-no-fn"))["UUID"]
    tag = e2e.run_id
    r = u1.api("POST", f"/addressbooks/{ab}/import",
               data=f"BEGIN:VCARD\r\nVERSION:3.0\r\nUID:{tag}-nofn\r\nN:Lovelace{tag};Ada;;;\r\nEND:VCARD\r\n",
               ctype="text/vcard")
    if not t.status(r, 200):
        return
    t.json(r, "imported", 1)
    r = u1.api("GET", f"/addressbooks/{ab}/export")
    if t.status(r, 200):
        t.contains(r, f"FN:Ada Lovelace{tag}", "FN is required (RFC 6350 6.2.1); derived from N")
