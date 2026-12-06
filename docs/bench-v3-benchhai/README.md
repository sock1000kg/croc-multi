# Bench V3 `benchhai` (2026-12-06)

Results of the run in `docs/danh-doi.md` §7: `results.csv`, the sender's log of
each round (`round-*.log`), the check-in, and the Azure VM receiver's own log
(`recv-1-vm.log`).

- The test files (`*.bin`, random data) are left out.
- The home IP addresses of the sender and receivers r2 and r3 are replaced by
  `ip-sender`, `ip-r2` and `ip-r3`. r1 (52.253.109.222) was a VM, since deleted.
- Log lines are as croc printed them; progress bars redraw with `\r`.

Summary: `python3 scripts/bench/v3-summary.py docs/bench-v3-benchhai`
