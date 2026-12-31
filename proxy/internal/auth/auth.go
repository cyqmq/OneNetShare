// Package auth provides the campus-network authentication framework.
//
// The framework is provider-agnostic: protocol plugins (e.g. the Guangdong
// Telecom Tianyi "ESurfing" CCTP client protocol) implement Provider and
// register themselves via Register (called from their init()). hotspot-proxy
// selects a provider through the `auth.provider` config field; the Worker
// resolves it and runs its detect→auth→keepalive→session-resume loop.
//
// Providers are compiled in (not Go .so plugins) so the binary keeps
// cross-compiling for Windows and OpenWrt; the registry is the plugin seam.
// Events flow upward through Sink so the host (GUI, /status, logs) can observe
// the provider's lifecycle without coupling to a specific protocol.
package auth

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Event levels.
const (
	LevelInfo  = "info"
	LevelOK    = "ok"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Event is a lifecycle/log event emitted by a provider.
//
// Kind is empty for plain log lines; structured lifecycle events set Kind
// (see Kind* constants in monitor.go) and the matching detail field so a
// Monitor (or any other Sink) can judge login state without parsing text.
type Event struct {
	Level   string
	Message string
	Time    time.Time

	Kind        string // "" = plain log; otherwise Kind* below
	Status      string // KindStatus: online / auth / offline
	UserIP      string // KindAuthOK
	Err         string // KindAuthFail / KindHeartbeatFail / KindSessionResumeFail
	Interval    int    // KindHeartbeat: heartbeat interval in seconds
	Consecutive int    // KindHeartbeatFail: consecutive failure count
}

// Structured event kinds emitted by providers (all optional; plain events
// with empty Kind still reach log sinks).
const (
	KindStart             = "start"               // provider loop started
	KindStatus            = "status"              // network/auth status transition (Status field)
	KindAuthStart         = "auth_start"          // an auth attempt began
	KindAuthOK            = "auth_ok"             // login confirmed (fresh login or session resumed), UserIP set
	KindAuthFail          = "auth_fail"           // auth attempt rejected/failed, Err set
	KindHeartbeat         = "heartbeat"           // keepalive heartbeat succeeded, Interval set
	KindHeartbeatFail     = "heartbeat_fail"      // keepalive heartbeat failed, Err + Consecutive set
	KindSessionResume     = "session_resume"      // resumed previous session
	KindSessionResumeFail = "session_resume_fail" // could not resume previous session
)

// Sink receives provider events (status, auth result, heartbeat, logs).
type Sink interface {
	Emit(Event)
}

// Config is the provider-agnostic auth configuration passed to Provider.Run.
// Options carries provider-specific values (unmarshaled from the `auth` config
// section); each provider interprets its own keys.
type Config struct {
	// Provider is the selected provider name ("" → default provider).
	Provider string
	// SessionsDir persists session state across restarts ("" disables).
	SessionsDir string
	// Options holds provider-specific config (e.g. username/password/ua/...).
	Options map[string]any
}

// Provider is a campus-network authentication protocol plugin.
type Provider interface {
	// Name returns the unique provider identifier used in config `auth.provider`.
	Name() string
	// Description is a short human-readable description of the protocol.
	Description() string
	// Run drives detect→auth→keepalive→resume and blocks until ctx is canceled.
	Run(ctx context.Context, cfg Config, sink Sink) error
}

var (
	mu       sync.RWMutex
	registry = map[string]Provider{}
)

// Register adds a provider to the registry. Call from init(); panics on a
// duplicate or empty name.
func Register(p Provider) {
	mu.Lock()
	defer mu.Unlock()
	if p == nil || p.Name() == "" {
		panic("auth: provider must have a non-empty name")
	}
	if _, ok := registry[p.Name()]; ok {
		panic("auth: provider already registered: " + p.Name())
	}
	registry[p.Name()] = p
}

// Get returns a registered provider by name.
func Get(name string) (Provider, bool) {
	mu.RLock()
	defer mu.RUnlock()
	p, ok := registry[name]
	return p, ok
}

// Names returns the sorted names of registered providers.
func Names() []string {
	mu.RLock()
	defer mu.RUnlock()
	ns := make([]string, 0, len(registry))
	for n := range registry {
		ns = append(ns, n)
	}
	sort.Strings(ns)
	return ns
}

// Resolve returns the provider for cfg, defaulting to "esurfing".
func Resolve(cfg Config) (Provider, error) {
	name := strings.TrimSpace(cfg.Provider)
	if name == "" {
		name = "esurfing"
	}
	p, ok := Get(name)
	if !ok {
		return nil, fmt.Errorf("unknown auth provider %q (available: %s)", name, strings.Join(Names(), ", "))
	}
	return p, nil
}
