#!/usr/bin/env python3
"""Summarise a V3 bench: v3-summary.py BENCH_DIR.

Reads BENCH_DIR/results.csv and, if present, BENCH_DIR/adjust.csv: hand
corrections "round,slot,seconds,note" that replace one receiver's measured
time (for example a receiver that joined late for a reason outside the
bench), or mark it failed with seconds "failed". The raw results stay
untouched; every correction is listed under the table.

A run in which any receiver failed is left out of that case's medians and
counted as failed: the group time of the others would understate it.
"""
import csv
import os
import statistics
import sys

out = sys.argv[1]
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
    print("\nCorrections (adjust.csv):")
    for n in notes:
        print(f"- {n}")
