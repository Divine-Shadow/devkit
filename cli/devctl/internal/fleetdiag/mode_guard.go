package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

// A policy skip is not a failed observation and must not alter shared evidence.
var errCollectionSuppressed = errors.New("collection suppressed by read-only mode policy")

type modeDecision struct {
	observation statusObservation
	allowed     bool
	reason      string
}
type modeGateEntry struct {
	once     sync.Once
	done     chan struct{}
	mu       sync.Mutex
	ready    bool
	decision modeDecision
}

// One per refresh. The same bounded Windows-only read gates station telemetry,
// worker metadata and native status. Renderers never start a read.
type modeGuard struct {
	unmappedPolicy    func(context.Context, string) error
	unmappedMu        sync.Mutex
	unmappedAllowed   map[string]bool
	bindings          map[string]fleetmode.Station
	read              statusReader
	readFile          func(context.Context, string) ([]byte, error)
	statePath         string
	excluded          map[string]string
	entries           map[string]*modeGateEntry
	intentOnce        sync.Once
	localIntent       map[string]Reading
	intentUnavailable bool
	intentCleanup     atomic.Bool
	resourceCleanup   atomic.Bool
}

func newModeGuard(bindings map[string]fleetmode.Station, read statusReader, statePath string, excluded map[string]string) *modeGuard {
	g := &modeGuard{bindings: bindings, read: read, readFile: readRegularBytes, statePath: statePath, excluded: excluded, entries: map[string]*modeGateEntry{}}
	for name := range bindings {
		g.entries[name] = &modeGateEntry{done: make(chan struct{})}
	}
	for name := range excluded {
		g.entries[name] = &modeGateEntry{done: make(chan struct{})}
	}
	return g
}

func (g *modeGuard) loadIntent(ctx context.Context) {
	g.intentOnce.Do(func() {
		g.localIntent = map[string]Reading{}
		if g.statePath == "" {
			return
		}
		g.intentUnavailable = true
		data, err := g.readFile(ctx, g.statePath)
		if errors.Is(err, errPublicationCleanup) {
			g.intentCleanup.Store(true)
		}
		var state struct {
			Mode        string   `json:"mode"`
			Stations    []string `json:"stations"`
			RecordedUTC string   `json:"recordedUtc"`
		}
		if err != nil || json.Unmarshal(data, &state) != nil || (state.Mode != "vr" && state.Mode != "compute") {
			return
		}
		at, err := time.Parse(time.RFC3339Nano, state.RecordedUTC)
		if err != nil || at.After(time.Now().Add(5*time.Minute)) {
			return
		}
		g.intentUnavailable = false
		for _, name := range state.Stations {
			g.localIntent[strings.ToLower(name)] = Reading{State: "current", Source: "fleet-mode controller recorded intent", SampledAt: &at, Value: state.Mode, Detail: "durable recorded intent; not observed WSL or inhibition"}
		}
	})
}

