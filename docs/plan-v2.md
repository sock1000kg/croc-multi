# Plan: multi-send — disk buffer, resume, and croc 1-1 fallback

## Context

Today the hub copies each DATA frame into an 8 MB RAM queue per receiver (`src/multihub/hub.go`), so:
- the room moves in lockstep with the slowest receiver;
- a dropped receiver can't resume (the room locks at the first DATA, and `multirecv.Receiver.Close` deletes partial files);
- when the relay route (y) is the bottleneck, the hub can't beat plain croc 1-1, which can go over LAN or direct ([danh-doi.md](danh-doi.md), case C2 with y ≤ x).

Goal:
1. **Disk buffer.** The hub spools the encrypted stream to disk for the life of the room, and each receiver reads at its own pace. The spool is deleted when the room closes, i.e. when the sender leaves. The sender must stay online; it is still the only holder of the key.
2. **Route choice (sender online).** The hub reports measured rates. The sender moves receivers to croc's own 1-1 client (LAN → direct → croc's public relay, D20) **one at a time**, while that still beats the hub for them, so the sender's upload (x) and the relay's egress (y) are both used (D23; the math is in [danh-doi.md](danh-doi.md) §8.6). Each move is checked, and undone if croc 1-1 is not faster than the hub was for that receiver (D25). `--route auto|hub|direct` overrides it.
3. **Resume on either route.** A receiver that re-runs `croc --multi CODE` into the same `--out` folder continues from its partial files, whichever route wrote them, even if the sender restarted with the same files. A reconnect runs PAKE again and goes through `--approve` again.
4. **No lobby.** The sender starts uploading immediately. `--receivers N` is a maximum.

The project is still in development and has no existing clients, so the wire protocol is changed in place: no version bump and no compatibility code.

## Decisions (settled; all are needed before coding)

