package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

type Config struct {
	InventoryPath             string            `json:"inventoryPath"`
	StationKnownHostsPath     string            `json:"stationKnownHostsPath"`
	RefreshSeconds            int               `json:"refreshSeconds"`
	TimeoutSeconds            int               `json:"timeoutSeconds"`
	StaleSeconds              int               `json:"staleSeconds"`
	FleetModeConfigPath       string            `json:"fleetModeConfigPath,omitempty"`
	FleetModeStations         map[string]string `json:"fleetModeStations,omitempty"`
	PublicationPath           string            `json:"publicationPath,omitempty"`
	CurrentWorkerBindingsPath string            `json:"currentWorkerBindingsPath,omitempty"`
	HostPayloadBindingsPath   string            `json:"hostPayloadBindingsPath,omitempty"`
	ProbeExclusions           map[string]string `json:"probeExclusions,omitempty"`
}

func LoadConfig(path string) (Config, error) {
	cfg := Config{RefreshSeconds: 15, TimeoutSeconds: 5, StaleSeconds: 60}
	f, err := os.Open(path)
	if err != nil {
		return cfg, fmt.Errorf("fleet diagnostics configuration %s: %w", path, err)
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 64<<10))
	d.DisallowUnknownFields()
	if err = d.Decode(&cfg); err != nil {
		return cfg, err
	}
	var extra any
	if err = d.Decode(&extra); err != io.EOF {
		return cfg, fmt.Errorf("configuration must contain one JSON value")
	}
	if !filepath.IsAbs(cfg.InventoryPath) || cfg.RefreshSeconds < 1 || cfg.RefreshSeconds > 3600 || cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 30 || cfg.StaleSeconds < 1 || cfg.StaleSeconds > 86400 {
		return cfg, fmt.Errorf("absolute inventoryPath and bounded refreshSeconds (1..3600), timeoutSeconds (1..30), staleSeconds (1..86400) required")
	}
	if cfg.StationKnownHostsPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return cfg, err
		}
		cfg.StationKnownHostsPath = filepath.Join(home, ".ssh", "known_hosts")
	}
	if !validTrustPath(cfg.StationKnownHostsPath) {
		return cfg, fmt.Errorf("stationKnownHostsPath must be absolute without control characters or OpenSSH expansion tokens (%%, $)")
	}
	if cfg.FleetModeConfigPath != "" && !filepath.IsAbs(cfg.FleetModeConfigPath) {
		return cfg, fmt.Errorf("fleetModeConfigPath must be absolute")
	}
	if cfg.PublicationPath != "" && !filepath.IsAbs(cfg.PublicationPath) {
		return cfg, fmt.Errorf("publicationPath must be absolute")
	}
	if cfg.CurrentWorkerBindingsPath != "" && (!filepath.IsAbs(cfg.CurrentWorkerBindingsPath) || cfg.PublicationPath == "") {
		return cfg, fmt.Errorf("absolute currentWorkerBindingsPath requires publicationPath")
	}
	if cfg.HostPayloadBindingsPath != "" && !filepath.IsAbs(cfg.HostPayloadBindingsPath) {
		return cfg, fmt.Errorf("hostPayloadBindingsPath must be absolute")
	}
	return cfg, nil
}

// Main is an early read-only command: no overlay, runtime or broker is started.
// Terminal output refreshes automatically; redirected output is a finite JSONL
// stream of complete fleet frames. --watch also refreshes redirected output.
func Main(parent context.Context, args []string, stdout, stderr io.Writer, terminal bool) int {
	return mainWithModeCollector(parent, args, stdout, stderr, terminal, collectWithPayloadModeGuard)
}

type modeCycleCollector func(context.Context, []Station, Collector, func() time.Time, func(View) error, *publicationSource, *modeGuard, *payloadSource) error

