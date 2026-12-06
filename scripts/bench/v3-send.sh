#!/usr/bin/env bash
# V3 bench, sender side (docs/test-steps.md §8): the four ways to send one
# file to N receivers, in the cases of danh-doi.md §4 that a bench can set up.
#
#   RELAY=IP:9009 CROC_PASS=... BENCH_ID=... scripts/bench/v3-send.sh
#
# Methods (METHODS, all by default; their order rotates every run):
#   seq   croc 1-1 in turns, receiver after receiver (order rotating)
#   par   croc 1-1 to every receiver at once
#   hub   multi-send kept on the hub (--route hub)
#   auto  multi-send as shipped (--route auto): it moves receivers to croc 1-1
#         while that pays
#
# croc 1-1 runs as people run it: croc's public relays, auto transport (LAN,
# then a direct Tailcat path for files from 128 MiB, then the relay), the
# same way multi-send's own croc 1-1 children run. Only the hub uses our
# relay. So each limit is set where it bounds every path:
#   x  the sender's upload, on this machine (cases A and S; limit.sh, sudo)
#   y  the relay's output to the receivers, on the VM over ssh (B and S)
# Receivers limit nothing: their own downloads (z) differ, which is case D
# of danh-doi.md, and real shows it.
#
# Cases (CASES, danh-doi.md §4): real (no limits), A (x = X_MBIT), B (y =
# Y_MBIT), S (x = SPLIT_X_MBIT and y = Y_MBIT: the hub/croc 1-1 split).
#
# It starts with a check-in: a tiny multi-send every receiver joins. The
# relay sees each receiver's public IP, which the sender prints with its
# name; y is set for those IPs. The VM is reached as BENCH_SSH [croc@<relay
# IP>] with BENCH_SSH_KEY [~/.ssh/azure_rsa, the deploy key].
#
# Settings (environment, defaults in brackets; receivers need the same):
# N receivers [3], RUNS [2], CASES ["real A B S C D"], METHODS ["seq par hub
# auto"], limits in Mbit/s X_MBIT [12] Y_MBIT [30] SPLIT_X_MBIT [2 x Y_MBIT],
# TRANSFER_S [40], MIN_MB [130: croc tries a direct path only from 128 MiB],
# REAL_SIZE_MB [130], GAP seconds between
# rounds [10], ROUND_TIMEOUT [1800], BENCH_ID [random], NO_SHAPE=1 for no
# limits at all (a dry run), FROM_ROUND to resume.
#
# Each limited case sends a file sized so one transfer takes about
# TRANSFER_S at its limit. B and S, where receivers move to croc 1-1, send at
# least MIN_MB, so croc 1-1 tries a direct path as it would for a big file
# and multi-send's route checks (every 10 s, then 15 s) have time to act. A
# moves nobody, so its file stays small.
# Results: bench-v3-BENCH_ID/results.csv and a table at the end. Every time
# counts from the start of the round. "ready" in the CSV is when each
# multi-send receiver joined (a waiting receiver retries every 5 s).
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
BENCH_ID=${BENCH_ID:-$(LC_ALL=C tr -dc a-z </dev/urandom | head -c 8)}
export BENCH_ID
# shellcheck source=v3-common.sh
. "$here/v3-common.sh"
: "${RELAY:?set RELAY}" "${CROC_PASS:?set CROC_PASS}"
: "${REAL_SIZE_MB:=130}" "${TRANSFER_S:=40}" "${MIN_MB:=130}" "${GAP:=10}" "${ROUND_TIMEOUT:=1800}"

# size_mb CASE is the file size for a case: REAL_SIZE_MB for real, else
# SIZE_MB, or enough for TRANSFER_S seconds at the case's limit (B and S: at
# least MIN_MB; A: at least 20).
size_mb() {
	local limit mb floor=$MIN_MB
	case $1 in
	real) echo "$REAL_SIZE_MB" && return ;;
	A) limit=$X_MBIT floor=20 ;;
	B | S) limit=$Y_MBIT ;;
	esac
	if [ -n "${SIZE_MB:-}" ]; then echo "$SIZE_MB" && return; fi
	mb=$((limit * TRANSFER_S * 1000000 / 8 / 1048576))
	echo $((mb > floor ? mb : floor))
}
CROC=$(realpath "${CROC:-./croc}")
# grep reads all of the help: with -q it would stop at the first match and
# croc, killed by SIGPIPE, would fail the pipeline (pipefail).
if ! "$CROC" send --help 2>&1 | grep -- '--route' >/dev/null; then
	echo "$CROC is too old (no --route): build it from this commit with: go build -o croc ." >&2
	exit 1
