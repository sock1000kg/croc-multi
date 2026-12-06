#!/usr/bin/env python3
"""Guard one turn or round of the V3 bench: v3-guard.py MODE CODE LOG MARKER N.

Runs beside the croc that v3-send.sh started with CROC_SECRET=CODE and ends
it when waiting longer cannot help, writing why to MARKER:

  seq    one croc 1-1 transfer (seq or par):
         "absent": no receiver joined within ABSENT_S [60] (croc prints
         "Sending (" once one does); "stall": the transfer printed nothing
         for STALL_S [120] (croc leaves a Tailcat path that carries no data
         after 20 s, so this is the backstop).
  multi  "absent": after ABSENT_S, fewer than N receivers have joined and
         every one that joined is done.

croc exits 0 when stopped, so v3-send.sh reads MARKER to record the outcome.
Linux only (/proc); elsewhere it exits and the bench runs unguarded.
"""
import os
import re
import signal
import sys
import time

mode, code, log, marker, n = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4], int(sys.argv[5])
ABSENT_S = float(os.environ.get("ABSENT_S", 60))
STALL_S = float(os.environ.get("STALL_S", 120))

if not os.path.isdir("/proc/self"):
    sys.exit(0)


def croc_pid():
    for pid in os.listdir("/proc"):
        if not pid.isdigit():
            continue
        try:
            args = open(f"/proc/{pid}/cmdline", "rb").read().split(b"\0")
            if not args[0].endswith((b"/croc", b"croc")) or b"send" not in args:
                continue
            env = open(f"/proc/{pid}/environ", "rb").read().split(b"\0")
            if b"CROC_SECRET=" + code.encode() in env:
                return int(pid)
        except (FileNotFoundError, ProcessLookupError, PermissionError, IndexError):
            continue
    return None


def end(pid, why):
    with open(marker, "w") as f:
        f.write(why)
    try:
        os.kill(pid, signal.SIGTERM)
    except ProcessLookupError:
        pass


start = time.time()
offset = os.path.getsize(log) if os.path.exists(log) else 0
pid = None
while pid is None and time.time() - start < 30:
    pid = croc_pid()
    time.sleep(0.5)
if pid is None:
    sys.exit(0)

def bytes_read(pid):
    # croc's reads of the file and its sockets: they grow while data moves.
    # The log cannot tell: croc's progress bar ends its lines with \r, which
    # the bench's line-based filters hold back until the transfer ends.
    try:
        for line in open(f"/proc/{pid}/io"):
            if line.startswith("rchar:"):
                return int(line.split()[1])
    except (FileNotFoundError, ProcessLookupError, PermissionError):
        pass
    return 0


last_bytes, last_move = bytes_read(pid), time.time()
while True:
    time.sleep(2)
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        break
    now = time.time()
    b = bytes_read(pid)
    if b - last_bytes >= 256 * 1024:
        last_bytes, last_move = b, now
    with open(log, "rb") as f:
        f.seek(offset)
        text = f.read().decode("utf-8", "replace")
    if mode == "seq":
        if "Sending (" not in text:
            if now - start > ABSENT_S:
                end(pid, "absent")
                break
        elif now - max(last_move, os.path.getmtime(log)) > STALL_S:
            end(pid, "stall")
            break
    else:
        ready = set(re.findall(r"\] (r\d+) \([^)]*\) sẵn sàng \(\d+/\d+\)", text))
        done = set(re.findall(r"\] (r\d+) \([^)]*\) xong qua", text))
        if now - start > ABSENT_S and len(ready) < n and ready <= done:
            end(pid, "absent")
            break
