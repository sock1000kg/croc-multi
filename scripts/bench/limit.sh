#!/usr/bin/env bash
# Limits the sender's own upload (x) for the V3 bench, with tc (Linux or
# WSL2; run as root, v3-send.sh calls it through sudo):
#
#   limit.sh up MBIT     everything this machine sends
#   limit.sh off         no limit
#
# A limit on the sender itself bounds every path a transfer can take: the
# hub, croc's public relay, Tailscale DERP and a direct connection alike. A
# limit on our relay would bound the hub only.
set -euo pipefail
IF=${LIMIT_IF:-$(ip route show default | awk '{print $5; exit}')}

clear() {
	tc qdisc del dev "$IF" root 2>/dev/null || true
}

case ${1:-} in
off)
	clear
	;;
up)
	clear
	tc qdisc add dev "$IF" root tbf rate "${2:?rate}mbit" burst 64kb latency 400ms
	;;
*)
	echo "usage: limit.sh up MBIT | off" >&2
	exit 2
	;;
esac
