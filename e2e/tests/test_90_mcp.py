"""MCP (story 104): access-token CRUD and the JSON-RPC endpoint at /mcp —
handshake, sessions, tools (cross-checked through REST, including the
calendar / address-book collection tools, the calendar kind and the task
tools of #170), resources, protocol errors, isolation between users,
revocation."""

import json
import random
import time
import uuid
from datetime import timedelta
from email.utils import parsedate_to_datetime
from types import SimpleNamespace
from urllib.parse import urlencode

import pytest

from harness.checks import jpath
from harness.data import ics_calendar, ics_todo_rrule, ics_vtodo
from harness.http import NOT_JSON

DESCRIPTION = "MCP tokens + POST /mcp: handshake, tools, resources, sessions, isolation"

pytestmark = pytest.mark.usefixtures("u1", "u2")

_DEFAULT = object()


@pytest.fixture(scope="module", autouse=True)
def mc(e2e, u1, u2):
    """Feature detection, then one calendar and one address book for the tools.
    (The bash suite reported a disabled MCP as ONE skipped test, "MCP
    endpoint"; here every test of the suite is skipped with that reason.)"""
    r = e2e.raw("POST", "/mcp", json='{"jsonrpc":"2.0","id":1,"method":"ping"}')
    if r.status in (404, 405):
        pytest.skip(f"POST /mcp is not routed (HTTP {r.status}) — MCP disabled on the target (CALDAV_MCP_ENABLED=false)")
    cal = u1.mk_calendar(e2e.uniq("mcp-cal"))
    ab = u1.mk_addressbook(e2e.uniq("mcp-book"))
    return SimpleNamespace(cal=cal["uuid"], ab=ab["UUID"])


def mcp_call(e2e, st, body, tok=_DEFAULT, sess=_DEFAULT):
    """POST /mcp (token / session default to the suite's current ones; pass '' for none)."""
    tok = getattr(st, "mc_token", "") if tok is _DEFAULT else tok
    sess = getattr(st, "mc_session", "") if sess is _DEFAULT else sess
    headers = {"Accept": "application/json, text/event-stream"}
    if sess:
        headers["Mcp-Session-Id"] = sess
    return e2e.req("POST", f"{e2e.base}/mcp", json=body, bearer=tok or None, headers=headers)


def mcp_tool(e2e, st, name, args, rid=None, tok=_DEFAULT, sess=_DEFAULT):
    """tools/call → (resp, is_error, payload text). is_error is None when the
    response is not JSON-RPC at all."""
    rid = random.randrange(32768) if rid is None else rid
    r = mcp_call(e2e, st, {"jsonrpc": "2.0", "id": rid, "method": "tools/call",
                           "params": {"name": name, "arguments": args}}, tok, sess)
    j = r.json()
    if j is NOT_JSON:
        return r, None, ""
    is_err = jpath(j, "result.isError") is True
    text = jpath(j, "result.content[0].text")
    return r, is_err, text if isinstance(text, str) else ""


def pj(payload, path):
    """jq-like read of the tool payload (JSON text)."""
    try:
        return jpath(json.loads(payload), path)
    except ValueError:
        return None


def test_token_create(t, e2e, u1, st):
    """token: create returns the secret once (calcard_mcp_…)"""
    r = u1.api("POST", "/mcp-tokens/", json={"name": e2e.uniq("mcp-client")})
    if not t.status(r, 201):
        return
    st.mc_token, st.mc_token_id = r.jdict().get("token") or "", r.jdict().get("id") or ""
    e2e.defer("revoke MCP token", e2e.cleanup_api, u1, "DELETE", f"/mcp-tokens/{st.mc_token_id}")
    if not st.mc_token.startswith("calcard_mcp_"):
        t.fail(f"token must start with calcard_mcp_, got '{st.mc_token[:16]}…'")
    t.nonempty(r, "token_prefix")


def test_token_list(t, u1, st):
    """token: list shows the prefix, never the secret"""
    t.need(st, "mc_token_id")
    r = u1.api("GET", "/mcp-tokens/")
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: len([x for x in j["tokens"] if x["id"] == st.mc_token_id]) == 1)
    t.not_contains(r, st.mc_token, "the secret must never be listed")


def test_token_validation(t, e2e, u1, u2, st):
    """token: validation and cross-user revoke"""
    t.status(u1.api("POST", "/mcp-tokens/", json='{"name":""}'), 400, msg="a name is required")
    t.status(u1.api("POST", "/mcp-tokens/", json='{"name":"   "}'), 400, msg="a whitespace-only name is no name")
    t.status(u1.api("POST", "/mcp-tokens/", json='{"name":"x","expires_at":"2020-01-01T00:00:00Z"}'), 400,
             msg="expires_at must be in the future")
    t.status(u1.api("POST", "/mcp-tokens/", json='{"name":"x","expires_at":"next week"}'), 400,
             msg="expires_at must be RFC 3339")
    t.need(st, "mc_token_id")
    t.status(u2.api("DELETE", f"/mcp-tokens/{st.mc_token_id}"), 404, msg="another user cannot revoke the token")
    t.status(e2e.anon("GET", "/mcp-tokens/"), 401)


def test_unauth(t, e2e, st):
    """unauthenticated /mcp is 401 with a Bearer challenge"""
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":1,"method":"initialize"}', "", "")
    if not t.status(r, 401):
        return
    t.header(r, "WWW-Authenticate", "Bearer")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":1,"method":"initialize"}', "calcard_mcp_not-a-real-token", "")
    t.status(r, 401, msg="an unknown token")


def test_initialize(t, e2e, st):
    """initialize returns protocol version, capabilities and a session"""
    t.need(st, "mc_token")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18",'
                          '"capabilities":{},"clientInfo":{"name":"calcard-e2e","version":"1"}}}', st.mc_token, "")
    if not t.status(r, 200):
        return
    st.mc_session = r.hdr("Mcp-Session-Id")
    if not st.mc_session:
        t.fail("initialize must return an Mcp-Session-Id header", r)
    t.json(r, "jsonrpc", "2.0")
    t.json(r, "id", 1)
    t.json(r, "result.protocolVersion", "2025-06-18")
    t.json(r, "result.serverInfo.name", "calcard")
    t.jq(r, lambda j: "tools" in j["result"]["capabilities"] and "resources" in j["result"]["capabilities"])


