#!/usr/bin/env bash
# Limits this machine's own link for the V3 bench, with tc (Linux or WSL2;
# run as root, v3-send.sh and v3-recv.sh call it through sudo):
#
#   limit.sh up MBIT     everything this machine sends (the sender's x)
#   limit.sh down MBIT   everything it receives (a receiver's z)
#   limit.sh off         no limit
#
# A limit on the machine itself bounds every path a transfer can take: the
# hub, croc's public relay, Tailscale DERP and a direct connection alike. A
# limit on our relay would bound the hub only.
set -euo pipefail
IF=${LIMIT_IF:-$(ip route show default | awk '{print $5; exit}')}
ifb=ifb-bench

clear() {
	tc qdisc del dev "$IF" root 2>/dev/null || true
	tc qdisc del dev "$IF" ingress 2>/dev/null || true
	ip link del "$ifb" 2>/dev/null || true
}

case ${1:-} in
off)
	clear
	;;
up)
	clear
	tc qdisc add dev "$IF" root tbf rate "${2:?rate}mbit" burst 64kb latency 400ms
	;;
down)
	clear
	tc qdisc add dev "$IF" handle ffff: ingress
	if modprobe ifb 2>/dev/null && ip link add "$ifb" type ifb 2>/dev/null; then
		# Queue what arrives, as a slow link would.
		ip link set "$ifb" up
		tc filter add dev "$IF" parent ffff: protocol all u32 match u32 0 0 \
			action mirred egress redirect dev "$ifb"
		tc qdisc add dev "$ifb" root tbf rate "${2:?rate}mbit" burst 64kb latency 400ms
	else
		# No ifb: drop what arrives over the rate; TCP slows down to it.
		tc filter add dev "$IF" parent ffff: protocol all u32 match u32 0 0 \
			police rate "${2:?rate}mbit" burst 256k drop flowid :1
	fi
	;;
*)
	echo "usage: limit.sh up MBIT | down MBIT | off" >&2
	exit 2
	;;
esac
