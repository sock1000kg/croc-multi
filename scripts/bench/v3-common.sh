# shellcheck shell=bash
# Shared by v3-send.sh and v3-recv.sh: the list of rounds and their codes.
# Both sides compute the same plan from the same settings, so they walk the
# rounds in the same order without talking to each other: a receiver simply
# retries the next round's code until the sender is there.

# Ctrl+C stops the bench. Without this trap, a croc that catches Ctrl+C
# exits like a failed transfer and the script goes on to the next round.
trap 'exit 130' INT TERM

: "${BENCH_ID:?set BENCH_ID (v3-send.sh prints it)}"
: "${N:=3}" "${RUNS:=2}" "${CASES:=real A B S}" "${METHODS:=seq par hub auto}"
: "${X_MBIT:=12}" "${Y_MBIT:=30}"
: "${SPLIT_X_MBIT:=$((2 * Y_MBIT))}"
if ! [[ $BENCH_ID =~ ^[a-z]{6,}$ ]]; then
	echo "BENCH_ID must be at least 6 lowercase letters" >&2
	exit 2
fi
if ! [[ $N =~ ^[1-9]$ ]]; then
	echo "N must be 1..9" >&2
	exit 2
fi
for c in $CASES; do
	case $c in real | A | B | S) ;; *)
		echo "unknown case $c (real, A, B, S)" >&2
		exit 2
		;;
	esac
done
for m in $METHODS; do
	case $m in seq | par | hub | auto) ;; *)
		echo "unknown method $m (seq, par, hub, auto)" >&2
		exit 2
		;;
	esac
done

# FROM_ROUND resumes a bench that stopped: rounds before it are skipped, and
# so is the check-in.
: "${FROM_ROUND:=1}"

# plan prints one round per line: "index run case method". The methods'
# order rotates every run, so a slow drift of the network does not always
# favour the same one. Methods (the table atop danh-doi.md):
#   seq   croc 1-1 in turns, receiver after receiver
#   par   croc 1-1 to every receiver at once
#   hub   multi-send kept on the hub (--route hub)
#   auto  multi-send as shipped (--route auto)
plan() {
	local i=0 run c m k
	local -a all methods
	read -r -a all <<<"$METHODS"
	for run in $(seq "$RUNS"); do
		methods=()
		for k in "${!all[@]}"; do
			methods+=("${all[(k + run - 1) % ${#all[@]}]}")
		done
		for c in $CASES; do
			for m in "${methods[@]}"; do
				i=$((i + 1))
				if ((i >= FROM_ROUND)); then echo "$i $run $c $m"; fi
			done
		done
	done
}

# The sender's own upload limit x (limit.sh, through sudo). limit_start asks
# for the sudo password once and keeps it fresh; limit applies a limit when
# it changes.
limit_now=""
limit_keep=""
limit_start() {
	if ! command -v tc >/dev/null || ! command -v ip >/dev/null; then
		echo "this bench limits $1 on this machine with tc: run the sender in Linux or WSL, or leave A and S out of CASES" >&2
		return 1
	fi
	echo "sudo is needed to limit $1 (tc):"
	sudo -v || return 1
	(while sleep 50; do sudo -n -v 2>/dev/null || exit; done) &
	limit_keep=$!
	limit off
}
limit() {
	[ "$*" != "$limit_now" ] || return 0
	sudo -n bash "$here/limit.sh" "$@"
	limit_now=$*
}
limit_stop() {
	if [ -n "$limit_now" ]; then sudo -n bash "$here/limit.sh" off || true; fi
	if [ -n "$limit_keep" ]; then kill "$limit_keep" 2>/dev/null || true; fi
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

# show copies croc's output to the log, each line starting with the time
# ([HH:MM:SS]; progress redrawn with \r stays on its line), and, every
# SHOW_EVERY seconds [10], prints croc's latest status line to the terminal,
# or how long croc has been silent: a slow transfer then looks slow, and a
# stalled one stalled.
show() {
	if ! command -v perl >/dev/null; then
		cat
		return
	fi
	perl -e '
		use IO::Select;
		use POSIX qw(strftime);
		$| = 1;
		my $every = $ARGV[0];
		my $sel = IO::Select->new(\*STDIN);
		my ($t0, $cur, $buf) = (time, "", "");
		my ($last, $seen) = ($t0, $t0);
		my $bol = 1;
		while (1) {
			if ($sel->can_read(1)) {
				my $n = sysread STDIN, $buf, 65536;
				last unless $n;
				for my $piece (split /(\n)/, $buf) {
					next if $piece eq "";
					if ($piece eq "\n") {
						print "\n";
						$bol = 1;
						next;
					}
					print strftime("[%H:%M:%S] ", localtime) if $bol;
					print $piece;
					$bol = 0;
				}
				$seen = time;
				for (split /[\r\n]+/, $buf) { $cur = $_ if /\S/ && !/^\[debug\]/ }
			}
			next if time - $last < $every;
			$last = time;
			(my $s = $cur) =~ s/^\s+|\s+$//g;
			$s = substr $s, 0, 140;
			my $quiet = time - $seen >= $every ? sprintf("  (no new output for %ds)", time - $seen) : "";
			printf STDERR "      %s%4ds  %s%s\n", $ENV{SHOW_PREFIX} // "", time - $t0, $s, $quiet;
		}
	' "${SHOW_EVERY:-10}"
}

# hide removes the relay password from croc output before it is saved. It
# passes output on at once, up to the last \r or \n: croc's progress bar ends
# its lines with \r, so a line-based filter would hold a whole transfer back
# and the log would look silent while data moves. Only a tail that could be
# the start of the password waits for more (a password has no \r or \n).
hide() {
	if command -v perl >/dev/null; then
		perl -e '
			$| = 1;
			my $p = $ENV{CROC_PASS} // "";
			my $keep = length($p) > 1 ? length($p) - 1 : 0;
			my $buf = "";
			while (sysread(STDIN, my $chunk, 65536)) {
				$buf .= $chunk;
				$buf =~ s/\Q$p\E/****/g if length $p;
				my ($r, $n) = (rindex($buf, "\r"), rindex($buf, "\n"));
				my $upto = 1 + ($r > $n ? $r : $n);
				$upto = length($buf) - $keep if length($buf) - $keep > $upto;
				print substr($buf, 0, $upto, "") if $upto > 0;
			}
			print $buf;
		'
	else
		grep -v -F -- "${CROC_PASS:-}"
	fi
}