def test_initialized(t, e2e, st):
    """notifications/initialized is accepted with 202 and no body"""
    t.need(st, "mc_session")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","method":"notifications/initialized"}')
    if not t.status(r, 202):
        return
    if r.text:
        t.fail(f"a notification must get an empty body, got '{r.text[:80]}'")


def test_ping(t, e2e, st):
    """ping answers an empty result"""
    t.need(st, "mc_session")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":2,"method":"ping"}')
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: j["result"] == {} and "error" not in j)


TOOLS = ["list_calendars", "get_events", "create_event", "update_event", "delete_event", "search_events",
         "list_address_books", "get_contacts", "search_contacts", "create_contact", "update_contact",
         "delete_contact", "find_free_slots", "create_calendar", "update_calendar", "delete_calendar",
         "create_address_book", "update_address_book", "delete_address_book",
         "list_tasks", "create_task", "update_task", "complete_task", "uncomplete_task", "delete_task",
         "get_task_summary", "list_upcoming_birthdays"]


def test_tools_list(t, e2e, st):
    """tools/list advertises the 27 tools with object schemas"""
    t.need(st, "mc_session")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":3,"method":"tools/list"}')
    if not t.status(r, 200):
        return
    for name in TOOLS:
        t.jq(r, lambda j, n=name: n in [x["name"] for x in j["result"]["tools"]], f"tool {name} must be advertised")
    t.jq(r, lambda j: len(j["result"]["tools"]) == len(TOOLS), f"exactly {len(TOOLS)} tools are advertised")
    t.jq(r, lambda j: all(x["inputSchema"]["type"] == "object" and len(x["description"]) > 0
                          for x in j["result"]["tools"]),
         "every tool needs a description and an object input schema")


def test_create_event(t, e2e, u1, st, mc):
    """create_event over MCP is visible over REST"""
    t.need(st, "mc_session")
    r, err, payload = mcp_tool(e2e, st, "create_event", {
        "calendar_id": mc.cal, "title": "MCP standup", "start": "2030-06-05T09:00:00Z",
        "end": "2030-06-05T09:30:00Z", "location": "Room 1"})
    if not t.status(r, 200):
        return
    if not t.eq(err, False, f"create_event must succeed: {payload[:200]}"):
        return
    st.mc_event_id = pj(payload, "event.id")
    if not st.mc_event_id:
        t.fail(f"create_event must return the event id: {payload}")
    r = u1.api("GET", f"/calendars/{mc.cal}/events?start=2030-06-01T00:00:00Z&end=2030-07-01T00:00:00Z")
    t.jq(r, lambda j: len([e for e in j["events"] if e["summary"] == "MCP standup" and e["location"] == "Room 1"]) == 1,
         "the event written through MCP must be visible over REST")


def test_search_events(t, e2e, st, mc):
    """search_events and get_events find it"""
    t.need(st, "mc_event_id")
    _, err, payload = mcp_tool(e2e, st, "search_events", {"query": "standup"})
    if not t.eq(err, False):
        return
    titles = pj(payload, "matches")
    try:
        found = "MCP standup" in [m["event"]["title"] for m in titles]
    except (TypeError, KeyError):
        found = False
    if not found:
        t.fail(f"search_events must find the event: {payload[:300]}")
    _, err, payload = mcp_tool(e2e, st, "get_events", {"calendar_id": mc.cal, "start": "2030-06-01T00:00:00Z",
                                                        "end": "2030-07-01T00:00:00Z"})
    if not t.eq(err, False, f"get_events: {payload[:200]}"):
        return
    if "MCP standup" not in payload:
        t.fail(f"get_events must list the event: {payload[:300]}")
    _, err, payload = mcp_tool(e2e, st, "list_calendars", {})
    if mc.cal not in payload:
        t.fail("list_calendars must include the calendar")


def test_get_events_open_window(t, e2e, u1, st):
    """get_events without start and/or end leaves that side open (#293)"""
    t.need(st, "mc_session")
    cal = u1.mk_calendar(e2e.uniq("mcp-window"))["uuid"]
    u1.mk_event(cal, "Late", "2032-03-01T09:00:00Z", "2032-03-01T10:00:00Z")
    u1.mk_event(cal, "Early", "2001-03-01T09:00:00Z", "2001-03-01T10:00:00Z")
    for window, want in (({}, ["Early", "Late"]), ({"start": "2030-01-01"}, ["Late"]),
                         ({"end": "2030-01-01T00:00:00Z"}, ["Early"])):
        _, err, payload = mcp_tool(e2e, st, "get_events", {"calendar_id": cal, **window})
        if t.eq(err, False, f"get_events {window}: {payload[:200]}"):
            t.eq([ev["title"] for ev in pj(payload, "events") or []], want, f"get_events with the window {window}")
            t.eq(pj(payload, "truncated"), None, f"nothing was cut from {window}")


def test_get_events_endless_series(t, e2e, u1, st):
    """get_events without an end cuts an endless series at 200, earliest first (#293)"""
    t.need(st, "mc_session")
    cal = u1.mk_calendar(e2e.uniq("mcp-endless"))["uuid"]
    u1.mk_event(cal, "Daily", "2030-01-01T08:00:00Z", "2030-01-01T08:15:00Z", recurrence={"frequency": "DAILY"})
    u1.mk_event(cal, "Single", "2030-01-02T09:00:00Z", "2030-01-02T10:00:00Z")
    for window, want in (({}, ["Daily", "Daily", "Single", "Daily"]),
                         ({"start": "2030-01-02"}, ["Daily", "Single", "Daily", "Daily"])):
        _, err, payload = mcp_tool(e2e, st, "get_events", {"calendar_id": cal, **window})
        if t.eq(err, False, f"get_events {window}: {payload[:200]}"):
            titles = [ev["title"] for ev in pj(payload, "events") or []]
            t.eq(len(titles), 200, f"occurrences returned for {window}")
            t.eq(titles[:4], want, f"the earliest events of both objects for {window}")
            t.eq(pj(payload, "truncated"), True, f"the cut is reported for {window}")


def test_free_slots(t, e2e, st):
    """find_free_slots skips the busy time"""
    t.need(st, "mc_event_id")
    _, err, payload = mcp_tool(e2e, st, "find_free_slots", {"start": "2030-06-05T09:00:00Z",
                                                             "end": "2030-06-05T12:00:00Z", "duration_minutes": 60})
    if not t.eq(err, False, f"find_free_slots: {payload[:200]}"):
        return
    slots = pj(payload, "free_slots")
    ok = isinstance(slots, list) and len(slots) == 1 and isinstance(slots[0], dict) \
        and slots[0].get("start") == "2030-06-05T09:30:00Z"
    if not ok:
        t.fail(f"the 09:00–09:30 event must leave exactly 09:30–12:00 free: {payload}")


