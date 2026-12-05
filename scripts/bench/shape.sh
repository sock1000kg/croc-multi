#!/usr/bin/env bash
# Sets the bottleneck of one V3 bench case on the relay VM with tc. Run as
# root on the VM; v3-send.sh pipes it there over ssh:
#
#   ssh croc@VM sudo bash -s -- CASE SENDER_IP "RECV_IPS" X Y Z ZSLOW < shape.sh
#
# Cases (Mbit/s; danh-doi.md §3-5):
#   off, real  no limits
#   A          x: traffic from the sender to the relay, X
#   B          y: everything the relay sends to the receivers together, Y
#   C          z: each receiver, Z
#   D          one slow receiver: the first of RECV_IPS, ZSLOW; the rest unlimited
#
# The relay tells receivers apart by public IP, so C and D need each receiver
# on its own network (not one classroom).
set -euo pipefail
c=${1:?case}
sender=${2:-}
read -r -a recv <<<"${3:-}"
X=${4:-30} Y=${5:-40} Z=${6:-20} ZS=${7:-8}
IF=$(ip route show default | awk '{print $5; exit}')

tc qdisc del dev "$IF" root 2>/dev/null || true
tc qdisc del dev "$IF" ingress 2>/dev/null || true
ip link del ifb0 2>/dev/null || true

need_recv() {
	if [ ${#recv[@]} -eq 0 ]; then
		echo "case $c needs RECV_IPS" >&2
		exit 2
	fi
	if [ "$(printf '%s\n' "${recv[@]}" | sort -u | wc -l)" -ne ${#recv[@]} ]; then
		echo "warning: receivers share an IP; the relay cannot limit them one by one" >&2
	fi
}

# egress: an htb tree whose default class (the sender, ssh) is not limited.
egress() {
	tc qdisc add dev "$IF" root handle 1: htb default 99
	tc class add dev "$IF" parent 1: classid 1:99 htb rate 1gbit
}
to() { # to IP CLASSID: send traffic for IP through CLASSID
	tc filter add dev "$IF" parent 1: protocol ip prio 1 u32 match ip dst "$1/32" flowid "$2"
}

case $c in
off | real)
	echo "no limits on $IF"
	;;
A)
	if [ -z "$sender" ]; then
		echo "case A needs the sender's IP" >&2
		exit 2
	fi
	tc qdisc add dev "$IF" handle ffff: ingress
	if modprobe ifb 2>/dev/null && ip link add ifb0 type ifb 2>/dev/null; then
		ip link set ifb0 up
		tc filter add dev "$IF" parent ffff: protocol ip u32 match ip src "$sender/32" \
			action mirred egress redirect dev ifb0
		tc qdisc add dev ifb0 root tbf rate "${X}mbit" burst 64kb latency 400ms
		echo "A: $sender -> relay at $X Mbit/s (ifb)"
	else
		# No ifb module: drop what goes over the rate instead of queueing it.
		tc filter add dev "$IF" parent ffff: protocol ip u32 match ip src "$sender/32" \
			police rate "${X}mbit" burst 256k drop flowid :1
		echo "A: $sender -> relay at $X Mbit/s (police)"
	fi
	;;
B)
	need_recv
	egress
	tc class add dev "$IF" parent 1: classid 1:1 htb rate "${Y}mbit" ceil "${Y}mbit"
	for ip in "${recv[@]}"; do to "$ip" 1:1; done
	echo "B: relay -> ${recv[*]} at $Y Mbit/s together"
	;;
C)
	need_recv
	egress
	i=10
	for ip in "${recv[@]}"; do
		tc class add dev "$IF" parent 1: classid "1:$i" htb rate "${Z}mbit" ceil "${Z}mbit"
		to "$ip" "1:$i"
		i=$((i + 1))
	done
	echo "C: relay -> each of ${recv[*]} at $Z Mbit/s"
	;;
D)
	need_recv
	egress
	tc class add dev "$IF" parent 1: classid 1:10 htb rate "${ZS}mbit" ceil "${ZS}mbit"
	to "${recv[0]}" 1:10
	echo "D: relay -> ${recv[0]} at $ZS Mbit/s, the others unlimited"
	;;
*)
	echo "unknown case $c" >&2
	exit 2
	;;
esac
