#!/usr/bin/env bash
# Sets y, the relay's output to the receivers, for one V3 bench case, with tc
# on the relay VM. Run as root on the VM; v3-send.sh pipes it there over ssh:
#
#   ssh croc@VM sudo bash -s -- CASE "RECV_IPS" Y < shape.sh
#
# Cases B and S (danh-doi.md §4): everything the relay sends to the receivers
# together, Y Mbit/s. Any other case: no limit. Only the hub uses our relay
# (croc 1-1 goes over croc's public relay or a direct path), so the other
# limits are set on the machines themselves (limit.sh): x on the sender, z on
# each receiver.
set -euo pipefail
c=${1:?case}
read -r -a recv <<<"${2:-}"
Y=${3:-40}
IF=$(ip route show default | awk '{print $5; exit}')

tc qdisc del dev "$IF" root 2>/dev/null || true
tc qdisc del dev "$IF" ingress 2>/dev/null || true
ip link del ifb0 2>/dev/null || true

case $c in
B | S)
	if [ ${#recv[@]} -eq 0 ]; then
		echo "case $c needs RECV_IPS" >&2
		exit 2
	fi
	# An htb tree whose default class (the sender, ssh) is not limited.
	tc qdisc add dev "$IF" root handle 1: htb default 99
	tc class add dev "$IF" parent 1: classid 1:99 htb rate 1gbit
	tc class add dev "$IF" parent 1: classid 1:1 htb rate "${Y}mbit" ceil "${Y}mbit"
	for ip in "${recv[@]}"; do
		tc filter add dev "$IF" parent 1: protocol ip prio 1 u32 match ip dst "$ip/32" flowid 1:1
	done
	echo "$c: relay -> ${recv[*]} at $Y Mbit/s together"
	;;
*)
	echo "no limits on the relay"
	;;
esac
