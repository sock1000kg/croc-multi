#!/usr/bin/env python3
"""Summarise a V3 bench: v3-summary.py BENCH_DIR [--without SLOTS].

Reads BENCH_DIR/results.csv and, if present, BENCH_DIR/adjust.csv: hand
corrections "round,slot,seconds,note" that replace one receiver's measured
time, or mark it failed with seconds "failed". The raw results stay
untouched; every correction is listed under the table.

Methods: seq (croc 1-1 in turns), par (croc 1-1 at once), hub (multi-send,
--route hub), auto (multi-send, --route auto). Benches from before par
existed have "multi": hub in cases A-D, auto in real.

A run in which any receiver failed is left out of that case's medians and
counted as failed: the group time of the others would understate it.

A multi-send receiver that joined more than LATE_JOIN_S (20 s) after the
round started, e.g. one that was stuck elsewhere, is timed from its join plus
the normal join delay of the others in that round, and listed. Hand
corrections in adjust.csv win over this.

--without SLOTS (e.g. --without 2) summarises as if those receivers had never
taken part, for a bench in which one dropped out: their rows go, and in croc
1-1 in turns their turn is cut out of the round, the turns after it moved
earlier by its duration.
"""
import collections
import csv
import os
import statistics
import sys

LATE_JOIN_S = float(os.environ.get("LATE_JOIN_S", 20))
METHODS = ["seq", "par", "hub", "auto"]
NAMES = {
    "seq": "croc 1-1 in turns",
    "par": "croc 1-1 at once",
    "hub": "multi-send, hub only",
    "auto": "multi-send, auto",
}

out = sys.argv[1]
without = set()
if len(sys.argv) > 3 and sys.argv[2] == "--without":
    without = set(sys.argv[3].split(","))
rows = list(csv.DictReader(open(os.path.join(out, "results.csv"))))
for r in rows:
    if r["method"] == "multi":
        r["method"] = "auto" if r["case"] == "real" else "hub"

notes = []
adjusted = set()
adjust_path = os.path.join(out, "adjust.csv")
if os.path.exists(adjust_path):
    for a in csv.DictReader(open(adjust_path)):
        for r in rows:
            if r["round"] == a["round"] and r["slot"] == a["slot"]:
                adjusted.add((r["round"], r["slot"]))
                notes.append(
                    f"round {r['round']} ({r['case']}, {r['method']}) r{r['slot']}: "
                    f"{r['seconds']} s -> {a['seconds'] + (' s' if a['seconds'] != 'failed' else '')}: {a['note']}"
                )
                if a["seconds"] == "failed":
                    r["ok"] = "no"
                else:
                    r["seconds"] = a["seconds"]

for rnd in dict.fromkeys(r["round"] for r in rows):
    rr = [r for r in rows if r["round"] == rnd and r["method"] in ("hub", "auto") and r["ok"] == "yes" and r.get("ready")]
    on_time = [float(r["ready"]) for r in rr if float(r["ready"]) <= LATE_JOIN_S]
    usual = statistics.median(on_time) if on_time else 0.0
    for r in rr:
        joined = float(r["ready"])
        if joined > LATE_JOIN_S and (r["round"], r["slot"]) not in adjusted:
            new = float(r["seconds"]) - joined + usual
            notes.append(
                f"round {r['round']} ({r['case']}, {r['method']}) r{r['slot']}: {r['seconds']} s -> {new:.2f} s: "
                f"joined late at {joined:.1f} s; timed from its join plus the usual {usual:.1f} s"
            )
            r["seconds"] = f"{new:.2f}"

if without:
    kept = []
    for rnd in dict.fromkeys(r["round"] for r in rows):
        rr = [r for r in rows if r["round"] == rnd]
        if rr[0]["method"] == "seq":
            rr.sort(key=lambda r: int(r["order"]))
            prev = shift = 0.0
            for r in rr:
                t = float(r["seconds"]) if r["seconds"] else prev
                if r["slot"] in without:
                    shift += t - prev
                else:
                    if r["seconds"]:
                        r["seconds"] = f"{float(r['seconds']) - shift:.2f}"
                    kept.append(r)
                prev = t
        else:
            kept += [r for r in rr if r["slot"] not in without]
    rows = kept
    notes.append(f"receivers {', '.join('r' + s for s in sorted(without))} left out of every round")


def ratio(a, b):
    """How much faster a is than b, in words."""
    x = b / a
    return f"{x:.1f}x faster" if x >= 1 else f"{1 / x:.1f}x slower"


absent = set()
cases = list(dict.fromkeys(r["case"] for r in rows))
print("\n| case | method | runs | room (median s) | average wait (median s) | failed runs |")
print("|---|---|---|---|---|---|")
compare = []
routes = []
for c in cases:
    room = {}
    for m in METHODS:
        runs = {}
        for r in rows:
            if r["case"] == c and r["method"] == m:
                ok = r["ok"] == "yes" and r["seconds"] != ""
                runs.setdefault(r["run"], []).append(float(r["seconds"]) if ok else None)
        if not runs:
            continue
        good = {k: v for k, v in runs.items() if None not in v}
        absent.update(r["slot"] for r in rows if r["case"] == c and r["method"] == m and r.get("note", "").startswith("absent"))
        failed = len(runs) - len(good)
        if not good:
            print(f"| {c} | {NAMES[m]} | 0 | | | {failed} |")
            continue
        rooms = [max(v) for v in good.values()]
        waits = [statistics.mean(v) for v in good.values()]
        room[m] = statistics.median(rooms)
        print(f"| {c} | {NAMES[m]} | {len(good)} | {room[m]:.1f} | {statistics.median(waits):.1f} | {failed} |")
    for mm in ("auto", "hub"):
        if mm in room:
            vs = [f"{ratio(room[mm], room[m])} than {NAMES[m]}" for m in METHODS if m in room and m != mm]
            if vs:
                compare.append(f"- {c}: {NAMES[mm]} is " + "; ".join(vs))
            break
    took = collections.Counter(
        (r["route"] or "?") + (f" ({r['path']})" if r["path"] else "")
        for r in rows
        if r["case"] == c and r["method"] == "auto" and r["ok"] == "yes"
    )
    if took:
        routes.append(f"- {c}: " + ", ".join(f"{k} x{n}" for k, n in took.most_common()))

if compare:
    print("\nRoom (last receiver done), compared:")
    print("\n".join(compare))
if routes:
    print("\nWhere multi-send auto's receivers finished (route, path):")
    print("\n".join(routes))
if absent - without:
    print(f"\nReceivers absent in some rounds: {', '.join('r' + s for s in sorted(absent - without))}. "
          f"Runs with them count as failed; to compare the others, rerun with --without "
          f"{','.join(sorted(absent - without))}.")
if notes:
    print("\nCorrections:")
    for n in notes:
        print(f"- {n}")
