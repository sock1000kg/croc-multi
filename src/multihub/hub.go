// Package multihub is the relay side of croc's 1-to-N multi-send mode (owner:
// D, milestone M1a). The relay (src/tcp/multi_room.go) hands every connection
// that asked for a "multi:" room to Hub.Serve.
//
// A room holds one sender (member ID 1) and up to N receivers (IDs 2, 3, ...).
// The hub only routes; it never decrypts anything:
//
//	DATA        sender → the room's disk buffer → every started receiver
//	START/STOP  sender → hub        (stream the buffer to one receiver from record k / stop)
//	DIRECT      sender ↔ one receiver (PAKE, session key, ready/done/fail)
//	KICK        sender → hub        (close one receiver)
//	MEMBER_JOINED / MEMBER_LEFT     hub → sender
//
// plan-v2 (phan-cong-v2.md §3.3): DATA is appended to the room's spool
// (src/multispool) and never waits for receivers. Each receiver has its own
// writer goroutine that sends its control frames first and otherwise the next
// spool record from where the sender STARTed it, at that receiver's own pace.
// A receiver whose single Send blocks for StallTimeout is dropped; nobody else
// is slowed. The spool is deleted when the sender leaves. Frame layouts live
// in src/multiwire.
package multihub

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/multispool"
	"github.com/schollz/croc/v11/src/multiwire"
)

var (
	errStalled    = errors.New("member stalled")
	errMemberGone = errors.New("member gone")
)

// The hub's frame codec, frame types, error codes and roles all come from
// src/multiwire, the contract shared with the clients.

// encode wraps multiwire.Encode for frames the hub builds. Each one is either
// tiny (ACK, PING, ERROR, MEMBER_*) or re-wraps a payload that already passed
// multiwire.Decode's MaxFrame check with the same 6-byte header, so Encode
// cannot fail here and the error is safe to drop.
func encode(f multiwire.Frame) []byte {
	b, _ := multiwire.Encode(f)
	return b
}

// errorFrame builds an encoded ERROR frame: code u8 | message.
func errorFrame(code uint8, msg string) []byte {
	return encode(multiwire.ErrorFrame(code, msg))
}

type room struct {
	// Full room name ("multi:<hex>"); log only shortRoom(name).
	name string

	// The host
	sender Conn

	members map[uint16]*member

	// Sender alwasy has ID = 1, so this starts at 2
	nextID uint16

	maxReceivers uint8

	// spool holds every DATA frame of the room, encoded, for its whole life.
	spool *multispool.Spool

	// open is set, under hub.mu, once the spool exists and the sender's
	// cleanup is in place. Before that the room is only claimed: receivers
	// get no-sender and retry.
	open bool

	// ready is closed once the sender has its JOIN_ACK. Receivers admitted
	// earlier wait for it before MEMBER_JOINED, so the sender's first frame
	// is always its JOIN_ACK.
	ready chan struct{}
}

// Default limits, from docs/contracts.md §2.3. `croc relay` sets them with
// --multi-max-receivers and --multi-stall-timeout.
const (
	DefaultMaxReceivers = 16
	DefaultStallTimeout = 30 * time.Second
	DefaultPingInterval = 15 * time.Second
	DefaultIdleTimeout  = 60 * time.Second
)

// Config holds the hub's limits. A zero field means "use the default".
type Config struct {
	// MaxReceivers caps receivers per room. A sender may ask for fewer in its
	// JOIN, never more. At most 255, because JOIN_ACK carries it in one byte.
	MaxReceivers int

	// StallTimeout is how long one Send to a receiver may block before the
	// hub drops that receiver.
	StallTimeout time.Duration

	// Spool is where rooms buffer their DATA and how much they may use. An
	// empty Dir means DefaultSpoolDir, shared with other relays on the host.
	Spool multispool.Config

	// PingInterval is how often the hub sends PING to every client. Clients
	// answer each PING with a PING (contracts.md §2.3), which keeps idle
	// connections alive through NAT and proves the client is still there.
	PingInterval time.Duration

	// IdleTimeout closes a connection the hub has heard nothing from for this
	// long (laptop asleep, Wi-Fi gone: TCP often never reports these).
	// Must be longer than PingInterval.
	IdleTimeout time.Duration

	// StatsInterval is how often the sender gets STATS.
	StatsInterval time.Duration
}

// Hub is the set of live multi-send rooms on one relay. It is safe for
// concurrent use: the relay calls Serve once per connection, each in its own
// goroutine.
type Hub struct {
	cfg   Config
	mu    sync.Mutex
	rooms map[string]*room

	spoolOnce sync.Once
	spools    *multispool.Manager
	spoolErr  error
}

// DefaultSpoolDir is where rooms buffer DATA when Config.Spool.Dir is empty.
func DefaultSpoolDir() string { return filepath.Join(os.TempDir(), "croc-multi") }