def test_update_delete_event(t, e2e, u1, st, mc):
    """update_event / delete_event round trip"""
    t.need(st, "mc_event_id")
    _, err, payload = mcp_tool(e2e, st, "update_event", {"event_id": st.mc_event_id, "title": "MCP standup (moved)"})
    if not t.eq(err, False, f"update_event: {payload[:200]}"):
        return
    r = u1.api("GET", f"/calendars/{mc.cal}/events/{st.mc_event_id}")
    t.json(r, "summary", "MCP standup (moved)", "REST must see the MCP update")
    _, err, payload = mcp_tool(e2e, st, "delete_event", {"event_id": st.mc_event_id})
    if not t.eq(err, False, f"delete_event: {payload[:200]}"):
        return
    r = u1.api("GET", f"/calendars/{mc.cal}/events/{st.mc_event_id}")
    t.status(r, 404, msg="the event deleted over MCP is gone")


def test_contacts(t, e2e, u1, st, mc):
    """contact tools: create, search, update, delete"""
    t.need(st, "mc_session")
    _, err, payload = mcp_tool(e2e, st, "create_contact", {"address_book_id": mc.ab, "first_name": "Jane",
                                                            "last_name": "Mcpsmith", "email": "jane.mcp@example.test"})
    if not t.eq(err, False, f"create_contact: {payload[:200]}"):
        return
    cid = pj(payload, "contact.id")
    r = u1.api("GET", f"/addressbooks/{mc.ab}/contacts/{cid}")
    if not t.status(r, 200, msg="the contact created over MCP exists in REST"):
        return
    _, err, payload = mcp_tool(e2e, st, "search_contacts", {"query": "mcpsmith"})
    matches = pj(payload, "matches")
    if not (isinstance(matches, list) and len(matches) >= 1):
        t.fail(f"search_contacts must find it: {payload[:200]}")
    _, err, payload = mcp_tool(e2e, st, "update_contact", {"contact_id": cid, "last_name": "Mcpjones"})
    t.eq(err, False, f"update_contact: {payload[:200]}")
    _, err, payload = mcp_tool(e2e, st, "get_contacts", {"address_book_id": mc.ab})
    if "Mcpjones" not in payload:
        t.fail(f"get_contacts must show the update: {payload[:200]}")
    _, err, payload = mcp_tool(e2e, st, "delete_contact", {"contact_id": cid})
    t.eq(err, False, f"delete_contact: {payload[:200]}")
    r = u1.api("GET", f"/addressbooks/{mc.ab}/contacts/{cid}")
    t.status(r, 404, msg="the contact deleted over MCP is gone")


def test_calendar_collection(t, e2e, u1, st):
    """collection tools: create / update / delete a calendar, cross-checked over REST"""
    t.need(st, "mc_session")
    name = e2e.uniq("mcp-coll-cal")
    _, err, payload = mcp_tool(e2e, st, "create_calendar", {"name": name, "description": "e2e collection tools",
                                                             "color": "#10b981", "timezone": "Europe/Berlin"})
    if not t.eq(err, False, f"create_calendar: {payload[:200]}"):
        return
    cal = pj(payload, "calendar.id")
    if not cal:
        t.fail(f"create_calendar must return the calendar id: {payload[:200]}")
        return
    e2e.defer(f"delete calendar '{name}'", e2e.cleanup_api, u1, "DELETE", f"/calendars/{cal}",
              json={"confirmation": "DELETE"})
    t.eq(pj(payload, "calendar.permission"), "owner", "the creator owns the new calendar")
    r = u1.api("GET", f"/calendars/{cal}")
    if not t.status(r, 200, msg="the calendar created over MCP exists in REST"):
        return
    t.json(r, "name", name)
    t.json(r, "color", "#10b981")
    t.json(r, "timezone", "Europe/Berlin")
    _, err, payload = mcp_tool(e2e, st, "list_calendars", {})
    if cal not in payload:
        t.fail("list_calendars must include the new calendar")

    _, err, payload = mcp_tool(e2e, st, "update_calendar", {"calendar_id": cal, "name": f"{name} renamed"})
    if not t.eq(err, False, f"update_calendar: {payload[:200]}"):
        return
    r = u1.api("GET", f"/calendars/{cal}")
    t.json(r, "name", f"{name} renamed", "REST must see the MCP rename")
    t.json(r, "color", "#10b981", "a partial update keeps the colour")
    t.json(r, "timezone", "Europe/Berlin", "a partial update keeps the timezone")
    _, err, payload = mcp_tool(e2e, st, "update_calendar", {"calendar_id": cal, "color": "green"})
    t.eq(err, True, "an invalid colour must be refused")
    t.eq(payload, "invalid hex color format, expected #RRGGBB", "the REST 400 text, nothing more")

    _, err, payload = mcp_tool(e2e, st, "create_event", {"calendar_id": cal, "title": "Collection probe",
                                                          "start": "2030-07-01T18:00:00Z", "end": "2030-07-01T19:00:00Z"})
    if not t.eq(err, False, f"create_event in the new calendar: {payload[:200]}"):
        return
    ev = pj(payload, "event.id")

    _, err, payload = mcp_tool(e2e, st, "delete_calendar", {"calendar_id": cal, "confirmation": "yes"})
    t.eq(err, True, "a delete without the DELETE confirmation must be refused")
    t.status(u1.api("GET", f"/calendars/{cal}"), 200, msg="an unconfirmed delete changes nothing")
    _, err, payload = mcp_tool(e2e, st, "delete_calendar", {"calendar_id": cal, "confirmation": "DELETE"})
    if not t.eq(err, False, f"delete_calendar: {payload[:200]}"):
        return
    t.status(u1.api("GET", f"/calendars/{cal}"), 404, msg="the calendar deleted over MCP is gone")
    t.status(u1.api("GET", f"/calendars/{cal}/events/{ev}"), 404, msg="its event went with it")
    _, err, payload = mcp_tool(e2e, st, "list_calendars", {})
    if cal in payload:
        t.fail("list_calendars must no longer include the deleted calendar")


