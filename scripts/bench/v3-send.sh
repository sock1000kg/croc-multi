#!/usr/bin/env bash
# V3 bench, sender side (docs/test-steps.md §8): croc 1-1 in turns against
# multi-send, for every bottleneck case, through the Azure relay.
#
#   RELAY=IP:9009 CROC_PASS=... BENCH_ID=... scripts/bench/v3-send.sh
#
# It starts with a check-in: a tiny multi-send every receiver joins. The
# relay sees each receiver's public IP, which the sender prints with its
# name, so the per-receiver limits need no IPs typed in. The limits are set
# over ssh as BENCH_SSH [croc@<relay IP>] with BENCH_SSH_KEY
# [~/.ssh/azure_rsa, the deploy key].
#
# Settings (environment, defaults in brackets): N receivers [3], RUNS [3],
# CASES ["real A B C D"], limits in Mbit/s X_MBIT [30] Y_MBIT [40] Z_MBIT [20]
# ZSLOW_MBIT [8], TRANSFER_S [40], REAL_SIZE_MB [300: croc tries a direct
# path only from 128 MiB], GAP seconds between rounds [10], ROUND_TIMEOUT
# [1800], BENCH_ID [random], NO_SHAPE=1 to skip tc (a dry run on a local
# relay), FROM_ROUND to resume.
#
# Every receiver's own download (iperf3 -R to the VM) must be well above the
# limits, or the limit is not the bottleneck. Each limited case sends a file
# sized so one transfer takes about TRANSFER_S at its limit (SIZE_MB to fix
# one size for all): long enough that croc's setup and multi-send's join
# delay are small next to it.
#
# Each case runs croc 1-1 in turns ("seq": receiver after receiver, the order
# rotating every run) and multi-send ("multi"). "real" has no limits and runs
# both as people would (croc's public relays, auto transport; --route auto);
# A-D force croc 1-1 through the Azure relay and multi-send onto the hub, so
# the tc limits apply to both. Results: bench-v3-BENCH_ID/results.csv and a
# table at the end. Every time counts from the start of the round. A
# multi-send receiver waiting for its sender retries every 5 s, so it may
# join up to 5 s late (a croc 1-1 one retries every second); "ready" in the
# CSV is when each multi-send receiver joined.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
BENCH_ID=${BENCH_ID:-$(LC_ALL=C tr -dc a-z </dev/urandom | head -c 8)}
export BENCH_ID
# shellcheck source=v3-common.sh
. "$here/v3-common.sh"
: "${RELAY:?set RELAY}" "${CROC_PASS:?set CROC_PASS}"
: "${REAL_SIZE_MB:=300}" "${TRANSFER_S:=40}" "${GAP:=10}" "${ROUND_TIMEOUT:=1800}"
: "${X_MBIT:=30}" "${Y_MBIT:=40}" "${Z_MBIT:=20}" "${ZSLOW_MBIT:=8}"

# size_mb CASE is the file size for a case: REAL_SIZE_MB for real, else
# SIZE_MB or enough for TRANSFER_S seconds at the case's limit (at least 20).
size_mb() {
	local limit
	case $1 in
	real) echo "$REAL_SIZE_MB" && return ;;
	A) limit=$X_MBIT ;;
	B) limit=$Y_MBIT ;;
	C) limit=$Z_MBIT ;;
	D) limit=$ZSLOW_MBIT ;;
	esac
	if [ -n "${SIZE_MB:-}" ]; then echo "$SIZE_MB" && return; fi
	echo $(((limit * TRANSFER_S * 1000000 / 8 / 1048576) > 20 ? (limit * TRANSFER_S * 1000000 / 8 / 1048576) : 20))
}
CROC=$(realpath "${CROC:-./croc}")
if ! "$CROC" send --help 2>&1 | grep -q -- '--route'; then
	echo "$CROC is too old (no --route): build it from this commit with: go build -o croc ." >&2
	exit 1
fi

BENCH_SSH=${BENCH_SSH:-croc@${RELAY%:*}}
ssh_key=()
if [ -f "${BENCH_SSH_KEY:-$HOME/.ssh/azure_rsa}" ]; then
	ssh_key=(-i "${BENCH_SSH_KEY:-$HOME/.ssh/azure_rsa}")
fi

# vm CASE runs shape.sh on the relay VM. The VM sees the sender's IP as the
# ssh client, unless SENDER_IP says otherwise.
vm() {
	# shellcheck disable=SC2016 # expanded on the VM
	local who='${SSH_CLIENT%% *}'
	if [ -n "${SENDER_IP:-}" ]; then who=$SENDER_IP; fi
	ssh -o BatchMode=yes "${ssh_key[@]}" "$BENCH_SSH" \
		"sudo bash -s -- $1 \"$who\" '${RECV_IPS:-}' $X_MBIT $Y_MBIT $Z_MBIT $ZSLOW_MBIT" \
		<"$here/shape.sh"
}

shaped=no
for c in $CASES; do [ "$c" = real ] || shaped=yes; done
if [ -n "${NO_SHAPE:-}" ]; then
	shaped=no # a dry run, or a classroom: no tc limits, cases A-D only change routes
