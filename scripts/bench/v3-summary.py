#!/usr/bin/env python3
"""Summarise a V3 bench: v3-summary.py BENCH_DIR.

Reads BENCH_DIR/results.csv and, if present, BENCH_DIR/adjust.csv: hand
corrections "round,slot,seconds,note" that replace one receiver's measured
time (for example a receiver that joined late for a reason outside the
bench), or mark it failed with seconds "failed". The raw results stay
untouched; every correction is listed under the table.

A run in which any receiver failed is left out of that case's medians and
counted as failed: the group time of the others would understate it.

--without SLOTS (e.g. --without 2) summarises as if those receivers had never
taken part, for a bench in which one dropped out: their multi-send rows go,
and in croc 1-1 in turns their turn is cut out of the round, the turns after
it moved earlier by its duration.
"""
import csv
import os
import statistics
import sys

out = sys.argv[1]
without = set()
if len(sys.argv) > 3 and sys.argv[2] == "--without":
    without = set(sys.argv[3].split(","))
rows = list(csv.DictReader(open(os.path.join(out, "results.csv"))))

notes = []
adjust_path = os.path.join(out, "adjust.csv")
if os.path.exists(adjust_path):
    for a in csv.DictReader(open(adjust_path)):
        for r in rows:
            if r["round"] == a["round"] and r["slot"] == a["slot"]:
                notes.append(
                    f"round {r['round']} ({r['case']}, {r['method']}) r{r['slot']}: "
                    f"{r['seconds']} s -> {a['seconds'] + (' s' if a['seconds'] != 'failed' else '')}: {a['note']}"
                )
                if a["seconds"] == "failed":
                    r["ok"] = "no"
                else:
                    r["seconds"] = a["seconds"]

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

cases = []
for r in rows:
    if r["case"] not in cases:
        cases.append(r["case"])

print("\n| case | method | runs | room (median s) | average wait (median s) | failed runs |")
print("|---|---|---|---|---|---|")
for c in cases:
    room = {}
    for m in ("seq", "multi"):
        runs = {}
        for r in rows:
            if r["case"] == c and r["method"] == m:
                ok = r["ok"] == "yes" and r["seconds"] != ""
                runs.setdefault(r["run"], []).append(float(r["seconds"]) if ok else None)
        good = {k: v for k, v in runs.items() if None not in v}
        failed = len(runs) - len(good)
        if not good:
            if failed:
                print(f"| {c} | {m} | 0 | | | {failed} |")
            continue
        rooms = [max(v) for v in good.values()]
        waits = [statistics.mean(v) for v in good.values()]
        room[m] = statistics.median(rooms)
        print(f"| {c} | {m} | {len(good)} | {room[m]:.1f} | {statistics.median(waits):.1f} | {failed} |")
    if len(room) == 2:
        print(f"| {c} | multi / seq | | {room['multi'] / room['seq']:.2f} | | |")

if notes:
    print("\nCorrections:")
    for n in notes:
        print(f"- {n}")
