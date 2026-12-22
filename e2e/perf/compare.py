"""Compare results of ``perf/run``: a table with the change factor per scenario."""

from __future__ import annotations

import json
import statistics
import sys
from pathlib import Path

from .bench import SCHEMA

# Smaller changes than these are reported as "same". One round per side cannot
# tell noise from change (very short requests varied by a millisecond or two
# between runs of the same build); repeated rounds show it as overlapping ranges.
SAME = 1.10
SAME_ONE_ROUND, SAME_ONE_ROUND_MS = 1.25, 2.0


class CompareError(Exception):
    pass


def load(path: str) -> dict:
    try:
        data = json.loads(Path(path).read_text(encoding="utf-8"))
    except (OSError, ValueError) as e:
        raise CompareError(f"cannot read {path}: {e}") from None
    if not isinstance(data, dict) or data.get("schema") != SCHEMA or not data.get("scenarios"):
        raise CompareError(f"{path} is not a result of this version of perf/run")
    data["_file"] = path
    return data


def differences(base: list[dict], new: list[dict]) -> tuple[list[str], list[str]]:
    """(what makes the results incomparable, what the reader should know)."""
    fatal, notes = [], []
    first = base[0]
    for r in (*base[1:], *new):
        for key in sorted({*first["parameters"], *r["parameters"]}):
            a, b = first["parameters"].get(key), r["parameters"].get(key)
            if a != b:
                fatal.append(f"{key}: {a} in {first['_file']}, {b} in {r['_file']}")
        if [(s["id"], s["auth"]) for s in r["scenarios"]] != [(s["id"], s["auth"]) for s in first["scenarios"]]:
            fatal.append(f"{first['_file']} and {r['_file']} hold different scenarios")
        for key, name in (("database", "database"), ("target", "target URL")):
            if r[key] != first[key]:
                notes.append(f"{name} differs: '{first[key]}' in {first['_file']}, '{r[key]}' in {r['_file']}")
        if r["client"] != first["client"]:
            notes.append(f"the client differs between {first['_file']} and {r['_file']}")
    for side, rounds in (("base", base), ("new", new)):
        versions = sorted({r["server_version"] for r in rounds})
        if len(versions) > 1:
            fatal.append(f"the {side} rounds are of different server versions: {', '.join(versions)}")
    return fatal, notes


def factor(base: float, new: float) -> str:
    if base <= 0 or new <= 0:
        return "?"
    return f"{base / new:.1f}x faster" if new <= base else f"{new / base:.1f}x slower"


def verdict(base: list[float], new: list[float]) -> str:
    """The change of the median; marked when it is not larger than the noise."""
    b, n = statistics.median(base), statistics.median(new)
    apart = max(b / n, n / b) if b > 0 and n > 0 else 1
    if len(base) > 1 and len(new) > 1:
        noise = apart < SAME or (min(base) <= max(new) and min(new) <= max(base))
    else:
        noise = apart < SAME_ONE_ROUND or abs(b - n) < SAME_ONE_ROUND_MS
    return "~ same" if noise else factor(b, n)


def _ms(v: float) -> str:
    return f"{v:.0f}" if v >= 100 else f"{v:.1f}"


def _cell(values: list[float]) -> str:
    text = _ms(statistics.median(values))
    return f"{text} ({_ms(min(values))}-{_ms(max(values))})" if len(values) > 1 else text


def table(head: list[str], rows: list[list[str]]) -> str:
    widths = [max(len(r[i]) for r in [head, *rows]) for i in range(len(head))]

    def fmt(r: list[str]) -> str:
        return "| " + " | ".join(c.ljust(w) if i < 2 else c.rjust(w) for i, (c, w) in enumerate(zip(r, widths))) + " |"
    rule = "|" + "|".join("-" * (w + 2) if i < 2 else "-" * (w + 1) + ":" for i, w in enumerate(widths)) + "|"
    return "\n".join([fmt(head), rule, *map(fmt, rows)])


