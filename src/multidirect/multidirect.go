// Package multidirect runs croc 1-1 as a child process for multi-send's
// direct route (D20, D22, D25; phan-cong-v2.md §3.6). multisend and
// multirecv only call Send and Receive: the croc command line, its
// environment and the child's lifetime live here, so both ends always run the
// same configuration.
//
// A child process, not croc.New in this process: croc's Quiet option swaps
// os.Stderr for the whole process (it would silence the multi-send UI and
// race with it), and without Quiet croc prints the relay password.
package multidirect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
)

// Options describes one croc 1-1 transfer.
type Options struct {
	// Relay and RelayPass select a croc relay. Empty (the normal case): the
	// child uses croc's public relays and the auto transport, so it tries
	// the LAN, then tailcat direct, then the public relay (D20, 2026-12-03).
	// Tests set a local relay.
	Relay, RelayPass string
	Secret           string   // the croc code; passed in the environment, never on the command line
	Paths            []string // sender only: the paths the user gave (croc walks folders itself)
	Exclusions       []string // sender only: paths buildManifest skipped, relative to each folder in Paths (D10, D21)
	OutDir           string   // receiver only
	// Debug keeps the child's output, with --debug, in a temporary log file
	// whose path is logged; otherwise the output is discarded.
	Debug bool
}

// Status is what a croc child last wrote to its status file
// (src/croc/status_file.go, D25).
type Status struct {
	Path  string `json:"path"`  // "lan" | "relay" | "direct" | "derp" | "" (not chosen yet)
	Bytes int64  `json:"bytes"` // file data the child has sent, or as a receiver written, so far
}

// Child lifetime (D22): on ctx cancel the child gets os.Interrupt, and is
// killed waitDelay later if it is still running. On Windows the interrupt
// fails, so the child is killed after waitDelay; its partial files stay.
const (
	waitDelay      = 3 * time.Second
	statusInterval = time.Second
	statusFileName = "status.json"
)

// childEnvDropped are variables of this process the child must not inherit:
// the secret and relay settings come from Options only, and the config dir
// is a fresh empty one (no remembered settings, no classic mode).
var childEnvDropped = []string{
	"CROC_SECRET", "CROC_PASS", "CROC_RELAY", "CROC_RELAY6", "CROC_CONFIG_DIR",
	"CROC_MULTI_STATUS_FILE", "CROC_STORE_TOKEN",
}

// Send runs croc 1-1 as the sender until the child exits or ctx is cancelled.
// It returns nil only when the child exits 0; after a cancel it returns ctx's
// error. onStatus, if not nil, gets the child's status about every second and
// once more after it exits, from the latest status file that parsed.
//
// Start Send before telling the receiver the secret: a croc receiver that
// finds no sender gives up after about 5 s, while a sender waits.
func Send(ctx context.Context, o Options, onStatus func(Status)) error {
	if len(o.Paths) == 0 {
		return errors.New("multidirect: no paths to send")
	}
	return run(ctx, o, false, onStatus)
}

// Receive runs croc 1-1 as the receiver into o.OutDir until the child exits
// or ctx is cancelled. Partial files are kept either way, so running it again
// resumes (D7). onStatus, if not nil, works as for Send; Bytes is the file
// data the child has written.
func Receive(ctx context.Context, o Options, onStatus func(Status)) error {
	if o.OutDir == "" {
		return errors.New("multidirect: no output folder")
	}
	return run(ctx, o, true, onStatus)
}

// ReceiveFunc adapts Receive to multirecv.DirectFunc, with the relay settings
// of base.
func ReceiveFunc(base Options) func(ctx context.Context, secret, outDir string, onStatus func(path string, bytes int64)) error {
	return func(ctx context.Context, secret, outDir string, onStatus func(path string, bytes int64)) error {
		o := base
		o.Secret, o.OutDir = secret, outDir
		var report func(Status)
		if onStatus != nil {
			report = func(s Status) { onStatus(s.Path, s.Bytes) }
		}
		return Receive(ctx, o, report)
	}
}

func run(ctx context.Context, o Options, receive bool, onStatus func(Status)) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("multidirect: find the croc binary: %w", err)
	}
	return runWith(ctx, exe, o, receive, onStatus)
}

