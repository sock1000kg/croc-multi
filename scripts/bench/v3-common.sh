# shellcheck shell=bash
# Shared by v3-send.sh and v3-recv.sh: the list of rounds and their codes.
# Both sides compute the same plan from the same settings, so they walk the
# rounds in the same order without talking to each other: a receiver simply
# retries the next round's code until the sender is there.

# Ctrl+C stops the bench. Without this trap, a croc that catches Ctrl+C
# exits like a failed transfer and the script goes on to the next round.
trap 'exit 130' INT TERM

: "${BENCH_ID:?set BENCH_ID (v3-send.sh prints it)}"
: "${N:=3}" "${RUNS:=3}" "${CASES:=real A B C D}"
if ! [[ $BENCH_ID =~ ^[a-z]{6,}$ ]]; then
	echo "BENCH_ID must be at least 6 lowercase letters" >&2
	exit 2
fi
if ! [[ $N =~ ^[1-9]$ ]]; then
	echo "N must be 1..9" >&2
	exit 2
fi
for c in $CASES; do
	case $c in real | A | B | C | D) ;; *)
		echo "unknown case $c (real, A, B, C, D)" >&2
		exit 2
		;;
	esac
done

# FROM_ROUND resumes a bench that stopped: rounds before it are skipped, and
# so is the check-in.
: "${FROM_ROUND:=1}"

# plan prints one round per line: "index run case method". Methods alternate
# their order every run, so a slow drift of the network does not always
# favour the same one.
plan() {
	local i=0 run c m methods
	for run in $(seq "$RUNS"); do
		methods="seq multi"
		if ((run % 2 == 0)); then methods="multi seq"; fi
		for c in $CASES; do
			for m in $methods; do
				i=$((i + 1))
				((i >= FROM_ROUND)) && echo "$i $run $c $m"
			done
		done
	done
}

# letters writes a number in a-z.
letters() {
	local n=$1 s=""
	while :; do
		s=$(printf "\\$(printf %o $((97 + n % 26)))")$s
		n=$((n / 26))
		((n == 0)) && break
	done
	echo "$s"
}

# code ROUND SLOT is the code of one transfer: slot 0 is the round's
# multi-send room, slots 1..N the croc 1-1 turns, and round 0 the check-in.
# croc takes the relay room from a code's first word, so that word is unique
# per bench and transfer.
code() {
	echo "${BENCH_ID}$(letters $(($1 * 10 + $2)))-${BENCH_ID}-bench"
}

# turns RUN prints the receivers' order for croc 1-1 in turns. It rotates
# every run, so nobody is always first.
turns() {
	local k
	for k in $(seq 0 $((N - 1))); do
		echo $(((k + $1 - 1) % N + 1))
	done
}

# CROC_DEBUG=1 runs every croc with --debug: the logs then show which
# transport croc picked and where it waits.
debug=()
if [ "${CROC_DEBUG:-}" = 1 ]; then debug=(--debug); fi

# show copies croc's output to the log and, every SHOW_EVERY seconds [10],
# prints croc's latest status line to the terminal, or how long croc has been
# silent: a slow transfer then looks slow, and a stalled one stalled.
show() {
	if ! command -v perl >/dev/null; then
		cat
		return
	fi
	perl -e '
		use IO::Select;
		$| = 1;
		my $every = $ARGV[0];
		my $sel = IO::Select->new(\*STDIN);
		my ($t0, $cur, $buf) = (time, "", "");
		my ($last, $seen) = ($t0, $t0);
		while (1) {
			if ($sel->can_read(1)) {
				my $n = sysread STDIN, $buf, 65536;
				last unless $n;
				print $buf;
				$seen = time;
				for (split /[\r\n]+/, $buf) { $cur = $_ if /\S/ && !/^\[debug\]/ }
			}
			next if time - $last < $every;
			$last = time;
			(my $s = $cur) =~ s/^\s+|\s+$//g;
			$s = substr $s, 0, 140;
			my $quiet = time - $seen >= $every ? sprintf("  (no new output for %ds)", time - $seen) : "";
			printf STDERR "      %4ds  %s%s\n", time - $t0, $s, $quiet;
		}
	' "${SHOW_EVERY:-10}"
}

# hide removes the relay password from croc output before it is saved.
hide() {
	if command -v perl >/dev/null; then
		perl -pe 'BEGIN { $| = 1 } s/\Q$ENV{CROC_PASS}\E/****/g if length $ENV{CROC_PASS}'
	else
		grep -v -F -- "${CROC_PASS:-}"
	fi
}
