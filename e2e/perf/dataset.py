"""The benchmark data: fixed texts and dates, no randomness and no clock, so
every version is measured with byte-identical input (``fingerprint`` proves
it). Contacts carry no birthdays: v1.3.0 would generate a calendar from them,
work that v1.2.0 does not have."""

from __future__ import annotations

import hashlib
from dataclasses import dataclass
from datetime import datetime, timedelta

from harness.data import ics_calendar, ics_vevent, vcard

# Raise when the data or a scenario changes: results of different revisions
# must not be compared.
REVISION = 1

# One import request. The server refuses more than 10 MB in every version; an
# nginx in front of it refuses more than 1 MB unless configured otherwise.
IMPORT_CHUNK = 1000
MAX_IMPORT_BYTES = 1_000_000

FIRST_DAY = datetime(2030, 1, 1)
DAYS = 730                       # events are spread over two years
WEEKS = 10                       # occurrences of a repeating event
MONTH = (datetime(2030, 6, 1), datetime(2030, 7, 1))
NEEDLE = "Zeppelin"              # in every 100th event and contact

_TOPICS = ("Planning", "Review", "Standup", "Workshop", "Lunch", "Call", "Training", "Interview")
_PLACES = ("Room 1", "Room 2", "Main hall", "Video call", "Office Berlin", "Cafeteria")
_GIVEN = ("Anna", "Ben", "Clara", "David", "Emma", "Felix", "Greta", "Henry", "Ida", "Jonas", "Klara", "Leon")
_FAMILY = ("Adler", "Bauer", "Conrad", "Dietrich", "Engel", "Fischer", "Graf", "Hahn", "Jansen", "Keller", "Lang")
_TEXT = ("Agenda and notes for this appointment. Please read the attached summary before the meeting and add "
         "open points to the list. Number ")


@dataclass(frozen=True)
class Size:
    events: int
    contacts: int
    import_objects: int          # per timed import


SIZES = {
    "small": Size(500, 250, 200),
    "medium": Size(2000, 1000, 1000),
    "large": Size(10000, 5000, 2000),
}


def _stamp(d: datetime) -> str:
    return d.strftime("%Y%m%dT%H%M%SZ")


def event_uid(i: int, prefix: str = "perf-event") -> str:
    return f"{prefix}-{i:05d}"


def contact_uid(i: int, prefix: str = "perf-contact") -> str:
    return f"{prefix}-{i:05d}"


def event_start(i: int) -> datetime:
    return FIRST_DAY + timedelta(days=(i * 7) % DAYS, hours=8 + i % 10)


def repeats(i: int) -> bool:
    return i % 20 == 0


def vevent(i: int, prefix: str = "perf-event", revision: int = 0) -> str:
    start = event_start(i)
    summary = f"{_TOPICS[i % len(_TOPICS)]} {i}" + (f" {NEEDLE}" if i % 100 == 50 else "")
    extra = [f"DESCRIPTION:{_TEXT}{i}", f"LOCATION:{_PLACES[i % len(_PLACES)]}", f"SEQUENCE:{revision}"]
    if repeats(i):
        extra.append(f"RRULE:FREQ=WEEKLY;COUNT={WEEKS}")
    return ics_vevent(event_uid(i, prefix), summary, _stamp(start), _stamp(start + timedelta(hours=1)), *extra)


def contact(i: int, prefix: str = "perf-contact", revision: int = 0, *extra: str) -> str:
    given, family = _GIVEN[i % len(_GIVEN)], f"{_FAMILY[i % len(_FAMILY)]}{i}"
    if i % 100 == 50:
        family += f"-{NEEDLE}"
    return vcard(contact_uid(i, prefix), f"{given} {family}",
                 f"EMAIL;TYPE=WORK:contact{i}@example.test", f"TEL;TYPE=CELL:+49301{i:06d}",
                 f"ORG:Example {i % 40} Ltd", f"ADR;TYPE=WORK:;;{i} Example Street;Berlin;;10115;Germany",
                 f"NOTE:{_TEXT}{i} revision {revision}", *extra)


def month_occurrences(events: int) -> dict[str, int]:
    """UID → occurrences starting in MONTH. No event crosses midnight or the
    month's bounds, so a start inside the window is an overlap."""
    hits: dict[str, int] = {}
    for i in range(events):
        n = sum(MONTH[0] <= event_start(i) + timedelta(weeks=w) < MONTH[1] for w in range(WEEKS if repeats(i) else 1))
        if n:
            hits[event_uid(i)] = n
    return hits


def needles(count: int) -> int:
    return len(range(50, count, 100))


def _chunks(items: list[str], wrap) -> list[str]:
    return [wrap(items[k:k + IMPORT_CHUNK]) for k in range(0, len(items), IMPORT_CHUNK)]


def calendar_imports(count: int) -> list[str]:
    return _chunks([vevent(i) for i in range(count)], lambda c: ics_calendar(*c))


def contact_imports(count: int) -> list[str]:
    return _chunks([contact(i) for i in range(count)], "".join)


def timed_calendar_import(count: int) -> str:
    return ics_calendar(*[vevent(i, "perf-import") for i in range(count)])


def timed_contact_import(count: int) -> str:
    return "".join(contact(i, "perf-import") for i in range(count))


def birthday_import(count: int) -> str:
    """Contacts with a birthday each, spread over the year (birthday section only)."""
    days = [datetime(1980, 1, 1) + timedelta(days=(i * 7) % 365, weeks=52 * (i % 30)) for i in range(count)]
    return "".join(contact(i, "perf-birthday", 0, f"BDAY:{d:%Y-%m-%d}") for i, d in enumerate(days))


def fingerprint(size: Size) -> str:
    h = hashlib.sha256(f"revision {REVISION}\n".encode())
    for body in (*calendar_imports(size.events), *contact_imports(size.contacts),
                 timed_calendar_import(size.import_objects), timed_contact_import(size.import_objects)):
        h.update(body.encode())
    return h.hexdigest()