def side(rounds: list[dict]) -> str:
    r = rounds[0]
    return (f"{r['server_version']}" + (f" [{r['label']}]" if r["label"] and len(rounds) == 1 else "")
            + f", {len(rounds)} round(s), {r['database']}, {r['target']}")


def compare(base_files: list[str], new_files: list[str], force: bool = False) -> int:
    base, new = [load(f) for f in base_files], [load(f) for f in new_files]
    fatal, notes = differences(base, new)
    if fatal and not force:
        raise CompareError("these results cannot be compared:\n  " + "\n  ".join(fatal)
                           + "\nRun both with the same options and the same e2e/perf, or pass --force.")
    for text in fatal + notes:
        print(f"WARNING: {text}", file=sys.stderr)

    p = base[0]["parameters"]
    print(f"base: {side(base)}\nnew:  {side(new)}")
    print(f"data: {p['size']} ({p['events']} events, {p['contacts']} contacts), {p['repetitions']} repetitions; "
          "times in ms" + (", median of the rounds (lowest-highest round)" if len(base) + len(new) > 2 else "") + "\n")
    by_new = [{(s["id"], s["auth"]): s for s in r["scenarios"]} for r in new]
    by_base = [{(s["id"], s["auth"]): s for s in r["scenarios"]} for r in base]
    rows, answers = [], []
    for s in base[0]["scenarios"]:
        key = (s["id"], s["auth"])
        if not all(key in r for r in (*by_base, *by_new)):
            continue
        bs, ns = [r[key] for r in by_base], [r[key] for r in by_new]
        bm, nm = [x["median_ms"] for x in bs], [x["median_ms"] for x in ns]
        rows.append([s["title"], s["auth"], _cell(bm), _cell(nm), verdict(bm, nm),
                     _ms(statistics.median(x["p95_ms"] for x in bs)), _ms(statistics.median(x["p95_ms"] for x in ns))])
        b0, n0 = bs[0], ns[0]
        if b0["objects"] != n0["objects"]:
            answers.append(f"{s['title']} ({s['auth']}): {b0['objects']} objects in base, {n0['objects']} in new")
        elif abs(b0["response_bytes"] - n0["response_bytes"]) > 0.1 * max(b0["response_bytes"], 1):
            answers.append(f"{s['title']} ({s['auth']}): answer of {b0['response_bytes']} bytes in base, "
                           f"{n0['response_bytes']} in new")
    print(table(["scenario", "sign-in", "base median", "new median", "change", "base p95", "new p95"], rows))
    print("\n'~ same': " + (
        f"the rounds of both sides overlap, or less than {SAME:.2f}x apart." if len(base) > 1 and len(new) > 1 else
        f"less than {SAME_ONE_ROUND:.2f}x or {SAME_ONE_ROUND_MS:.0f} ms apart; repeat rounds to judge small changes."))
    errors = [f"{s['title']} ({s['auth']}): {b} in base, {n} in new" for s in base[0]["scenarios"]
              for b, n in [[sum(r[s["id"], s["auth"]]["server_errors"] for r in rounds if (s["id"], s["auth"]) in r)
                            for rounds in (by_base, by_new)]] if b or n]
    untimed = [sum(r["untimed_server_errors"] for r in rounds) for rounds in (base, new)]
    if errors or any(untimed):
        print("\nHTTP 500 answers (not in the times; the repetition was measured again):")
        for e in [*errors, f"preparation and cleanup: {untimed[0]} in base, {untimed[1]} in new"]:
            print(f"  {e}")
    if answers:
        print("\nThe answers differ in size, so the times are not for the same work:")
        for a in answers:
            print(f"  {a}")
    for name, rounds in (("base", base), ("new", new)):
        only = rounds[0].get("birthdays_not_compared") or {}
        if only.get("supported"):
            print(f"\nBirthdays in {rounds[0]['server_version']} ({name}); not compared:")
            print(table(["scenario", "sign-in", "median", "p95"],
                        [[s["title"], s["auth"], _ms(s["median_ms"]), _ms(s["p95_ms"])] for s in only["scenarios"]]))
    return 0