| # | Topic | Decision |
|---|---|---|
| D1 | Lobby | Removed. Every joiner, early, late or reconnecting, goes through the same path: PAKE → approve → `ready` → `START(k)`. |
| D2 | `--receivers N` | The maximum number of slots. A slot is taken when the sender STARTs a receiver. When all are taken, newcomers get the existing `reject("locked")`. |
| D3 | When the sender exits | When all N slots are done, or on Ctrl+C. It prints who finished; the exit code is 0 only if all N are done. The room and buffer are deleted. |
| D4 | `--timeout` | Removed (this supersedes the old TODO that `--timeout` kills the session). |
| D5 | Slot identity across reconnects | On its first run the receiver creates a random 16-byte `receiverID` and stores it in its sidecar. It sends the ID inside the encrypted `ready` message, and the sender maps `receiverID → slot`. A known ID gets its old slot back; an unknown one needs a free slot. |
| D6 | Done token | Unchanged: `DoneToken(dataKey, memberID)` of the *current* connection. `done` always travels on the connection that received the token, so a new member ID per reconnect needs no change. |
| D7 | Partial-file format | croc 1-1's format: final path, preallocated to full size, all-zero chunks = missing (`utils.MissingChunks`). This replaces L's temp-then-publish. A file that fails its hash is deleted. |
| D8 | Resume key | `manifestID = sha256(sorted (path, size) list)`, with the sidecar at `--out/.croc-multi-<manifestID[:16]>.json`. Same files means the same ID, even after a sender restart (new dataKey). Integrity comes from the SHA-256 at each file's end. |
| D9 | Verification on the 1-1 route | Trust croc 1-1's own hash check, then mark the files verified in the sidecar. |
| D10 | Same file set on both routes | The 1-1 route runs the croc CLI as a child (D20), which walks the paths itself. `buildManifest` also returns `exclusions`: the paths, relative to each folder argument, of every entry it skipped (symlinks inside folders, FIFOs, devices). The child gets `--exclude-file <exclusions>`, croc's own exact-path exclusion (`exactPathExcluded`, `src/croc/croc.go:1306`). Eligibility (D21) proves the child will see exactly the manifest. |
| D11 | Hub admission | Keep the hub's existing connection cap: min(N, relay `--multi-max-receivers`), via JOIN_ACK `maxReceivers`. A reconnecting receiver's old connection has already dropped, so its hub seat is free. Strangers are kicked by the sender after a failed PAKE or a refusal (existing behaviour). |
| D12 | Approval prompts mid-transfer | Prompts now appear while the progress line is being redrawn. The approver gets `pause/resume` hooks; `multi_ui.go` stops redrawing while a prompt is open, then redraws. The approver's ctx becomes the session ctx (it used to be the lobby ctx). |
| D13 | Clock and bench lines | Per receiver: from its START to its `done`, measured on the sender. `role=send`: from the sender's start to the last slot's `done`. Update `docs/bench.md` "Cách tính" and `docs/test-steps.md`. |
| D14 | Room too big for the buffer | The hub refuses the JOIN if `totalSize` doesn't fit the room or global limits. The sender prints "file larger than this relay's buffer (X GB)". There is no RAM fallback. |
| D15 | Joining after the upload finished | The hub serves from disk. The route rule uses the x measured in D24. |
| D16 | Sender leaves mid-transfer | The receiver keeps its partials and sidecar, and prints "sender left; run the same command again to resume once the sender is back". The existing no-sender retry (30 s) stays. |
| D17 | 1-1 progress | The sender's croc child reports its path and bytes sent through a status file (D25), so the UI shows bytes for `1-1` receivers too. Our process never reads `croc.Client.TotalSent` (it resets per file and is a data race from outside). |
| D18 | Relay flags | Remove `--multi-queue-mb`. Keep `--multi-stall-timeout`, now meaning one Send blocked this long. Add the spool flags (§5). |
| D19 | Web (croc-web) | Out of scope for this plan. |
| D20 | How the 1-1 route runs croc | As a **child process** of our own executable (`os.Executable()`), `croc send` / `croc receive`, never croc as a library. Tested 2026-12-02: as a library, `Quiet` replaces `os.Stderr` for the whole process (it would silence our UI, and it is the only global write between two clients); without `Quiet`, croc prints the relay password, the 1-1 code and its own progress bars. A child isolates all of that. Child setup: `CROC_SECRET` in the environment (not in `ps`); `CROC_CONFIG_DIR` set to an empty temp folder so a user's `--remember` settings or classic mode can't override our flags; global flags (`--yes`, `--quiet`, `--no-update-check`, `--ignore-stdin`, `--overwrite` for receive) **before** the subcommand (`--ignore-stdin`: tested 2026-12-03, a sender whose stdin is a socket or pipe reads stdin as the data to send and never starts); `--out <dir>` instead of `chdir`; output discarded. **Relay and transport (decided 2026-12-03):** the child uses **croc's public relay**: no `--relay` and no `CROC_PASS`, so croc's defaults apply (`croc.schollz.com:9009`, the public password). A 1-1 over our own relay uses the same y as the hub and costs another x, so it can only lose (danh-doi §8.6); croc's public relay is a different server, so it adds capacity. Transport stays `auto` (no `--transport` flag): LAN shortcut first, then Tailcat direct, with the public relay as fallback when Tailcat isn't ready within 1 s (our build's head start, was 350 ms upstream; see "Tailcat results"). Below 128 MiB `auto` skips Tailcat and uses the relay; D23's 30 s rule rarely moves transfers that small. |
| D21 | Which sends may use the 1-1 route | Only when all of these hold; otherwise every receiver of that send stays on the hub: (1) no argument on the command line is a symlink (our manifest follows it, croc sends a symlink); (2) no exclusion contains a comma or leading/trailing whitespace (the CLI splits on commas and trims); (3) the joined `--exclude-file` value is under 30 000 characters (Windows command-line limit); (4) **proof:** `croc.GetFilesInfoWithExactExclusionsContext(args, exclusions)`, the same function the child runs, returns exactly the manifest's (path, size) set and empty dirs. (4) catches the case where one exclusion also hits a normal file in another folder argument, because croc applies the list to every folder. The check runs once, before any route decision. |
| D22 | Child lifecycle (mandatory) | The hub link is the control plane; the croc child never outlives it. Tested: a croc receiver whose sender died hangs for minutes, and a croc sender with no receiver waits forever. Rules: start every child with `exec.CommandContext` and a ctx derived from that receiver's session; `cmd.Cancel` sends `os.Interrupt` (croc closes its file and exits; measured 0.01 s), `cmd.WaitDelay = 3s` then SIGKILL. Receiver: cancel on `sender-gone`, on losing its hub link, and on Ctrl+C; keep the partials and sidecar, print D16's message. Sender: start its child **before** sending `direct`; cancel that receiver's child on its `MEMBER_LEFT` / hub drop, on Ctrl+C, and when the receiver reports `ready{Reason: "direct-failed"}` (its child exits 1 after ~5 s when no sender is reachable; it retries 3 times first), after which the slot goes back to the hub for good. A dropped receiver that comes back is handled as a new join (D5), which starts a fresh child with a new secret. |
| D23 | How many receivers move to 1-1 | One at a time; never all at once. Every 10 s, if no move is being checked (D25), take the slowest receiver on the hub (rate r from the last 10 s of STATS) and move it if `r × 1.5 < x / (m + 2)` while the hub is still taking in the upload, or `r × 1.5 < x / (m + 1)` after, where m = receivers already on 1-1 (the hub counts as one stream on the sender's upload), **and** it still has at least 30 s left on the hub (`remaining / r`). A receiver moves at most once. The rule stops by itself near the balance point `m* = (n·x − y)/(x + y)` (upload running) or `n·x/(x + y)` (after), where every receiver gets about `(x + y)/n`: once hub receivers are capped by the hub's intake `x/(m+1)`, the condition can no longer hold. `--route hub` never moves anyone; `--route direct` moves everyone right after `ready`, with no D25 check. |
| D24 | Measuring x | There is no lobby and the spool doesn't wait for receivers, so the hub's intake in the first seconds is the sender's upload rate. The hub sends STATS from the moment the room opens (not only when it has receivers). The sender takes x = intake rate over the last 10 s while no 1-1 child is running, and freezes it when the first child starts (after that the hub only gets `x/(m+1)`). If the upload finishes first, the last value stays. |
| D25 | Checking a move, and moving back | The sender's croc child writes `{"path","bytes"}` every second to a status file named by the env var `CROC_MULTI_STATUS_FILE` (set by `multidirect`). `path` is `lan`, `direct`, `derp`, `relay`, or empty while croc negotiates. 15 s after the move the sender keeps the 1-1 if its rate (bytes over the last 10 s of the status file) is at least 1.05 × the receiver's hub rate just before the move, whatever the path; otherwise it moves the receiver back (it was limited by its own download, or the public relay or DERP is slow). Only a 5% margin, because the move already frees the receiver's share of y for the others: the mover only has to not lose. `path` is still reported, for the UI and logs. The child uses croc's public relay (D20), not ours, so `relay` is no longer a reason to move back on its own. Moving back: cancel the sender's child (D22), send `hub` to the receiver; it cancels its child, saves the sidecar and sends `ready{resume}`; the sender sends `START(k)`. No data is lost: both routes share the partial format (D7). The slot stays on the hub for good. |
| D26 | A receiver on the sender's network | `--route auto` cannot see a LAN in the rates: x is the sender's upload to the relay, so in one classroom (everyone behind one router) D23 never moves anyone, although croc 1-1 would take the LAN. So when the relay saw a receiver at the sender's public IP (same IPv4 address, or same IPv6 /64; loopback excluded), that receiver moves to 1-1 right after `ready`, without the D23 rule and without waiting its turn. The sender learns its own IP from the relay handshake, the receiver's from MEMBER_JOINED; no wire change. Such a child is not counted in m and does not freeze x (LAN traffic does not use the sender's upload). Every receiver on the sender's network moves at once, in parallel (a class wants parallel LAN children, and running them together measures the speed they share). 15 s after the move the sender checks it. A child whose path is not `lan` or `direct` (a shared IP that is not one network, such as carrier-grade NAT) goes back to the hub at once. A local child goes back if it is clearly slower than the hub: `1.5 × LAN rate < reference`, the reference being the best hub rate among receivers that already came back from the LAN (they share the same links; receivers on other networks say nothing about this one), or x before any has. Equal speed stays: going back costs a switch and puts one more receiver on the hub's shared links, while the LAN costs the others nothing; the margin is D23's 1.5 (busy Wi-Fi is the case it catches: every LAN copy crosses the air twice). **Returns are one at a time**: per check only the slowest failing child goes back, and the next no sooner than 15 s later; the others are checked again then. The children share one LAN, so one leaving speeds up the rest, and its hub rate becomes a measured reference; returning them all at once would put the whole class on the hub, each judged against a rate meant for one receiver. After going back, D23 may still move it once. At most one same-network move and one return per receiver, and each check runs once, so there is no switching loop. |

## Resume mechanics

- Sidecar JSON:
  - `{receiverID, manifestID, files: [{path, size, verified}]}`;
  - written atomically (temp file then rename) when it changes (start, a file verified or dropped) and on exit;
  - deleted after `done`.
- Only files listed in the sidecar are adopted. An unrelated file with the same name still fails with "destination already exists" (`multirecv.New`, `src/multirecv/receive.go:102`).
- `resumePoints()`: for each file in manifest order, it reports `verified`, or `firstGap` from `utils.MissingChunks` (`src/utils/utils.go:443`), rounded down to `multiwire.ChunkSize`.
- The hub-route resume point is the first unverified file at its `firstGap`.
  - A fully written but unverified file resumes at its file-end record, so its hash is still checked.
  - Data after the gap is rewritten with identical bytes.
  - `writeChunk` treats `written = firstGap` as its starting point.
- croc 1-1 resumes from the same files by itself: `setupLocalFile` (`src/croc/croc.go:3309-3346`).

## Protocol changes (`src/multiwire`, `docs/contracts.md`)

- The sender's JOIN gains `totalSize u64` (D14).
- New frames:
  - `START` (sender→hub): `memberID u16 | fromRecord u64`. The hub streams the spool to that member from record k. A member that hasn't been started gets no DATA.
  - `STOP` (sender→hub): `memberID u16`. Stops DATA to that member; its control traffic keeps flowing. Used when moving it to 1-1.
  - `STATS` (hub→sender, every 2 s): `ingestBytes u64 | count u8 | {memberID u16, deliveredBytes u64}…`. Raw counters; the sender computes the rates.
- Remove `room-locked` and the hub's lock-on-first-DATA.
- Deterministic records: `StreamFiles` (`src/multisend/sender.go`) switches to `io.ReadFull`, so every chunk except a file's last is exactly `ChunkSize`. Add a pure `multiwire.RecordIndex(sizes []int64, fileIdx int, offset int64) uint64` in a new `src/multiwire/index.go`.
- Control JSON (DIRECT):
  - `ready` gains `receiverID` and `resume: [{idx, verified, firstGap}]`;
  - new `direct {secret}` (sender→receiver);
  - `done` is unchanged.

## Components

### 1. `src/multispool` (new package) — the disk buffer
- `Manager` (one per relay):
  - `Config{Dir, MaxRoomBytes, MaxTotalBytes, MinFreeBytes}`, with defaults in the style of `src/store/service.go` (5 GiB total, 512 MB min free);
  - `New` deletes leftover `*.spool` files (the same idea as store's `recover/Sweep`);
  - free space comes from `src/diskusage` (`NewDiskUsage(dir).Available()`).
- `Spool` (one per room): an append-only `len u32 | payload` file plus an in-memory offset index (about 256 KB per GiB).
  - `Reserve(totalSize)`;
  - `Append(payload)`;
  - `NewReader(k).Next(ctx)` blocks until record k exists or the spool closes. A notify channel is closed and replaced on every append;
  - `Close()` deletes the file.
- Not reused: `store.Service` itself (upload-then-download, HTTP, chunk files). Only its limit pattern, `diskusage` and the startup sweep carry over.

### 2. `src/multihub` — the hub on top of the spool
Split the 600-line `hub.go` into:
- `hub.go`: Config, Hub, Serve, JOIN parsing;
- `sender.go`: `serveSender`. DATA is appended to the spool; it handles START/STOP/KICK/DIRECT; on exit, `spool.Close()`;
- `receiver.go`: `serveReceiver` plus the writer, which sends control frames first (a small chan) and otherwise the next spool record once the member is started;
- `stats.go`: the STATS ticker, from the moment the room opens (D24).

`QueueBytes` and `enqueue`'s stall logic go away. The idle timeout stays. The relay wiring stays `tcp.Server.multiHub` (`src/tcp/tcp.go:115`, `options.go:162`), now given a spool Manager.

### 3. `src/multisend` — sender
- `client.go` (`sendSession` is rewritten):
  - `StreamFiles` starts at once;
  - one loop handles joins, route decisions, per-receiver results and STATS;
  - it exits per D3.
- `join.go` (new, replaces `lobby.go`'s run/drain/kickPending): every `MEMBER_JOINED` → `authorizeReceiver` (kept) → `ready{receiverID, resume}` → slot check (D2/D5) → `START(RecordIndex(...))` or a 1-1 handover. The guess limiter and the approver are kept.
- `route.go` (new): two pure functions, `pickMove` (D23) and `keepDirect` (D25). A comment states the formula and its limit: with `Transport: auto`, croc 1-1 tries direct only for transfers of at least 128 MiB (`src/croc/tailcat_negotiation.go:26`); below that, it gets LAN or croc's public relay, and D25 moves the receiver back if that is slower than the hub.
- `direct.go` (new): only for sends that passed D21. Generate a secret with `codephrase.Generate`, send `STOP(id)` and `direct{secret}`, then `multidirect.Send` (the croc child, D20, D22).
- `manifest.go`: also return `exclusions` (D10) and the D21 eligibility result.
- `approve.go`: pause/resume hooks and the session ctx (D12).
- `types.go`: remove `Timeout`; add `Route` to `SendOptions` and `PeerProgress`.

### 4. `src/multirecv` — receiver
- `receive.go`:
  - writes croc-format partials (D7);
  - `New(outDir, session, sidecar)` adopts the listed partials;
  - `Close(keepPartial bool)`.
- `resume.go` (new): the sidecar and `resumePoints()`.
- `direct.go` (new): on `direct{secret}`:
  1. stop consuming DATA and save the sidecar;
  2. run `multidirect.Receive` (the croc child with `--out`, D20), cancelled per D22;
  3. on exit code 0, mark the files verified (D9) and send `done{token}` over the hub link;
  4. on `hub` (D25): cancel the child, save the sidecar, send `ready{resume}` and go back to reading DATA.

  `--overwrite` is safe because `multirecv.New` has already rejected unrelated existing files.
- `stream.go`/`client.go`: the loop also watches for `direct`. It prints D16's message when the sender is gone.

### 4b. `src/croc` — status file for the 1-1 child (D25)
- `Options.StatusFile`, read by the CLI from the env var `CROC_MULTI_STATUS_FILE` only (no flag, users never see it).
- An atomic byte counter, incremented next to the sender's `c.TotalSent += n` (`src/croc/croc.go`, the sender unit loop: the only place sending adds to it).
- While `Send` runs, a goroutine writes `{"path":…,"bytes":N}` to the file every second, overwriting it in place (a rename over a file being read fails on Windows, seen 2026-12-03; readers skip a read that isn't valid JSON). `path` from what croc already tracks: `selectedDataTransport` + `peerToPeerDataPath()` → `lan` (relay transport over a peer-to-peer route), `relay`, `direct` (tailcat direct), `derp` (tailcat, not direct), `""` (not chosen yet).
- A file, not stdout: croc's output is not reliably clean even with `--quiet`, and extra file handles don't work on Windows.

### 5. CLI and deploy
- `croc relay` (`src/cli/cli.go:179-181`, `1203-1213`):
  - add `--multi-spool-dir` (default `os.TempDir()/croc-multi`), `--multi-spool-max-gb`, `--multi-room-max-gb` and `--multi-spool-min-free-mb`;
  - make the flag changes in D18.
- `croc send --receivers N --route auto|hub|direct`. Remove `--timeout` (`src/cli/multi.go:42-46`).
- `src/cli/multi_ui.go`:
  - no lobby state (`start` zero "while in the lobby", line 38, and lines 156-173);
  - a route column;
  - pause while a prompt is open (D12);
  - D13's clock.
- The Ansible relay unit sets `--multi-spool-dir /mnt/croc-spool`, the B1s 4 GiB temp SSD.

## Existing tests and docs that encode the old design (must be rewritten, not just fixed)
- Tests:
  - `src/multihub/hub_test.go`: lockstep, room-locked, queue/stall;
  - `src/multisend/lobby_test.go`, `m1_integration_test.go`, `progress_test.go`, `approve_test.go`: lobby, `--timeout`, prompt ctx;
  - `src/multirecv/receive_test.go`, `hub_integration_test.go`: temp-then-publish, "Close deletes partials";
  - `src/cli/multi_ui_test.go`, `src/cli/cli_test.go`: lobby display and the relay/send flags.
- Docs:
  - `docs/contracts.md`: §1 (5 s JOIN_ACK unchanged), §2.1 frames, §2.2 `room-locked`, §2.3 rules (lock, queue, stall), §5.4 SendOptions;
  - `docs/plan.md`, `docs/phan-cong.md`, `docs/test-steps.md`, `docs/multi-e2e-test.md`, `docs/bench.md`.

## PR order (each mergeable, tests green, `go fix ./...` clean)
1. **Wire changes**: frames, `RecordIndex`, deterministic `StreamFiles`, contracts.md.
2. **Spool + hub**: `multispool`, the hub split, START/STOP/STATS, no lockstep, deletion on close, relay flags. The sender still uses its lobby but sends `START(id, 0)`.
3. **No lobby + resume**: `join.go`, slots (D2–D6), sidecar, croc-format partials, removal of room-locked and `--timeout`, UI changes (D12, D13).
4. **1-1 route**: `route.go`, both `direct.go` files, `--route`, the UI route column.

Every new file starts with a short comment explaining its role and which decision, formula or contract section it implements. The pure logic (`RecordIndex`, `pickMove`, `keepDirect`, `resumePoints`, slot assignment) is kept apart from I/O so it can be table-tested.

## Spike results (2026-12-02, one machine, local relay)
- Two concurrent croc 1-1 sends: both correct. croc picks free local relay ports itself; receivers took the LAN path.
- croc resume from its partial format, as library and as CLI child: half zeroed → only 32 of 64 MiB sent; scattered holes → only the holes; complete → 0 bytes; wrong size → full resend; a corrupted kept byte → croc's hash check fails and it resends the file, result correct (D9 holds). Works with LAN disabled too.
- Killing a receiver leaves a full-size partial; re-running resumes. The sender's croc returns an error about 4 s later.
- **Receiver hangs when its sender dies** (215 s until stopped; 55 s even after a cancelled sender notified it). **A sender with no receiver waits forever.** → D22.
- `croc.NewCtx` cancellation works for `Send` and `Receive` (returns at the cancel, no leaked goroutines); the CLI child exits 0.01 s after `os.Interrupt`.
- Library-only problems that D20 avoids: `Quiet` swaps `os.Stderr` process-wide (the cross-client data race); output without it leaks the relay password; croc's own per-client race (`nextReconnectRoom` written by the transfer goroutine, read by `redactError`).
- croc's native handling of odd folder entries: relative symlink → sent as symlink; absolute or `../` symlink → receiver refuses the **whole** transfer; FIFO → sender blocks forever. With `--exclude-file` of our skipped paths, all are excluded before being opened. One exclusion list applies to every folder argument → D21 (4).
- A 200 MiB file on `auto`: LAN when available; otherwise tailcat/DERP was tried, failed in ~1 s here, and fell back to the relay.
- `utils.MissingChunks` (resume points) draws a "Checking" bar on stderr for files > 10 MB, like croc 1-1 does. Accepted.
- Not tested: Windows (`Truncate` on NTFS, child signals: on Windows `Process.Signal(os.Interrupt)` fails, so the child is only killed after `WaitDelay`; check the partial file survives that), real NAT direct paths. (Four concurrent 1-1 transfers: correct, 2026-12-05, `src/multidirect` tests.)

## Tailcat results (2026-12-03, Windows laptop → Linux laptop on one LAN, Azure relay, 200 MiB)
- **Bug found and fixed:** forced Tailcat (`--transport derp`) failed about half of first attempts with `dial Tailcat streams: context deadline exceeded` after 10 s. Cause, from a traced build: the sender sends its Tailcat offer before its own DERP connection is up; when the receiver reaches DERP first, its single "meow" hello is dropped ("derp-1 does not know about peer") and never resent, so both sides idle until the 10 s deadline. A longer timeout would not help. Tailscale fixed this in tailcat commit `877c996f` (2026-09-03, resend the hello every second); croc's copy (2026-08-27) predates it and upstream croc still has the bug. Backported in `internal/tailcat` (see its `UPSTREAM.md`). After: 8 of 8 forced runs direct, 5 of them recovered by a resend; setup 0.6–1.3 s.
- Not the cause (each tested): the Tailscale version (1.106.3 behaves the same), a clash with a running system Tailscale (stopping it changed nothing), WSL (native Windows fails the same way), the Windows firewall, cached state (the DERP map is in memory only).
- **Relay head start:** with upstream's 350 ms, `auto --no-local` always picked our nearby Azure relay (3 of 3) and picked croc's public relay 1 of 3, even when direct works. Our build now starts the relay after 1 s (`stagedRelayDelay`): direct 4 of 5 against the Azure relay, 3 of 3 against the public relay; the one relay win was a normal slow Tailcat setup. Only the sender's binary decides this.
- Speeds measured: LAN shortcut ≈ 150 Mbit/s; Tailcat direct 80–140 Mbit/s (on one LAN, so this is a LAN-local direct path); Azure relay alone 105–140 Mbit/s; croc's public relay 45–53 Mbit/s; DERP (from WSL) ≈ 22 Mbit/s.
- The status file now keeps the path seen while sending in its final write: croc tears the Tailcat bundle down before it, and a closed bundle reported `derp` for a direct transfer.
- Still unknown: how often direct works, and how fast, between two different homes (V3 bench).

## Verification
- Unit tests:
  - `multispool`: append/read, a blocking reader, limits, deletion on close, the startup sweep;
  - `RecordIndex` against the real `StreamFiles` output;
  - `pickMove` and `keepDirect` tables;
  - `resumePoints`, including a croc-1-1-made partial;
  - slot assignment: known ID, new ID, full.
- Hub tests (`multihub.Pipe`):
  - a stalled receiver doesn't slow a fast one;
  - `START(k)` serves from k;
  - a join after data started;
  - the spool is gone after the sender leaves;
  - a JOIN over the limit is refused.
- E2E on a local relay with the 300 MiB bench file:
  - (a) 3 receivers, the first one joins before the others and finishes first, and the sha256 matches;
  - (b) kill a receiver at about 50 %, re-run it, and it resumes into the same slot; check the bytes re-downloaded;
  - (c) `--route direct` completes via croc 1-1 (LAN);
  - (d) interrupt a 1-1 receiver, re-run it, and it resumes;
  - (e) restart the sender with the same files, and a receiver resumes from its partials;
  - (f) the sender quits, and the spool dir is empty;
  - (g) the N+1-th new receiver gets "locked".
- `go fix ./... && go vet ./... && go test ./...` before every push.
- Bench on the recreated Azure relay with the spool on `/mnt`; compare against docs/bench.md.