fi

BENCH_SSH=${BENCH_SSH:-croc@${RELAY%:*}}
ssh_key=()
if [ -f "${BENCH_SSH_KEY:-$HOME/.ssh/azure_rsa}" ]; then
	ssh_key=(-i "${BENCH_SSH_KEY:-$HOME/.ssh/azure_rsa}")
fi

# vm CASE sets y on the relay VM for CASE (shape.sh).
vm() {
	ssh -o BatchMode=yes "${ssh_key[@]}" "$BENCH_SSH" \
		"sudo bash -s -- $1 '${RECV_IPS:-}' $Y_MBIT" <"$here/shape.sh"
}

# Which limits this bench needs: y on the VM, x on this machine.
vm_shape=no
x_shape=no
if [ -z "${NO_SHAPE:-}" ]; then
	for c in $CASES; do
		case $c in
		B) vm_shape=yes ;;
		S) vm_shape=yes x_shape=yes ;;
		A) x_shape=yes ;;
		esac
	done
fi
if [ $vm_shape = yes ]; then
	vm off >/dev/null || {
		echo "cannot run tc on the VM over ssh as $BENCH_SSH (set BENCH_SSH, BENCH_SSH_KEY, or NO_SHAPE=1)" >&2
		exit 1
	}
fi
if [ $x_shape = yes ]; then
	limit_start "the sender's upload (cases A and S)"
fi
# stop_children ends the croc sends and guards still running in the
# background (par turns, unstick): a background job ignores Ctrl+C, so it
# would otherwise go on sending into the next bench.
stop_children() {
	local j
	j=$(jobs -p)
	[ -z "$j" ] || kill $j 2>/dev/null || true
	[ -z "${out:-}" ] || pkill -f -- "(croc|v3-guard\.py) .*$out/" 2>/dev/null || true
}
trap 'stop_children; [ $vm_shape = no ] || vm off >/dev/null 2>&1 || true; limit_stop' EXIT

out=$PWD/bench-v3-$BENCH_ID
mkdir -p "$out"
csv=$out/results.csv
[ -f "$csv" ] || echo "round,run,case,method,slot,order,seconds,route,path,ok,ready,note" >"$csv"
# Resuming: rounds from FROM_ROUND on run again, so their old rows go.
awk -F, -v from="$FROM_ROUND" 'NR == 1 || $1 < from' "$csv" >"$csv.tmp" && mv "$csv.tmp" "$csv"
[ -f "$out/unstick.bin" ] || head -c 1M /dev/urandom >"$out/unstick.bin"
for c in $CASES; do
	mb=$(size_mb "$c")
	[ -f "$out/f-$mb.bin" ] || head -c "${mb}M" /dev/urandom >"$out/f-$mb.bin"
done
now() { date +%s.%N; }
since() { python3 -c "print(f'{$(now) - $1:.2f}')"; }

cat <<EOF
Bench $BENCH_ID: $(plan | wc -l) rounds, results in $out
Receivers run, each with its own slot 1..$N:

  export RELAY=$RELAY BENCH_ID=$BENCH_ID N=$N RUNS=$RUNS CASES="$CASES" METHODS="$METHODS"
  export CROC_PASS=...        # the relay password
  scripts/bench/v3-recv.sh SLOT

EOF
# Check-in: a tiny multi-send through the hub. Its event lines give each
# receiver's public IP as the relay saw it ("[2] r1 (1.2.3.4) sẵn sàng").
# A resumed bench (FROM_ROUND) reuses the IPs of its check-in.
if [ -z "${RECV_IPS:-}" ] && ((FROM_ROUND > 1)) && [ -f "$out/recv-ips" ]; then
	RECV_IPS=$(cat "$out/recv-ips")