def test_address_book_collection(t, e2e, u1, st):
    """collection tools: create / update / delete an address book, cross-checked over REST"""
    t.need(st, "mc_session")
    name = e2e.uniq("mcp-coll-book")
    _, err, payload = mcp_tool(e2e, st, "create_address_book", {"name": name, "description": "e2e collection tools"})
    if not t.eq(err, False, f"create_address_book: {payload[:200]}"):
        return
    ab = pj(payload, "address_book.id")
    if not ab:
        t.fail(f"create_address_book must return the book id: {payload[:200]}")
        return
    e2e.defer(f"delete address book '{name}'", e2e.cleanup_api, u1, "DELETE", f"/addressbooks/{ab}",
              json={"confirmation": "DELETE"})
    r = u1.api("GET", f"/addressbooks/{ab}")
    if not t.status(r, 200, msg="the address book created over MCP exists in REST"):
        return
    t.json(r, "Name", name)
    t.json(r, "Description", "e2e collection tools")
    _, err, payload = mcp_tool(e2e, st, "list_address_books", {})
    if ab not in payload:
        t.fail("list_address_books must include the new book")

    _, err, payload = mcp_tool(e2e, st, "update_address_book", {"address_book_id": ab, "description": "renamed desc"})
    if not t.eq(err, False, f"update_address_book: {payload[:200]}"):
        return
    r = u1.api("GET", f"/addressbooks/{ab}")
    t.json(r, "Name", name, "a partial update keeps the name")
    t.json(r, "Description", "renamed desc", "REST must see the MCP update")

    _, err, payload = mcp_tool(e2e, st, "create_contact", {"address_book_id": ab, "first_name": "Collection",
                                                            "last_name": "Probe"})
    if not t.eq(err, False, f"create_contact in the new book: {payload[:200]}"):
        return
    cid = pj(payload, "contact.id")

    _, err, payload = mcp_tool(e2e, st, "delete_address_book", {"address_book_id": ab})
    t.eq(err, True, "a delete without the DELETE confirmation must be refused")
    t.status(u1.api("GET", f"/addressbooks/{ab}"), 200, msg="an unconfirmed delete changes nothing")
    _, err, payload = mcp_tool(e2e, st, "delete_address_book", {"address_book_id": ab, "confirmation": "DELETE"})
    if not t.eq(err, False, f"delete_address_book: {payload[:200]}"):
        return
    t.status(u1.api("GET", f"/addressbooks/{ab}"), 404, msg="the book deleted over MCP is gone")
    t.status(u1.api("GET", f"/addressbooks/{ab}/contacts/{cid}"), 404, msg="its contact went with it")


NARROWING = "Cannot narrow a calendar's component set"
RECURRING = "Repeating tasks cannot be completed here yet. Complete it in your task app."


def _same_task(t, want, got, msg):
    """A task as one surface answers it equals the other's; created_at and
    updated_at are compared as instants (PostgreSQL keeps microseconds)."""
    def strip(d):
        return {k: v for k, v in (d or {}).items() if k not in ("created_at", "updated_at")}

    def micro(v):
        head, _, frac = (v or "").rstrip("Z").partition(".")
        return head, (frac + "000000")[:6]
    t.eq(strip(got), strip(want), msg)
    for key in ("created_at", "updated_at"):
        t.eq(micro((got or {}).get(key)), micro((want or {}).get(key)), f"{msg}: {key}")


def test_calendar_kind(t, e2e, u1, st, mc):
    """calendar kind over MCP: list_calendars reports it; create_calendar tasks; update_calendar both; no narrowing"""
    t.need(st, "mc_session")
    _, err, payload = mcp_tool(e2e, st, "list_calendars", {})
    cals = pj(payload, "calendars") or []
    t.eq(next((c.get("kind") for c in cals if c.get("id") == mc.cal), None), "events",
         f"list_calendars reports the kind: {payload[:300]}")
    t.true(cals and all(c.get("kind") in ("events", "tasks", "both") for c in cals), "every calendar carries a kind")

    made = {}
    for kind in ("tasks", None):
        name = e2e.uniq(f"mcp-kind-{kind or 'default'}")
        args = {"name": name, **({"kind": kind} if kind else {})}
        _, err, payload = mcp_tool(e2e, st, "create_calendar", args)
        if not t.eq(err, False, f"create_calendar {args}: {payload[:200]}"):
            return
        cid = pj(payload, "calendar.id")
        e2e.defer(f"delete calendar '{name}'", e2e.cleanup_api, u1, "DELETE", f"/calendars/{cid}",
                  json={"confirmation": "DELETE"})
        made[kind] = cid
        want = ("tasks", "VTODO") if kind else ("events", "VEVENT")
        t.eq(pj(payload, "calendar.kind"), want[0], f"create_calendar {args} answers the kind")
        r = u1.api("GET", f"/calendars/{cid}")
        t.eq((r.jdict().get("kind"), r.jdict().get("supported_components")), want, f"REST sees create_calendar {args}")

    _, err, payload = mcp_tool(e2e, st, "update_calendar", {"calendar_id": made[None], "kind": "both"})
    if t.eq(err, False, f"update_calendar kind both: {payload[:200]}"):
        r = u1.api("GET", f"/calendars/{made[None]}")
        t.eq((r.jdict().get("kind"), r.jdict().get("supported_components")), ("both", "VEVENT,VTODO"),
             "REST sees the widening")
    _, err, payload = mcp_tool(e2e, st, "update_calendar", {"calendar_id": made["tasks"], "kind": "events"})
    t.eq(err, True, "narrowing a task list must be refused")
    t.eq(payload, NARROWING, "the REST 409 text")
    t.json(u1.api("GET", f"/calendars/{made['tasks']}"), "supported_components", "VTODO", "nothing changed")


