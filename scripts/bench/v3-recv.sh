#!/usr/bin/env bash
# One receiver of the V3 bench (docs/test-steps.md §8). Walks the same rounds
# as v3-send.sh and receives each: its own croc 1-1 transfer (seq, par), or
# the multi-send room (hub, auto). Copy the settings v3-send.sh prints, then:
#
#   CROC_PASS=... scripts/bench/v3-recv.sh SLOT        # SLOT = 1..N
#
# A round is retried until the sender is there (or ROUND_TIMEOUT seconds),
# so receivers can start in any order. Files are deleted after each round.
#
# In case C every receiver limits its own download to Z_MBIT, and in case D
# r1 limits it to ZSLOW_MBIT (limit.sh, with sudo): a limit on the receiver
# bounds every path, the hub as well as croc 1-1. Those receivers need Linux
# or WSL; Git Bash on Windows cannot limit its download.
set -uo pipefail
slot=${1:?usage: v3-recv.sh SLOT (1..N)}
here=$(cd "$(dirname "$0")" && pwd)
# shellcheck source=v3-common.sh
. "$here/v3-common.sh"
: "${RELAY:?set RELAY}" "${CROC_PASS:?set CROC_PASS}" "${ROUND_TIMEOUT:=1800}"
if ! ((slot >= 1 && slot <= N)); then
	echo "SLOT must be 1..$N" >&2
	exit 2
fi
CROC=${CROC:-./croc}
[ -x "$CROC" ] || [ ! -x ./croc.exe ] || CROC=./croc.exe
if ! "$CROC" send --help 2>&1 | grep -q -- '--route'; then
	echo "$CROC is too old (no --route): build it from this commit with: go build -o croc ." >&2
	exit 1
fi
work=$HOME/croc-v3-$BENCH_ID
mkdir -p "$work"
log=$work/recv-$slot.log
echo "receiver $slot: log in $log"

# z_for CASE prints this receiver's download limit in CASE, or nothing.
z_for() {
	case $1 in
	C) echo "$Z_MBIT" ;;
	D) if ((slot == 1)); then echo "$ZSLOW_MBIT"; fi ;;
	esac
}
z_shape=no
if [ -z "${NO_SHAPE:-}" ]; then
	for c in $CASES; do [ -z "$(z_for "$c")" ] || z_shape=yes; done
fi
if [ $z_shape = yes ]; then
	limit_start "this receiver's download (case C$( ((slot == 1)) && echo ' and D'))" || exit 1
fi
trap 'limit_stop' EXIT

# receive DIR CASE METHOD CODE runs croc once.
receive() {
	local dir=$1 c=$2 m=$3
	if [ "$m" = hub ] || [ "$m" = auto ]; then
		CROC_SECRET=$4 "$CROC" ${debug[@]+"${debug[@]}"} --ignore-stdin --relay "$RELAY" --out "$dir" --name "r$slot" --multi
	else
		# croc 1-1 as people run it: croc's public relays, whose password is
		# not ours.
		env -u CROC_PASS CROC_SECRET="$4" "$CROC" ${debug[@]+"${debug[@]}"} --yes --ignore-stdin --out "$dir"
	fi
}

# Check-in: a tiny multi-send through the hub. It tells the sender this
# receiver's IP (for the per-receiver limits) and that it is here.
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
	if [ $z_shape = yes ]; then
		z=$(z_for "$c")
		if [ -n "$z" ]; then limit down "$z"; else limit off; fi
	fi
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
		sleep 1 # no sender yet (croc 1-1 gives up after 5 s; multi-send after ~25 s)
	done
	rm -rf "$dir"
	echo "round $i (run $run, case $c, $m): $ok"
done < <(plan)