fi
if [ -z "${RECV_IPS:-}" ]; then
	echo "Waiting for $N receivers to check in..."
	[ -f "$out/checkin.bin" ] || head -c 1M /dev/urandom >"$out/checkin.bin"
	CROC_SECRET=$(code 0 0) timeout --foreground "$ROUND_TIMEOUT" \
		"$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" send --receivers "$N" --route hub "$out/checkin.bin" \
		</dev/null 2>&1 | hide | show >"$out/checkin.log" || {
		echo "check-in failed; see $out/checkin.log" >&2
		exit 1
	}
	RECV_IPS=$(python3 - "$out/checkin.log" "$N" <<'PY'
import re, sys
ips = {}
for line in open(sys.argv[1], encoding="utf-8", errors="replace"):
    m = re.search(r"\] r(\d+) \(([^)]+)\) sẵn sàng \(\d+/\d+\)", line)
    if m:
        ips[int(m.group(1))] = m.group(2)
missing = [k for k in range(1, int(sys.argv[2]) + 1) if k not in ips]
if missing:
    sys.exit(f"no IP for receiver(s) {missing}; check that each uses a different slot")
print(" ".join(ips[k] for k in range(1, int(sys.argv[2]) + 1)))
PY
	)
fi
export RECV_IPS
echo "$RECV_IPS" >"$out/recv-ips"
k=0
for ip in $RECV_IPS; do
	k=$((k + 1))
	echo "  r$k: $ip"
done
if [ "$(tr ' ' '\n' <<<"$RECV_IPS" | sort -u | wc -l)" -ne "$N" ] && [ $vm_shape = yes ]; then
	echo "warning: receivers share a public IP (one network); the relay limits them together, which is what y means" >&2
fi

# send1 CODE FILE sends FILE once with croc 1-1, as people run it.
send1() {
	env -u CROC_PASS CROC_SECRET="$1" timeout --foreground "$ROUND_TIMEOUT" \
		"$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin send "$2" </dev/null 2>&1 | hide | show >>"$log"
}

# unstick CODE sends a receiver whose turn was ended a 1 MiB file on the same
# code: its script is still waiting on that code, and moves on in step once
# it has received something.
unstick() {
	local k
	for k in 1 2 3 4 5 6; do
		if log=$out/unstick.log ROUND_TIMEOUT=120 SHOW_EVERY=999999 send1 "$1" "$out/unstick.bin"; then
			return
		fi
		sleep 10
	done
}

# turn ROUND SLOT FILE MARKER runs one croc 1-1 transfer under v3-guard.py
# and sets ok and note. One that fails at once lost a race with the
# receiver's previous try, which was just ending: the receiver is still on
# this code, so it is tried again. One that fails for good, unless its
# receiver never came, leaves the receiver waiting on this code: unstick
# moves it on, so the next rounds stay in step.
turn() {
	local code tries=0 started guard marker=$4
	code=$(code "$1" "$2")
	while :; do
		tries=$((tries + 1))
		rm -f "$marker"
		started=$SECONDS
		python3 "$here/v3-guard.py" seq "$code" "$log" "$marker" 1 &
		guard=$!
		ok=yes
		send1 "$code" "$3" || ok=no
		wait "$guard" 2>/dev/null || true
		note=$(cat "$marker" 2>/dev/null || true)
		if [ -n "$note" ]; then
			ok=no
			break
		fi
		if [ $ok = no ] && ((SECONDS - started < 10 && tries < 5)); then
			sleep 2
			continue
		fi
		break
	done
	if [ $ok = no ] && [ "$note" != absent ]; then unstick "$code" & fi
	((tries == 1)) || note="${note:+$note, }tries=$tries"
}