fi
if [ $shaped = yes ]; then
	vm off >/dev/null || {
		echo "cannot run tc on the VM over ssh as $BENCH_SSH (set BENCH_SSH, BENCH_SSH_KEY, or NO_SHAPE=1)" >&2
		exit 1
	}
fi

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

  export RELAY=$RELAY BENCH_ID=$BENCH_ID N=$N RUNS=$RUNS CASES="$CASES"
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
if [ "$(tr ' ' '\n' <<<"$RECV_IPS" | sort -u | wc -l)" -ne "$N" ] && [ $shaped = yes ]; then
	echo "warning: receivers share a public IP (one network): cases C and D cannot limit them one by one" >&2
fi

# send1 CODE CASE FILE sends FILE once with croc 1-1, as case CASE does.
send1() {
	if [ "$2" = real ]; then
		env -u CROC_PASS CROC_SECRET="$1" timeout --foreground "$ROUND_TIMEOUT" \
			"$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin send "$3" </dev/null 2>&1 | hide | show >>"$log"
	else
		CROC_SECRET=$1 timeout --foreground "$ROUND_TIMEOUT" \
			"$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" send --no-local --transport relay "$3" \
			</dev/null 2>&1 | hide | show >>"$log"
	fi
}

# unstick CODE CASE sends a receiver whose turn was ended a 1 MiB file on
# the same code: its script is still waiting on that code, and moves on in
# step once it has received something.
unstick() {
	local k
	for k in 1 2 3 4 5 6; do
		if log=$out/unstick.log ROUND_TIMEOUT=120 SHOW_EVERY=999999 send1 "$1" "$2" "$out/unstick.bin"; then
			return
		fi
		sleep 10
	done
}

# turn ROUND SLOT CASE FILE runs one croc 1-1 turn under v3-guard.py and
# sets ok and note. A turn that fails at once lost a race with the
# receiver's previous try, which was just ending: the receiver is still on
# this code, so the turn is tried again.
turn() {
	local code tries=0 started guard marker=$out/.guard
	code=$(code "$1" "$2")
	while :; do
		tries=$((tries + 1))
		rm -f "$marker"
		started=$SECONDS
		python3 "$here/v3-guard.py" seq "$code" "$log" "$marker" 1 &
		guard=$!
		ok=yes
		send1 "$code" "$3" "$4" || ok=no
		wait "$guard" 2>/dev/null || true
		note=$(cat "$marker" 2>/dev/null || true)
		if [ -n "$note" ]; then
			ok=no
			if [ "$note" = stall ]; then unstick "$code" "$3" & fi
			break
		fi
		if [ $ok = no ] && ((SECONDS - started < 10 && tries < 5)); then
			sleep 2
			continue
		fi
		break
	done
	((tries == 1)) || note="${note:+$note, }tries=$tries"
}

trap '[ $shaped = no ] || vm off >/dev/null 2>&1 || true' EXIT
current=""
while read -r i run c m; do
	if [ "$c" != "$current" ] && [ $shaped = yes ]; then
		vm "$c"
		current=$c
	fi
	file=$out/f-$(size_mb "$c").bin
	log=$out/round-$i-$c-$m.log
	: >"$log"
	echo "== round $i: run $run, case $c, $m, $(size_mb "$c") MiB"
	t0=$(now)
	if [ "$m" = seq ]; then
		order=0
		for slot in $(turns "$run"); do
			order=$((order + 1))
			turn "$i" "$slot" "$c" "$file"
			t=$(since "$t0")
			echo "   r$slot (turn $order): ${t}s $ok${note:+ ($note)}"
			echo "$i,$run,$c,seq,$slot,$order,$t,1-1,,$ok,,$note" >>"$csv"
		done
	else
		route=hub
		[ "$c" != real ] || route=auto
		# Each output line gets the time since t0, to time every receiver
		# from the same start as the turns.
		rm -f "$out/.guard"
		python3 "$here/v3-guard.py" multi "$(code "$i" 0)" "$log" "$out/.guard" "$N" &
		guard=$!
		CROC_SECRET=$(code "$i" 0) timeout --foreground "$ROUND_TIMEOUT" \
			"$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" send --receivers "$N" --route "$route" "$file" \
			</dev/null 2>&1 | hide | show | while IFS= read -r line; do
			printf '%s %s\n' "$(since "$t0")" "$line"
		done >>"$log" || true
		wait "$guard" 2>/dev/null || true
		python3 - "$log" "$i" "$run" "$c" "$N" "$(cat "$out/.guard" 2>/dev/null || true)" >>"$csv" <<'PY'
import re, sys
log, i, run, case, n, guard = sys.argv[1:]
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
    print(f"{i},{run},{case},multi,{slot},,{done.get(name, '')},{route},{path.strip('-')},{ok},{ready.get(name, '')},{note}")
PY
		awk -F, -v i="$i" '$1 == i && $4 == "multi" {printf "   r%s: %ss %s %s %s (joined at %ss)%s\n", $5, $7, $8, $9, $10, $11, ($12 == "" ? "" : " (" $12 ")")}' "$csv"
	fi
	sleep "$GAP"
done < <(plan)

python3 "$here/v3-summary.py" "$out"
