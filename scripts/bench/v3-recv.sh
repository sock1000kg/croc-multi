#!/usr/bin/env bash
# One receiver of the V3 bench (docs/test-steps.md §8). Walks the same rounds
# as v3-send.sh and receives each: its own croc 1-1 transfer (seq, par), or
# the multi-send room (hub, auto). Copy the settings v3-send.sh prints, then:
#
#   CROC_PASS=... scripts/bench/v3-recv.sh SLOT        # SLOT = 1..N
#
# A round is retried until the sender is there (or ROUND_TIMEOUT seconds),
# so receivers can start in any order. Files are deleted after each round.
# A croc 1-1 receive that goes silent for RECV_STALL_S [180] after its
# transfer began is stopped and tried again (watch_stall).
# Receivers limit nothing, so Git Bash on Windows works.
set -uo pipefail
slot=${1:?usage: v3-recv.sh SLOT (1..N)}
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=v3-common.sh
. "$here/v3-common.sh"
: "${RELAY:?set RELAY}" "${CROC_PASS:?set CROC_PASS}" "${ROUND_TIMEOUT:=1800}" "${RECV_STALL_S:=180}"
if ! ((slot >= 1 && slot <= N)); then
	echo "SLOT must be 1..$N" >&2
	exit 2
fi
CROC=${CROC:-./croc}
[ -x "$CROC" ] || [ ! -x ./croc.exe ] || CROC=./croc.exe
# grep reads all of the help: with -q it would stop at the first match and
# croc, killed by SIGPIPE, would fail the pipeline (pipefail).
if ! "$CROC" send --help 2>&1 | grep -- '--route' >/dev/null; then
	echo "$CROC is too old (no --route): build it from this commit with: go build -o croc ." >&2
	exit 1
fi
work=$HOME/croc-v3-$BENCH_ID
mkdir -p "$work"
log=$work/recv-$slot.log
echo "receiver $slot: log in $log"

# receive DIR CASE METHOD CODE runs croc once.
receive() {
	local dir=$1 c=$2 m=$3
	if [ "$m" = hub ] || [ "$m" = auto ]; then
		CROC_SECRET=$4 "$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" --out "$dir" --name "r$slot" --multi
	else
		# croc 1-1 as people run it: croc's public relays, whose password is
		# not ours.
		env -u CROC_PASS CROC_SECRET="$4" "$CROC" ${debug[@]+"${debug[@]}"} --yes --ignore-stdin --out "$dir" &
		local pid=$! watch rc=0
		watch_stall "$pid" "$dir" &
		watch=$!
		wait "$pid" || rc=$?
		kill "$watch" 2>/dev/null
		wait "$watch" 2>/dev/null
		if [ -f "$dir.stalled" ]; then
			rm -f "$dir.stalled"
			echo "bench: no output for ${RECV_STALL_S}s after the transfer began; trying this round's code again"
			return 1
		fi
		return "$rc"
	fi
}

mtime() { stat -c %Y "$1" 2>/dev/null || stat -f %m "$1"; }

# watch_stall PID DIR stops a croc 1-1 receive that printed nothing for
# RECV_STALL_S seconds [180] once its transfer began. croc's receiver waits
# for a sender that vanished mid-transfer forever ("Retrying securely..."),
# so without this a turn the sender ended would hold the receiver until
# ROUND_TIMEOUT. The receive is then tried again on the same code, where the
# sender's unstick transfer (v3-send.sh) moves it on in step. Waiting for the
# sender to start prints nothing either, so that is not timed.
watch_stall() {
	local pid=$1 dir=$2 off
	off=$(wc -c <"$log")
	while kill -0 "$pid" 2>/dev/null; do
		sleep 5
		# grep reads to the end: no early exit to fail the pipeline.
		tail -c +"$((off + 1))" "$log" | grep -e 'Receiving (' -e 'Retrying securely' >/dev/null || continue
		if (($(date +%s) - $(mtime "$log") > RECV_STALL_S)); then
			: >"$dir.stalled"
			kill "$pid" 2>/dev/null
			return
		fi
	done
}

# Check-in: a tiny multi-send through the hub. It tells the sender this
# receiver's IP (to limit the relay's output to the receivers) and that it is
# here.
if ((FROM_ROUND == 1)); then
	echo "checking in (waits for the sender)..."
	dir=$work/checkin
	deadline=$((SECONDS + ROUND_TIMEOUT))
	until rm -rf "$dir" && mkdir -p "$dir" &&
		CROC_SECRET=$(code 0 0) "$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" --out "$dir" --name "r$slot" --multi \
			</dev/null 2>&1 | hide | show >>"$log"; do
		if ((SECONDS >= deadline)); then
			echo "the sender never started" >&2
			exit 1
		fi
		sleep 1
	done
	rm -rf "$dir"
	echo "checked in; running the rounds"
fi

while read -r i run c m; do
	case $m in
	seq | par) code=$(code "$i" "$slot") ;;
	*) code=$(code "$i" 0) ;;
	esac
	dir=$work/round-$i
	deadline=$((SECONDS + ROUND_TIMEOUT))
	ok=failed
	echo "== round $i run $run case $c $m" >>"$log"
	while ((SECONDS < deadline)); do
		rm -rf "$dir" && mkdir -p "$dir"
		if receive "$dir" "$c" "$m" "$code" </dev/null 2>&1 | hide | show >>"$log"; then # pipefail: croc's status
			ok=done
			break
		fi
		sleep 1 # no sender yet (croc 1-1 gives up after 5 s; multi-send after ~25 s), or a stalled receive
	done
	rm -rf "$dir"
	echo "round $i (run $run, case $c, $m): $ok"
done < <(plan)