def test_task_tools(t, e2e, u1, st):
    """task tools cross-checked over REST: create, list, update, complete twice, uncomplete, delete, summary"""
    t.need(st, "mc_session")
    tl = u1.mk_calendar(e2e.uniq("mcp-tasks"), kind="tasks")
    st.mc_tasklist = tl

    def rest(tid):
        return u1.api("GET", f"/calendars/{tl['uuid']}/tasks/{tid}")

    _, err, payload = mcp_tool(e2e, st, "create_task", {"calendar_id": tl["uuid"], "summary": "MCP chore",
                                                         "due": "2030-06-20T09:00:00+02:00", "priority": 1})
    if not t.eq(err, False, f"create_task: {payload[:200]}"):
        return
    t.eq(pj(payload, "created"), True)
    task = pj(payload, "task") or {}
    tid = task.get("id")
    t.eq(task.get("due"), "2030-06-20T07:00:00Z", "create_task answers the due in UTC, like REST")
    r = rest(tid)
    if t.status(r, 200, msg="the task created over MCP exists in REST"):
        _same_task(t, task, r.jdict(), "create_task answers what REST GET answers")

    for args, query in (({"calendar_id": tl["uuid"]}, {"calendar_uuid": tl["uuid"], "limit": 50}),
                        ({"calendar_id": tl["uuid"], "status": "all", "query": "chore"},
                         {"calendar_uuid": tl["uuid"], "status": "all", "q": "chore", "limit": 50})):
        _, err, payload = mcp_tool(e2e, st, "list_tasks", args)
        r = u1.api("GET", "/tasks?" + urlencode(query))
        if t.eq(err, False, f"list_tasks {args}: {payload[:200]}") and t.status(r, 200):
            mcp_body, rest_body = json.loads(payload), r.jdict()
            t.eq((mcp_body.get("count"), mcp_body.get("total")), (rest_body.get("count"), rest_body.get("total")),
                 f"list_tasks {args}: count/total as REST")
            pairs = mcp_body.get("tasks") or [], rest_body.get("tasks") or []
            t.eq((len(pairs[0]), len(pairs[1])), (1, 1), f"list_tasks {args}: both lists hold the one task")
            for m, g in zip(*pairs):
                _same_task(t, g, m, f"list_tasks {args} equals GET /tasks")

    _, err, payload = mcp_tool(e2e, st, "update_task", {"task_id": tid, "summary": "MCP chore (edited)",
                                                         "priority": None})
    if t.eq(err, False, f"update_task: {payload[:200]}"):
        t.eq(pj(payload, "updated"), True)
        t.eq((pj(payload, "task.summary"), pj(payload, "task.priority")), ("MCP chore (edited)", None),
             "update_task renames and null removes the priority")
        _same_task(t, pj(payload, "task"), rest(tid).jdict(), "update_task answers what REST GET answers")

    _, err, payload = mcp_tool(e2e, st, "complete_task", {"task_id": tid})
    if t.eq(err, False, f"complete_task: {payload[:200]}"):
        done = pj(payload, "task") or {}
        t.eq((done.get("completed"), done.get("percent_complete")), (True, 100))
        t.eq(rest(tid).jdict().get("status"), "completed", "REST sees the completion")
        _, err, payload = mcp_tool(e2e, st, "complete_task", {"task_id": tid})
        t.eq(pj(payload, "task.etag"), done.get("etag"), "a second complete_task writes nothing (same ETag)")
    _, err, payload = mcp_tool(e2e, st, "uncomplete_task", {"task_id": tid})
    if t.eq(err, False, f"uncomplete_task: {payload[:200]}"):
        t.eq((pj(payload, "task.completed"), pj(payload, "task.status")), (False, "needs-action"))
        t.eq(rest(tid).jdict().get("completed"), False, "REST sees the task reopened")

    as_of = "2030-06-20T12:00:00+02:00"
    _, err, payload = mcp_tool(e2e, st, "get_task_summary", {"as_of": as_of})
    r = u1.api("GET", "/tasks/summary?" + urlencode({"as_of": as_of}))
    if t.eq(err, False, f"get_task_summary: {payload[:200]}") and t.status(r, 200):
        t.eq(json.loads(payload), r.json(), "get_task_summary equals GET /tasks/summary for the same as_of")
        t.eq(pj(payload, f"by_calendar.{tl['uuid']}"), {"open": 1, "overdue": 1, "completed": 0}, "the reopened task is overdue")

    _, err, payload = mcp_tool(e2e, st, "delete_task", {"task_id": tid})
    if t.eq(err, False, f"delete_task: {payload[:200]}"):
        t.eq((pj(payload, "deleted"), pj(payload, "task_id")), (True, tid))
        r = rest(tid)
        if t.status(r, 404, msg="the task deleted over MCP is gone from REST"):
            t.eq(r.jmsg(), "Task not found")
        _, err, payload = mcp_tool(e2e, st, "delete_task", {"task_id": tid})
        t.eq((err, payload), (True, f"No task with id {tid} is readable by you."), "a second delete_task")


def test_list_tasks_limit(t, e2e, u1, st):
    """list_tasks returns 50 tasks unless told otherwise, and says how many there are"""
    t.need(st, "mc_session")
    tl = u1.mk_calendar(e2e.uniq("mcp-many-tasks"), kind="tasks")
    ics = ics_calendar(*(ics_vtodo(e2e.uniq(f"many-{i}"), f"Chore {i:02d}", "DUE:20300601T100000Z") for i in range(55)))
    r = u1.api("POST", f"/calendars/{tl['uuid']}/import", data=ics, ctype="text/calendar")
    if not t.status(r, 200) or not t.json(r, "imported", 55):
        return
    for args, n in (({}, 50), ({"limit": 3}, 3), ({"limit": 100}, 55)):
        _, err, payload = mcp_tool(e2e, st, "list_tasks", {"calendar_id": tl["uuid"], **args})
        if t.eq(err, False, f"list_tasks {args}: {payload[:200]}"):
            t.eq((len(pj(payload, "tasks") or []), pj(payload, "count"), pj(payload, "total")), (n, n, 55),
                 f"list_tasks {args}: returned, count, total")


def test_resources(t, e2e, st, mc):
    """resources/list and resources/read"""
    t.need(st, "mc_session")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":10,"method":"resources/list"}')
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: {"calendars://list", "contacts://list"} <= {x["uri"] for x in j["result"]["resources"]})
    t.jq(r, lambda j: f"calendars://{mc.cal}/events" in [x["uri"] for x in j["result"]["resources"]])
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":11,"method":"resources/read","params":{"uri":"calendars://list"}}')
    if not t.status(r, 200):
        return
    t.json(r, "result.contents[0].mimeType", "application/json")
    name = e2e.uniq("mcp-cal")
    t.jq(r, lambda j: name in j["result"]["contents"][0]["text"])
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":12,"method":"resources/read","params":'
                          '{"uri":"calendars://00000000-0000-0000-0000-000000000000/events"}}')
    t.jq(r, lambda j: "error" in j, "reading an unknown resource is a JSON-RPC error")