func mainWithModeCollector(parent context.Context, args []string, stdout, stderr io.Writer, terminal bool, collectCycle modeCycleCollector) int {
	options, err := parseViewOptions(args, terminal)
	if err != nil {
		return cliError(stderr, err.Error())
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return cliError(stderr, err.Error())
	}
	cfg, err := LoadConfig(filepath.Join(dir, "devkit", "fleet-diagnostics.json"))
	if err != nil {
		return cliError(stderr, err.Error())
	}
	inventory, err := os.Open(cfg.InventoryPath)
	if err != nil {
		return cliError(stderr, "configured fleet inventory unavailable")
	}
	allStations, err := LoadInventory(inventory)
	inventory.Close()
	if err != nil {
		return cliError(stderr, err.Error())
	}
	stations, err := selectStations(allStations, options.stations)
	if err != nil {
		return cliError(stderr, err.Error())
	}
	bindings, err := loadStatusBindings(cfg.FleetModeConfigPath, cfg.FleetModeStations, allStations)
	if err != nil {
		return cliError(stderr, err.Error())
	}
	for name, reason := range cfg.ProbeExclusions {
		if !safeName(name) || !boundedText(reason) {
			return cliError(stderr, "probeExclusions requires known station names and bounded reasons")
		}
		if _, err := selectStations(allStations, []string{name}); err != nil {
			return cliError(stderr, err.Error())
		}
	}
	modeStatePath := ""
	if cfg.FleetModeConfigPath != "" {
		modeConfig, err := fleetmode.LoadConfig(cfg.FleetModeConfigPath)
		if err != nil {
			return cliError(stderr, err.Error())
		}
		if filepath.IsAbs(modeConfig.StatePath) {
			modeStatePath = modeConfig.StatePath
		}
	}
	ctx, cancel := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	encode := json.NewEncoder(stdout)
	var latest View
	var guard *modeGuard
	emit := func(view View) error {
		latest = view
		if options.format == "snapshot" || options.format == "table" {
			return nil
		}
		if options.format == "stream" {
			return encode.Encode(view)
		}
		return renderTerminal(stdout, view)
	}
	baseFetch := LinuxCollector(time.Duration(cfg.TimeoutSeconds)*time.Second, time.Duration(cfg.StaleSeconds)*time.Second, cfg.StationKnownHostsPath)
	for {
		guard = newModeGuard(bindings, windowsStatusReader(time.Duration(cfg.TimeoutSeconds)*time.Second), modeStatePath, cfg.ProbeExclusions)
		fetch := guard.collector(baseFetch)
		fetch = withWindowsResources(fetch, bindings, windowsResourcesReader(time.Duration(cfg.TimeoutSeconds)*time.Second, time.Duration(cfg.StaleSeconds)*time.Second), guard)
		var publicationInput *publicationSource
		if cfg.PublicationPath != "" {
			publicationInput = &publicationSource{staleAfter: time.Duration(cfg.StaleSeconds) * time.Second, read: func(ctx context.Context) (*publication, error) {
				readCtx, stop := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
				defer stop()
				return readPublication(readCtx, cfg.PublicationPath)
			}}
			if cfg.CurrentWorkerBindingsPath != "" {
				publicationInput = automaticGuardedPublicationSource(cfg, allStations, stations, guard)
			}
			publicationInput.nativeAllowed = guard.nativeAllowed
		}
		// Eight workers, one queued inventory, one cycle at a time. The cycle bound
		// includes queued stations and managed SSH termination grace.
		batches := (len(stations) + 7) / 8
		cycleSeconds := batches * (cfg.TimeoutSeconds + 2)
		if len(bindings) > 0 {
			cycleSeconds = batches*2*(cfg.TimeoutSeconds+2) + 4
		}
		// Resources run concurrently with mode/Linux but have their own minimum
		// read window. Include managed SSH settlement for every queued batch.
		for _, station := range stations {
			_, mapped := bindings[station.Name]
			_, excluded := cfg.ProbeExclusions[station.Name]
			if mapped && !excluded {
				resourceSeconds := batches*(int(windowsResourceTimeout(time.Duration(cfg.TimeoutSeconds)*time.Second)/time.Second)+2) + 2
				if cycleSeconds < resourceSeconds {
					cycleSeconds = resourceSeconds
				}
				break
			}
		}
		// At most eight pinned routes, four at a time, plus bounded file helpers.
		if cfg.CurrentWorkerBindingsPath != "" && cycleSeconds < 2*(cfg.TimeoutSeconds+2)+2*(int(nativeReaderTimeout(time.Duration(cfg.TimeoutSeconds)*time.Second)/time.Second)+2)+6 {
			cycleSeconds = 2*(cfg.TimeoutSeconds+2) + 2*(int(nativeReaderTimeout(time.Duration(cfg.TimeoutSeconds)*time.Second)/time.Second)+2) + 6
		}
		if cfg.CurrentWorkerBindingsPath != "" && len(bindings) > 0 {
			cycleSeconds += cfg.TimeoutSeconds + 4
		}
		payloadInput := newPayloadSource(cfg, allStations, stations, guard)
		if payloadInput != nil {
			// Pin I/O and Windows policy precede the two queued batches of fixed10s
			// host reads; every managed process retains its termination grace.
			payloadSeconds := 2*(cfg.TimeoutSeconds+4) + 2*(int(payloadReadTimeout/time.Second)+4) + 4
			if cycleSeconds < payloadSeconds {
				cycleSeconds = payloadSeconds
			}
		}
		cycle, stop := context.WithTimeout(ctx, time.Duration(cycleSeconds)*time.Second)
		err := collectCycle(cycle, stations, fetch, time.Now, emit, publicationInput, guard, payloadInput)
		stop()
		if options.format == "snapshot" {
			if writeErr := encode.Encode(latest); writeErr != nil {
				return cliError(stderr, writeErr.Error())
			}
		} else if options.format == "table" {
			if writeErr := renderHealthTable(stdout, latest); writeErr != nil {
				return cliError(stderr, writeErr.Error())
			}
		}
		// Cleanup failure takes precedence even when joined with the cycle's
		// normal cancellation/deadline. Watch must never start another cycle.
		if errors.Is(err, errPublicationCleanup) || (err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled)) {
			return cliError(stderr, err.Error())
		}
		if !options.watch || ctx.Err() != nil {
			return 0
		}
		timer := time.NewTimer(time.Duration(cfg.RefreshSeconds) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
}

func renderTerminal(stdout io.Writer, view View) error {
	if _, err := fmt.Fprintf(stdout, "\x1b[H\x1b[2JFleet sampled view %s (complete=%t)\n", view.RefreshedAt.Format(time.RFC3339), view.Complete); err != nil {
		return err
	}
	for _, r := range view.Stations {
		if _, err := fmt.Fprintf(stdout, "%s  host=%s  WSL=%s\n  configured SSH=%s/%s endpoint=%q host-key-alias=%q  memory=%s  disk=%s\n  availability=%s; Beads=%s; turn=%s\n", r.Name, observationLabel(r.HostObservation), observationLabel(r.WSLObservation), r.ConfiguredSSH.String(), r.ConfiguredSSH.Outcome, r.ConfiguredSSH.Endpoint, r.ConfiguredSSH.HostKeyAlias, r.Memory.String(), r.Disk.String(), publicationSummary(r.Availability), publicationSummary(r.Assignments), publicationSummary(r.Activity)); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(stdout, "  profile decisions=%s; source=%s; pools=%s\n", resourceProfileSummary(r.ResourceProfiles), resourceProfileSourceSummary(r.ResourceProfiles), resourceProfilePoolsSummary(r.ResourceProfiles)); err != nil {
			return err
		}
		if r.PayloadMemory.Source != "" {
			ram, afk, swap, oom, psi := payloadHealthSummaries(r.PayloadMemory)
			if _, err := fmt.Fprintf(stdout, "  payload RAM=%s; anon/file/kernel=%s; swap=%s; OOM counts=%s; PSI avg10=%s\n", ram, afk, swap, oom, psi); err != nil {
				return err
			}
		}
		if r.Memory.Value != nil {
			if _, err := fmt.Fprintf(stdout, "  memory: %+v\n", r.Memory.Value); err != nil {
				return err
			}
		}
		if r.Disk.Value != nil {
			if _, err := fmt.Fprintf(stdout, "  disk: %+v\n", r.Disk.Value); err != nil {
				return err
			}
		}
		if r.ConfiguredSSH.Detail != "" {
			if _, err := fmt.Fprintf(stdout, "  %s\n", r.ConfiguredSSH.Detail); err != nil {
				return err
			}
		}
	}
	_, err := fmt.Fprintln(stdout, "Host/WSL unknown unless independently observed. Configured SSH failure does not mean host or WSL is off. Availability/Beads/turn remain unknown without maintained adapters. Ctrl-C exits.")
	return err
}

func observationLabel(reading Reading) string {
	if value, ok := reading.Value.(string); ok {
		return reading.String() + " (" + value + ")"
	}
	return reading.String()
}

func cliError(w io.Writer, message string) int { fmt.Fprintln(w, message); return 2 }