// PrepareSpool sets up the disk buffer now instead of at the first room: a
// relay calls it at startup, so a bad --multi-spool-dir stops the relay
// right away and a crash's leftovers are swept before anyone joins.
func (hub *Hub) PrepareSpool() error {
	_, err := hub.spoolManager()
	return err
}

// spoolManager creates the spool manager on first use, so New keeps its
// error-free signature; a failure refuses every sender with a clear error.
func (hub *Hub) spoolManager() (*multispool.Manager, error) {
	hub.spoolOnce.Do(func() {
		cfg := hub.cfg.Spool
		if cfg.Dir == "" {
			// Other relays and tests on this host may use it too, so no
			// startup sweep there (it would delete their live spools).
			cfg.Dir, cfg.Shared = DefaultSpoolDir(), true
		}
		hub.spools, hub.spoolErr = multispool.NewManager(cfg)
	})
	return hub.spools, hub.spoolErr
}

// New returns a hub with no rooms. Zero Config fields get the defaults above.
func New(cfg Config) *Hub {
	if cfg.MaxReceivers <= 0 {
		cfg.MaxReceivers = DefaultMaxReceivers
	}
	if cfg.MaxReceivers > 255 {
		cfg.MaxReceivers = 255
	}
	if cfg.StatsInterval <= 0 {
		cfg.StatsInterval = DefaultStatsInterval
	}
	if cfg.StallTimeout <= 0 {
		cfg.StallTimeout = DefaultStallTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.PingInterval <= 0 {
		cfg.PingInterval = DefaultPingInterval
	}
	if cfg.PingInterval >= cfg.IdleTimeout {
		// Otherwise a client that answers every PING could still time out.
		cfg.PingInterval = cfg.IdleTimeout / 4
	}
	return &Hub{cfg: cfg, rooms: make(map[string]*room)}
}

// Serve runs one client connection until it disconnects. The first frame
// must be a JOIN: a sender creates roomName, a receiver joins it. Serve closes
// c before returning; the error says why the connection ended.
func (hub *Hub) Serve(roomName string, c Conn) error {
	// auto close Conn when Serve returns
	defer c.Close()

	// Idle timeout: close c if nothing arrives for IdleTimeout. idleConn
	// resets the timer on every successful Receive, and the close makes the
	// read loops below fail, so their normal cleanup runs.
	timer := time.AfterFunc(hub.cfg.IdleTimeout, func() { c.Close() })
	defer timer.Stop()
	c = idleConn{Conn: c, timer: timer, d: hub.cfg.IdleTimeout}

	// First frame must be JOIN
	raw, err := c.Receive()
	if err != nil {
		return err
	}

	joinFrame, err := multiwire.Decode(raw)
	if err != nil || joinFrame.Type != multiwire.TypeJoin {
		log.Debugf("multi room %s: join refused from %s: first frame is not a JOIN", shortRoom(roomName), c.RemoteAddr())
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "expected JOIN frame"))
		return errors.New("invalid initial frame")
	}
	join, err := multiwire.ParseJoin(joinFrame.Payload)
	if err != nil {
		log.Debugf("multi room %s: join refused from %s: %v", shortRoom(roomName), c.RemoteAddr(), err)
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "malformed JOIN"))
		return err
	}
	if join.Version != multiwire.Version {
		log.Debugf("multi room %s: join refused from %s: version %d", shortRoom(roomName), c.RemoteAddr(), join.Version)
		_ = c.Send(errorFrame(multiwire.ErrBadVersion, "version not supported"))
		return errors.New("invalid frame version")
	}

	role := join.Role
	switch role {
	case multiwire.RoleSender:
		// The sender's receiver count, capped by the hub's own limit (0 = the limit).
		// join.TotalSize sizes the room's disk buffer (V1b).
		var maxReceivers uint8 = uint8(hub.cfg.MaxReceivers)
		if join.MaxReceivers > 0 && int(join.MaxReceivers) < hub.cfg.MaxReceivers {
			maxReceivers = join.MaxReceivers
		}

		return hub.serveSender(roomName, c, maxReceivers, join.TotalSize)

	case multiwire.RoleReceiver:
		return hub.serveReceiver(roomName, c)

	default:
		log.Debugf("multi room %s: join refused from %s: unknown role %d", shortRoom(roomName), c.RemoteAddr(), role)
		_ = c.Send(errorFrame(multiwire.ErrBadFrame, "unknown role"))
		return errors.New("unknown role")
	}
}

// leftReasonName names a MEMBER_LEFT reason for the log.
func leftReasonName(reason uint8) string {
	switch reason {
	case multiwire.LeftQuit:
		return "quit"
	case multiwire.LeftSlow:
		return "slow: stall timeout"
	case multiwire.LeftNetwork:
		return "network"
	}
	return "unknown"
}

// shortRoom prints only the first 8 hex chars of "multi:<sha256>", so the
// relay log never holds the full room name.
func shortRoom(name string) string {
	name = strings.TrimPrefix(name, "multi:")
	if len(name) > 8 {
		name = name[:8]
	}
	return name
}