def test_errors(t, e2e, st, mc):
    """protocol errors: parse error, unknown method, unknown tool"""
    t.need(st, "mc_session")
    r = e2e.req("POST", f"{e2e.base}/mcp", bearer=st.mc_token, headers={"Mcp-Session-Id": st.mc_session},
                data='{"jsonrpc":', ctype="application/json")
    if not t.status(r, 400):
        return
    t.json(r, "error.code", -32700, "parse error")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":20,"method":"no/such/method"}')
    t.json(r, "error.code", -32601, "method not found")
    r, _, _ = mcp_tool(e2e, st, "no_such_tool", {}, 21)
    t.json(r, "error.code", -32601, "an unknown tool is a protocol error")
    r, err, _ = mcp_tool(e2e, st, "create_event", {"calendar_id": "x"}, 22)
    t.eq(err, True, "invalid tool arguments are a tool error (isError), which the model can read")


def test_unknown_arguments(t, e2e, u1, st, mc):
    """a misspelt tool argument is a tool error naming it, and changes nothing"""
    t.need(st, "mc_session")
    probe = f"MCP argument probe {e2e.run_id}"
    ev = u1.mk_event(mc.cal, probe, "2030-06-09T09:00:00Z", "2030-06-09T10:00:00Z")["id"]
    path = f"/calendars/{mc.cal}/events/{ev}"

    _, err, payload = mcp_tool(e2e, st, "update_event", {"event_id": ev, "titel": "changed by a typo"})
    if t.eq(err, True, f"update_event with 'titel' must be refused: {payload[:200]}"):
        t.true(payload.startswith('Unknown argument "titel"; the tool did not run.'),
               f"the answer names the misspelt argument: '{payload[:200]}'")
        t.true("title" in payload.partition("Accepted arguments:")[2],
               f"the answer lists the argument that was meant: '{payload[:300]}'")
    t.json(u1.api("GET", path), "summary", probe, "a refused update changes nothing")

    _, err, payload = mcp_tool(e2e, st, "delete_event", {"event_id": ev, "scoep": "all"})
    t.eq(err, True, f"delete_event with 'scoep' must be refused: {payload[:200]}")
    t.status(u1.api("GET", path), 200, msg="a refused delete deletes nothing")

    _, err, payload = mcp_tool(e2e, st, "get_events", {"calendar_id": mc.cal, "strat": "2030-06-01T00:00:00Z",
                                                        "end": "2030-07-01T00:00:00Z"})
    t.eq(err, True, "a misspelt window must be refused, not answered with the whole calendar")
    t.true(probe not in payload, "a refused read returns no events")
    _, err, payload = mcp_tool(e2e, st, "get_events", {"CALENDAR_ID": mc.cal})
    t.eq(err, True, f"argument names are case-sensitive: {payload[:200]}")

    # Request metadata travels in params next to `arguments`; it is not an argument.
    r = mcp_call(e2e, st, {"jsonrpc": "2.0", "id": 23, "method": "tools/call", "params": {
        "name": "list_calendars", "arguments": {}, "_meta": {"progressToken": "e2e"}}})
    t.jq(r, lambda j: jpath(j, "result.isError") is not True and mc.cal in (jpath(j, "result.content[0].text") or ""),
         "_meta next to the arguments is accepted")

    # Control: spelt correctly, the same call goes through.
    _, err, payload = mcp_tool(e2e, st, "update_event", {"event_id": ev, "title": f"{probe} (renamed)"})
    if t.eq(err, False, f"control: update_event spelt correctly: {payload[:200]}"):
        t.json(u1.api("GET", path), "summary", f"{probe} (renamed)")


def test_batch(t, e2e, st):
    """JSON-RPC batch requests are answered as a batch"""
    t.need(st, "mc_session")
    r = mcp_call(e2e, st, '[{"jsonrpc":"2.0","id":31,"method":"ping"},{"jsonrpc":"2.0","method":'
                          '"notifications/initialized"},{"jsonrpc":"2.0","id":32,"method":"tools/list"}]')
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: isinstance(j, list) and len(j) == 2 and sorted(x["id"] for x in j) == [31, 32],
         "two responses (the notification gets none), matched by id")


def test_isolation(t, e2e, u1, u2, st, mc):
    """another user's calendar is unreachable through MCP"""
    t.need(st, "mc_token")
    r = u2.api("POST", "/mcp-tokens/", json={"name": e2e.uniq("outsider")})
    if not t.status(r, 201):
        return
    tok, tid = r.jdict().get("token") or "", r.jdict().get("id") or ""
    e2e.defer("revoke U2 MCP token", e2e.cleanup_api, u2, "DELETE", f"/mcp-tokens/{tid}")
    st.mc_u2_token = tok
    # An event that exists while U2 looks (the MCP standup is deleted by now),
    # plus a positive control: U1's own token does see it.
    probe = f"MCP isolation probe {e2e.run_id}"
    u1.mk_event(mc.cal, probe, "2030-06-07T09:00:00Z", "2030-06-07T10:00:00Z")
    get_events = {"jsonrpc": "2.0", "id": 40, "method": "tools/call",
                  "params": {"name": "get_events", "arguments": {"calendar_id": mc.cal, "start": "2030-06-01T00:00:00Z",
                                                                 "end": "2030-07-01T00:00:00Z"}}}
    r = mcp_call(e2e, st, get_events, st.mc_token, "")
    if not t.contains(r, probe, "control: U1's own get_events lists the probe event"):
        return
    r = mcp_call(e2e, st, get_events, tok, "")
    if not t.status(r, 200):
        return
    t.jq(r, lambda j: jpath(j, "result.isError") is True or "error" in j, "U2 reading U1's calendar must be refused")
    t.not_contains(r, probe, "U2 must not see U1's event")
    r = mcp_call(e2e, st, {"jsonrpc": "2.0", "id": 41, "method": "tools/call", "params": {
        "name": "create_event", "arguments": {"calendar_id": mc.cal, "title": "planted",
                                              "start": "2030-06-06T09:00:00Z", "end": "2030-06-06T10:00:00Z"}}},
                 tok, "")
    t.jq(r, lambda j: jpath(j, "result.isError") is True or "error" in j, "U2 writing into U1's calendar must be refused")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":42,"method":"resources/read","params":{"uri":"calendars://list"}}',
                 tok, "")
    t.status(r, 200, msg="U2 reads its own calendar list")
    t.not_contains(r, e2e.uniq("mcp-cal"), "U2's calendar list must not include U1's calendar")
    r = u1.api("GET", f"/calendars/{mc.cal}/events?start=2030-06-01T00:00:00Z&end=2030-07-01T00:00:00Z")
    t.jq(r, lambda j: len([e for e in j["events"] or [] if e["summary"] == "planted"]) == 0, "nothing may have been planted")