// runWith is run with the croc binary given, so tests can use a built croc
// instead of the test binary.
func runWith(ctx context.Context, exe string, o Options, receive bool, onStatus func(Status)) error {
	if o.Secret == "" {
		return errors.New("multidirect: no secret")
	}
	tempDir, err := os.MkdirTemp("", "croc-multi-direct-")
	if err != nil {
		return fmt.Errorf("multidirect: %w", err)
	}
	defer os.RemoveAll(tempDir)

	cmd, err := command(ctx, exe, tempDir, o, receive)
	if err != nil {
		return err
	}
	// Stdin, Stdout and Stderr stay nil, i.e. the null device: the output is
	// dropped without a copying goroutine.
	if o.Debug {
		logFile, err := os.CreateTemp("", "croc-multi-direct-*.log")
		if err != nil {
			return fmt.Errorf("multidirect: %w", err)
		}
		defer logFile.Close()
		log.Debugf("croc 1-1 child output: %s", logFile.Name())
		cmd.Stdout, cmd.Stderr = logFile, logFile
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("multidirect: start croc: %w", err)
	}

	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()
	statusPath := filepath.Join(tempDir, statusFileName)
	var last Status
	report := func() {
		if onStatus == nil {
			return
		}
		if s, ok := readStatus(statusPath); ok {
			last = s
		}
		onStatus(last)
	}
	tick := time.NewTicker(statusInterval)
	defer tick.Stop()
	for {
		select {
		case err := <-waitErr:
			report()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				return fmt.Errorf("croc 1-1 %s: %w", role(receive), err)
			}
			return nil
		case <-tick.C:
			report()
		}
	}
}

func role(receive bool) string {
	if receive {
		return "receiver"
	}
	return "sender"
}

// readStatus reads the child's status file. The child overwrites it in place,
// so a read may catch it missing, empty or half written: none of those parse,
// and ok is false.
func readStatus(path string) (Status, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Status{}, false
	}
	var s Status
	if json.Unmarshal(b, &s) != nil {
		return Status{}, false
	}
	return s, true
}

// command builds the croc child's command: exe with the global flags first,
// then the send subcommand for a sender (a receiver has none: croc receives
// with the code from CROC_SECRET). The secret and the relay password go in
// the environment, never on the command line, and CROC_CONFIG_DIR points at
// tempDir, which must be empty. It does no I/O.
func command(ctx context.Context, exe, tempDir string, o Options, receive bool) (*exec.Cmd, error) {
	args := []string{"--yes", "--no-update-check", "--ignore-stdin"}
	if o.Debug {
		args = append(args, "--debug")
	} else {
		args = append(args, "--quiet")
	}
	if o.Relay != "" {
		args = append(args, "--relay", o.Relay)
	}
	env := childEnv(os.Environ())
	env = append(env, "CROC_SECRET="+o.Secret, "CROC_CONFIG_DIR="+tempDir)
	if o.RelayPass != "" {
		env = append(env, "CROC_PASS="+o.RelayPass)
	}
	if receive {
		args = append(args, "--overwrite", "--out", o.OutDir)
	} else {
		args = append(args, "send")
		if len(o.Exclusions) > 0 {
			for _, e := range o.Exclusions {
				if strings.Contains(e, ",") {
					// croc splits --exclude-file on commas.
					return nil, fmt.Errorf("multidirect: cannot exclude %q: the path has a comma", e)
				}
			}
			args = append(args, "--exclude-file", strings.Join(o.Exclusions, ","))
		}
		for _, p := range o.Paths {
			if strings.HasPrefix(p, "-") {
				p = "." + string(filepath.Separator) + p // not a flag
			}
			args = append(args, p)
		}
	}
	env = append(env, "CROC_MULTI_STATUS_FILE="+filepath.Join(tempDir, statusFileName))
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

// childEnv is environ without childEnvDropped. Names compare without case:
// Windows environment names are case-insensitive.
func childEnv(environ []string) []string {
	out := make([]string, 0, len(environ)+4)
	for _, kv := range environ {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(childEnvDropped, strings.ToUpper(name)) {
			out = append(out, kv)
		}
	}
	return out
}