func (g *modeGuard) check(ctx context.Context, name string) modeDecision {
	entry := g.entries[name]
	if entry == nil {
		if g.unmappedPolicy != nil {
			err := g.unmappedPolicy(ctx, name)
			g.unmappedMu.Lock()
			if g.unmappedAllowed == nil {
				g.unmappedAllowed = map[string]bool{}
			}
			g.unmappedAllowed[name] = err == nil
			g.unmappedMu.Unlock()
			if err != nil {
				return modeDecision{reason: "fixed host collection policy unconfirmed or Windows guard missing"}
			}
		}
		return modeDecision{allowed: true}
	}
	owner := false
	entry.once.Do(func() { owner = true })
	if owner {
		d := modeDecision{reason: "Windows-only mode/WSL observation unconfirmed", observation: unknownStatus("collection policy has no Windows observation", g.bindings[name])}
		if reason, excluded := g.excluded[name]; excluded {
			d.reason = "owner exclusion: " + reason
		} else {
			station := g.bindings[name]
			g.loadIntent(ctx)
			if g.intentCleanup.Load() {
				d.reason = "controller intent helper cleanup failed"
			} else {
				d.observation = g.read(ctx, station)
			}
			local := g.localIntent[strings.ToLower(station.Name)]
			// A recorded VR decision is never cleared by a merely responding guest.
			if local.Value == "vr" {
				d.observation.intent = local
			}
			switch {
			case d.observation.intent.Value == "vr":
				d.reason = "recorded VR intent; Windows-only observation"
			case d.observation.wsl.State == "current" && d.observation.wsl.Value == "off":
				d.reason = "observed WSL off; Windows-only observation"
			case d.observation.inhibition.State == "current" && d.observation.inhibition.Value == true:
				d.reason = "observed restart inhibition; Windows-only observation"
			case g.intentUnavailable:
				d.reason = "controller recorded intent unavailable; Windows-only observation"
			case !d.observation.modeConsistent:
				d.reason = "recorded Windows mode evidence is contradictory or unconfirmed"
			case d.observation.inhibition.State != "current" || d.observation.inhibition.Value != false:
				d.reason = "restart inhibition is not positively confirmed false"
			case d.observation.wsl.State == "current" && d.observation.wsl.Value == "present" && ctx.Err() == nil:
				d.allowed = true
				d.reason = "Windows-only observation settled before Linux/guest reads"
			}
		}
		entry.mu.Lock()
		entry.decision = d
		entry.ready = true
		entry.mu.Unlock()
		close(entry.done)
	} else {
		select {
		case <-entry.done:
		case <-ctx.Done():
			return modeDecision{reason: "Windows-only collection policy wait cancelled"}
		}
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.decision
}

func (g *modeGuard) allowed(ctx context.Context, name string) error {
	decision := g.check(ctx, name)
	if g.cleanupFailed() {
		return errPublicationCleanup
	}
	if !decision.allowed {
		return fmt.Errorf("%w: %s", errCollectionSuppressed, decision.reason)
	}
	return ctx.Err()
}

// Host policy is supplied independently with the qualified fixed receiver.
// Absence of a Windows mapping never converts a guarded station into Linux-only.
func (g *modeGuard) allowedPayload(ctx context.Context, b hostPayloadBinding) error {
	if b.StationPolicy == "windows-guarded" {
		if _, mapped := g.bindings[b.Station]; !mapped {
			return fmt.Errorf("%w: Windows-only policy observation is not configured", errCollectionSuppressed)
		}
	} else if b.StationPolicy != "linux-only" {
		return fmt.Errorf("%w: host collection policy unverified", errCollectionSuppressed)
	}
	return g.allowed(ctx, b.Station)
}

func (g *modeGuard) beforeRead(ctx context.Context, pin currentWorkerBinding) error {
	return g.allowed(ctx, pin.Station)
}

func (g *modeGuard) nativeAllowed(name string) bool {
	entry := g.entries[name]
	if entry == nil {
		if g.unmappedPolicy != nil {
			g.unmappedMu.Lock()
			defer g.unmappedMu.Unlock()
			return g.unmappedAllowed[name]
		}
		return true
	}
	entry.mu.Lock()
	defer entry.mu.Unlock()
	return entry.ready && entry.decision.allowed
}

func (g *modeGuard) decorate(row Row, decision modeDecision) Row {
	if _, mapped := g.bindings[row.Name]; mapped {
		row.HostObservation, row.WSLObservation = decision.observation.host, decision.observation.wsl
		row.ModeIntent, row.RestartInhibition = decision.observation.intent, decision.observation.inhibition
	}
	if _, guarded := g.entries[row.Name]; guarded || g.unmappedPolicy != nil {
		value := "allowed"
		if !decision.allowed {
			value = "suppressed"
		}
		row.CollectionPolicy = Reading{State: "current", Source: "read-only collection policy", Value: value, Detail: decision.reason}
	}
	return row
}

func (g *modeGuard) collector(linux Collector) Collector {
	return func(ctx context.Context, station Station) Row {
		decision := g.check(ctx, station.Name)
		row := emptyRow(station.Name)
		if decision.allowed {
			row = linux(ctx, station)
		} else {
			row.Reachability.Detail = decision.reason
			row.ConfiguredSSH = Reading{State: "suppressed", Source: "collection policy", Endpoint: station.Host, HostKeyAlias: station.HostKeyAlias, Outcome: "not_probed", Detail: decision.reason}
			row.Memory.Detail, row.Disk.Detail = decision.reason, decision.reason
		}
		return g.decorate(row, decision)
	}
}

func (g *modeGuard) mask(view View) View {
	view.Stations = append([]Row(nil), view.Stations...)
	for i, row := range view.Stations {
		entry := g.entries[row.Name]
		if entry == nil {
			continue
		}
		entry.mu.Lock()
		ready, decision := entry.ready, entry.decision
		entry.mu.Unlock()
		if !ready {
			decision.reason = "awaiting Windows-only collection policy"
		}
		if ready {
			row = g.decorate(row, decision)
		}
		if g.intentCleanup.Load() || g.resourceCleanup.Load() || decision.observation.host.Outcome == "cleanup_failed" {
			view.Complete = false
		}
		view.Stations[i] = row
	}
	return view
}

func (g *modeGuard) cleanupFailed() bool {
	if g.intentCleanup.Load() || g.resourceCleanup.Load() {
		return true
	}
	for _, entry := range g.entries {
		entry.mu.Lock()
		failed := entry.ready && entry.decision.observation.host.Outcome == "cleanup_failed"
		entry.mu.Unlock()
		if failed {
			return true
		}
	}
	return false
}

func collectWithModeGuard(ctx context.Context, stations []Station, fetch Collector, now func() time.Time, emit func(View) error, source *publicationSource, guard *modeGuard) error {
	return collectWithPayloadModeGuard(ctx, stations, fetch, now, emit, source, guard, nil)
}
func collectWithPayloadModeGuard(ctx context.Context, stations []Station, fetch Collector, now func() time.Time, emit func(View) error, source *publicationSource, guard *modeGuard, payload *payloadSource) error {
	err := collectSources(ctx, stations, fetch, now, func(view View) error { return emit(guard.mask(view)) }, source, payload)
	if guard.cleanupFailed() {
		return errors.Join(err, errPublicationCleanup)
	}
	return err
}