def test_collection_isolation(t, e2e, u1, u2, st, mc):
    """collection tools: U2 can neither change nor delete U1's collections, shared with U2 or not"""
    t.need(st, "mc_u2_token")
    tok = st.mc_u2_token
    shared_cal = u1.mk_calendar(e2e.uniq("mcp-coll-shared"))["uuid"]
    if not t.status(u1.api("POST", f"/calendars/{shared_cal}/shares",
                           json={"user_identifier": u2.email, "permission": "read-write"}), 201):
        return
    shared_ab = u1.mk_addressbook(e2e.uniq("mcp-coll-shared-book"))["UUID"]
    if not t.status(u1.api("POST", f"/addressbooks/{shared_ab}/shares",
                           json={"user_identifier": u2.email, "permission": "read-write"}), 201):
        return
    # Control: U2 really does see both shares.
    _, _, payload = mcp_tool(e2e, st, "list_calendars", {}, tok=tok, sess="")
    if not t.true(shared_cal in payload, "control: U2 lists the calendar shared with it"):
        return
    _, _, payload = mcp_tool(e2e, st, "list_address_books", {}, tok=tok, sess="")
    if not t.true(shared_ab in payload, "control: U2 lists the address book shared with it"):
        return

    unknown = str(uuid.uuid4())
    cases = [
        ("calendar", "update_calendar", {"calendar_id": mc.cal, "name": "hijacked"}, mc.cal),
        ("calendar", "delete_calendar", {"calendar_id": mc.cal, "confirmation": "DELETE"}, mc.cal),
        ("calendar", "update_calendar", {"calendar_id": shared_cal, "name": "hijacked"}, shared_cal),
        ("calendar", "delete_calendar", {"calendar_id": shared_cal, "confirmation": "DELETE"}, shared_cal),
        ("calendar", "update_calendar", {"calendar_id": unknown, "name": "hijacked"}, unknown),
        ("book", "update_address_book", {"address_book_id": mc.ab, "name": "hijacked"}, mc.ab),
        ("book", "delete_address_book", {"address_book_id": mc.ab, "confirmation": "DELETE"}, mc.ab),
        ("book", "delete_address_book", {"address_book_id": mc.ab, "confirmation": "nope"}, mc.ab),
        ("book", "update_address_book", {"address_book_id": shared_ab, "name": "hijacked"}, shared_ab),
        ("book", "delete_address_book", {"address_book_id": shared_ab, "confirmation": "DELETE"}, shared_ab),
        ("book", "delete_address_book", {"address_book_id": unknown, "confirmation": "DELETE"}, unknown),
    ]
    answers = {"calendar": set(), "book": set()}
    for kind, tool, args, cid in cases:
        _, err, payload = mcp_tool(e2e, st, tool, args, tok=tok, sess="")
        if t.eq(err, True, f"U2 {tool} on {cid} must be refused: {payload[:200]}"):
            t.true("is owned by you" in payload, f"{tool}: the not-owned answer, got '{payload[:160]}'")
        answers[kind].add(payload.replace(cid, "<id>"))
    t.eq(len(answers["calendar"]), 1, f"calendar refusals must not reveal which ids exist: {answers['calendar']}")
    t.eq(len(answers["book"]), 1, f"address book refusals must not reveal which ids exist: {answers['book']}")

    for path in (f"/calendars/{mc.cal}", f"/calendars/{shared_cal}"):
        r = u1.api("GET", path)
        if t.status(r, 200, msg=f"{path} must survive U2's attempts"):
            t.jq(r, lambda j: j["name"] != "hijacked", f"{path} must not be renamed")
    for path in (f"/addressbooks/{mc.ab}", f"/addressbooks/{shared_ab}"):
        r = u1.api("GET", path)
        if t.status(r, 200, msg=f"{path} must survive U2's attempts"):
            t.jq(r, lambda j: j["Name"] != "hijacked", f"{path} must not be renamed")