# multi ROUND RUN CASE ROUTE FILE runs one multi-send round and records it.
multi() {
	rm -f "$out/.guard"
	python3 "$here/v3-guard.py" multi "$(code "$1" 0)" "$log" "$out/.guard" "$N" &
	local guard=$!
	# Each output line gets the time since t0, to time every receiver from
	# the same start as croc 1-1.
	CROC_SECRET=$(code "$1" 0) timeout --foreground "$ROUND_TIMEOUT" \
		"$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" send --receivers "$N" --route "$4" "$5" \
		</dev/null 2>&1 | hide | show | while IFS= read -r line; do
		printf '%s %s\n' "$(since "$t0")" "$line"
	done >>"$log" || true
	wait "$guard" 2>/dev/null || true
	python3 - "$log" "$1" "$2" "$3" "$4" "$N" "$(cat "$out/.guard" 2>/dev/null || true)" >>"$csv" <<'PY'
import re, sys
log, i, run, case, method, n, guard = sys.argv[1:]
done, bench, ready = {}, {}, {}
for line in open(log, encoding="utf-8", errors="replace"):
    t, _, rest = line.partition(" ")
    m = re.search(r"\] (r\d+)\b.* sẵn sàng \(\d+/\d+\)", rest)
    if m:
        ready.setdefault(m.group(1), t)
    m = re.search(r"\] (r\d+)\b.* xong qua ", rest)
    if m:
        done[m.group(1)] = t
    m = re.search(r"role=send-peer .*name=(r\d+) route=(\S+) path=(\S+)", rest)
    if m:
        bench[m.group(1)] = (m.group(2), m.group(3))
for slot in range(1, int(n) + 1):
    name = f"r{slot}"
    route, path = bench.get(name, ("", ""))
    ok = "yes" if name in done else "no"
    note = "absent" if guard == "absent" and name not in ready else ""
    print(f"{i},{run},{case},{method},{slot},,{done.get(name, '')},{route},{path.strip('-')},{ok},{ready.get(name, '')},{note}")
PY
	awk -F, -v i="$1" '$1 == i {printf "   r%s: %ss %s %s %s (joined at %ss)%s\n", $5, $7, $8, $9, $10, $11, ($12 == "" ? "" : " (" $12 ")")}' "$csv"
}

current=""
while read -r i run c m; do
	if [ "$c" != "$current" ]; then
		[ $vm_shape = no ] || vm "$c"
		if [ $x_shape = yes ]; then
			case $c in
			A) limit up "$X_MBIT" && echo "A: this machine's upload at $X_MBIT Mbit/s" ;;
			S) limit up "$SPLIT_X_MBIT" && echo "S: this machine's upload at $SPLIT_X_MBIT Mbit/s" ;;
			*) limit off ;;
			esac
		fi
		current=$c
	fi
	file=$out/f-$(size_mb "$c").bin
	log=$out/round-$i-$c-$m.log
	: >"$log"
	echo "== round $i: run $run, case $c, $m, $(size_mb "$c") MiB"
	t0=$(now)
	case $m in
	seq)
		order=0
		for slot in $(turns "$run"); do
			order=$((order + 1))
			turn "$i" "$slot" "$file" "$out/.guard"
			t=$(since "$t0")
			echo "   r$slot (turn $order): ${t}s $ok${note:+ ($note)}"
			echo "$i,$run,$c,seq,$slot,$order,$t,1-1,,$ok,,$note" >>"$csv"
		done
		;;
	par)
		pids=()
		for slot in $(seq "$N"); do
			(
				log=$out/round-$i-$c-par-r$slot.log
				: >"$log"
				export SHOW_PREFIX="r$slot "
				turn "$i" "$slot" "$file" "$out/.guard-$slot"
				echo "$i,$run,$c,par,$slot,,$(since "$t0"),1-1,,$ok,,$note" >"$out/.par-$slot"
			) &
			pids+=($!)
		done
		wait "${pids[@]}" || true
		for slot in $(seq "$N"); do
			IFS=, read -r _ _ _ _ _ _ t _ _ ok _ note <"$out/.par-$slot"
			echo "   r$slot: ${t}s $ok${note:+ ($note)}"
			cat "$out/.par-$slot" >>"$csv"
			rm -f "$out/.par-$slot"
		done
		;;
	hub | auto)
		multi "$i" "$run" "$c" "$m" "$file"
		;;
	esac
	sleep "$GAP"
done < <(plan)

# An unstick still running moves its receiver on to the end; let it finish.
wait

python3 "$here/v3-summary.py" "$out"