def test_task_tool_refusals(t, e2e, u1, u2, st, mc):
    """task tools refuse what REST refuses: repeating tasks, a read share, the wrong kind of id, an event calendar"""
    t.need(st, "mc_session", "mc_u2_token", "mc_tasklist")
    tl = st.mc_tasklist
    if not u1.ensure_dav():
        return t.fail("no DAV app password for U1 (needed to write a repeating task)")
    uid = e2e.uniq("mcp-weekly")
    href = f"{u1.home_cal}{tl['path']}/{uid}.ics"
    if not t.status(u1.dav("PUT", href, ics=ics_todo_rrule(uid, "MCP weekly", "20300610T090000Z", "FREQ=WEEKLY",
                                                         "DTSTART:20300610T080000Z")), 201, msg="DAV PUT"):
        return
    weekly = next((x for x in u1.api("GET", f"/calendars/{tl['uuid']}/tasks").jdict().get("tasks") or []
                   if x.get("uid") == uid), {})
    if not t.true(weekly, "REST lists the repeating task"):
        return
    before = u1.dav("GET", href).text
    for tool, args in (("complete_task", {"task_id": weekly["id"]}),
                       ("update_task", {"task_id": weekly["id"], "status": "completed"})):
        _, err, payload = mcp_tool(e2e, st, tool, args)
        t.eq((err, payload), (True, RECURRING), f"{tool} on a repeating task: the REST 409 sentence")
    t.eq(u1.dav("GET", href).text, before, "the refused calls changed nothing")

    # A read share: U2 reads the task list, and every write is refused.
    chore = u1.api("POST", f"/calendars/{tl['uuid']}/tasks", json={"summary": "Shared MCP chore"}).jdict()
    shared_events = u1.mk_calendar(e2e.uniq("mcp-read-events"))
    event = u1.mk_event(shared_events["uuid"], f"MCP shared event {e2e.run_id}", "2030-06-11T09:00:00Z",
                        "2030-06-11T10:00:00Z")
    for cal in (tl, shared_events):
        t.status(u1.api("POST", f"/calendars/{cal['uuid']}/shares",
                        json={"user_identifier": u2.email, "permission": "read"}), 201, msg=f"share {cal['name']}")
    tok = st.mc_u2_token
    _, err, payload = mcp_tool(e2e, st, "list_tasks", {"calendar_id": tl["uuid"]}, tok=tok, sess="")
    t.true(err is False and chore.get("id", "?") in payload, f"control: U2 lists the shared task: {payload[:200]}")
    for tool, args in (("update_task", {"task_id": chore.get("id"), "summary": "hijacked"}),
                       ("complete_task", {"task_id": chore.get("id")}),
                       ("uncomplete_task", {"task_id": chore.get("id")}),
                       ("delete_task", {"task_id": chore.get("id")})):
        _, err, payload = mcp_tool(e2e, st, tool, args, tok=tok, sess="")
        t.eq((err, payload), (True, "You have read-only access to the task list holding that task."),
             f"read share: U2 {tool}")
    _, err, payload = mcp_tool(e2e, st, "create_task", {"calendar_id": tl["uuid"], "summary": "planted"},
                               tok=tok, sess="")
    t.eq((err, payload), (True, "You have read-only access to that calendar, so tasks cannot be created in it."),
         "read share: U2 create_task")
    r = u1.api("GET", f"/calendars/{tl['uuid']}/tasks/{chore.get('id')}")
    t.eq((r.jdict().get("summary"), r.jdict().get("etag")), ("Shared MCP chore", chore.get("etag")),
         "the refused writes changed nothing")
    t.not_contains(u1.api("GET", f"/calendars/{tl['uuid']}/tasks?status=all"), "planted", "nothing was planted")

    # The wrong kind of id: an event's UUID is an unknown task (also to a read
    # sharee, before the read-only check), a task's UUID an unknown event.
    for who, token in (("U1", st.mc_token), ("U2 (read share)", tok)):
        for tool in ("complete_task", "update_task", "delete_task"):
            args = {"task_id": event["id"], **({"summary": "x"} if tool == "update_task" else {})}
            _, err, payload = mcp_tool(e2e, st, tool, args, tok=token, sess="")
            t.eq((err, payload), (True, f"No task with id {event['id']} is readable by you."),
                 f"{who}: {tool} with an event's UUID")
    for tool, args in (("update_event", {"event_id": chore.get("id"), "title": "x"}),
                       ("delete_event", {"event_id": chore.get("id")})):
        _, err, payload = mcp_tool(e2e, st, tool, args)
        t.eq((err, payload), (True, f"No event with id {chore.get('id')} is readable by you."),
             f"{tool} with a task's UUID")
    t.status(u1.api("GET", f"/calendars/{tl['uuid']}/tasks/{chore.get('id')}"), 200, msg="the task survived")
    t.status(u1.api("GET", f"/calendars/{shared_events['uuid']}/events/{event['id']}"), 200, msg="the event survived")

    _, err, payload = mcp_tool(e2e, st, "create_task", {"calendar_id": mc.cal, "summary": "Not here"})
    t.eq((err, payload), (True, "This calendar does not store tasks"), "create_task in an event calendar")


def test_session_binding(t, e2e, st):
    """a session id is bound to its user"""
    t.need(st, "mc_session", "mc_u2_token")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":50,"method":"ping"}', st.mc_u2_token, st.mc_session)
    t.status(r, 404, msg="U1's session id presented with U2's token")


def test_manifest(t, e2e, st):
    """GET /mcp returns the manifest"""
    t.need(st, "mc_token")
    r = e2e.req("GET", f"{e2e.base}/mcp", bearer=st.mc_token)
    if not t.status(r, 200):
        return
    t.json(r, "name", "calcard")
    t.json(r, "transport", "streamable-http")
    t.jq(r, lambda j: len(j["tools"]) == len(TOOLS))


def test_session_end(t, e2e, st):
    """DELETE /mcp ends the session; unknown session is 404"""
    t.need(st, "mc_session")
    r = e2e.req("DELETE", f"{e2e.base}/mcp", bearer=st.mc_token, headers={"Mcp-Session-Id": st.mc_session})
    if not t.status(r, 204, 200):
        return
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":60,"method":"ping"}')
    t.status(r, 404, msg="a terminated session must 404 (the client's cue to re-initialize)")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":61,"method":"ping"}', st.mc_token, f"not-a-real-session-{e2e.run_id}")
    t.status(r, 404, msg="an unknown session id")
    st.mc_session = ""


def test_jwt(t, e2e, u1, st):
    """a JWT access token is accepted as bearer"""
    u1.ensure_token()
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":70,"method":"initialize","params":{"protocolVersion":"2025-06-18",'
                          '"capabilities":{},"clientInfo":{"name":"e2e-jwt","version":"1"}}}', u1.token, "")
    if not t.status(r, 200):
        return
    t.json(r, "result.serverInfo.name", "calcard")


def test_token_expires(t, e2e, u1, st):
    """an MCP token works until its expiry and is rejected (401) after it"""
    now = parsedate_to_datetime(e2e.raw("GET", "/health").hdr("Date"))  # the server's clock decides
    r = u1.api("POST", "/mcp-tokens/", json={"name": e2e.uniq("expiring"),
                                             "expires_at": (now + timedelta(seconds=3)).strftime("%Y-%m-%dT%H:%M:%SZ")})
    if not t.status(r, 201):
        return
    tok = r.jdict().get("token") or ""
    e2e.defer("revoke MCP token", e2e.cleanup_api, u1, "DELETE", f"/mcp-tokens/{r.jdict().get('id')}")
    if not t.status(mcp_call(e2e, st, '{"jsonrpc":"2.0","id":75,"method":"ping"}', tok, ""), 200, msg="before the expiry"):
        return
    time.sleep(4)
    t.status(mcp_call(e2e, st, '{"jsonrpc":"2.0","id":76,"method":"ping"}', tok, ""), 401, msg="after the expiry")


def test_revoke(t, e2e, u1, st):
    """a revoked token is rejected on the next request"""
    r = u1.api("POST", "/mcp-tokens/", json={"name": e2e.uniq("short-lived")})
    if not t.status(r, 201):
        return
    tok, tid = r.jdict().get("token") or "", r.jdict().get("id") or ""
    e2e.defer("revoke MCP token", e2e.cleanup_api, u1, "DELETE", f"/mcp-tokens/{tid}")
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":80,"method":"ping"}', tok, "")
    if not t.status(r, 200, msg="the token works before revocation"):
        return
    if not t.status(u1.api("DELETE", f"/mcp-tokens/{tid}"), 204):
        return
    r = mcp_call(e2e, st, '{"jsonrpc":"2.0","id":81,"method":"ping"}', tok, "")
    t.status(r, 401, msg="revocation must take effect on the very next request")
