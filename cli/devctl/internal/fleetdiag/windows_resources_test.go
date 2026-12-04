package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

func windowsFact[T any](at string, value T) fleetmode.ResourceFact[T] {
	return fleetmode.ResourceFact[T]{State: "current", Source: "fixed fixture counter", ObservedAt: at, Value: &value}
}

func TestWindowsResourcePartialFactsKeepZerosAndScopes(t *testing.T) {
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	station := statusFixtureStation()
	resources := fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: windowsFact(at, uint64(0)), CommitLimitBytes: windowsFact(at, uint64(1000)), CommittedBytes: windowsFact(at, uint64(600)), CommitHeadroomBytes: windowsFact(at, uint64(400)), AutomaticManagedPagefile: fleetmode.ResourceFact[bool]{State: "unknown", Source: "denied query"}, FuturePagefileGrowthBytes: windowsFact(at, uint64(999999999))}
	resources.BackingVolumes = []fleetmode.BackingVolume{{Kind: "malformed", BindingSource: "unverified"}}
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &resources}
	data, _ := json.Marshal(wire)
	reading := parseWindowsResources(string(data), station, now, time.Minute)
	value, ok := reading.Value.(fleetmode.WindowsResources)
	if !ok || value.PhysicalAvailableBytes.Value == nil || *value.PhysicalAvailableBytes.Value != 0 || value.CommitHeadroomBytes.Value == nil || *value.CommitHeadroomBytes.Value != 400 || value.AutomaticManagedPagefile.Value != nil || value.FuturePagefileGrowthBytes.Value != nil || value.BackingVolumes[0].AvailableToCallerBytes.Value != nil {
		t.Fatalf("Windows partial/zero facts conflated: %+v", reading)
	}
	resources.CommitHeadroomBytes = windowsFact(at, uint64(500))
	resources.PhysicalAvailableBytes = windowsFact(now.Add(-2*time.Minute).Format(time.RFC3339Nano), uint64(0))
	wire.Resources = &resources
	data, _ = json.Marshal(wire)
	reading = parseWindowsResources(string(data), station, now, time.Minute)
	value = reading.Value.(fleetmode.WindowsResources)
	if value.CommitHeadroomBytes.Value != nil || value.PhysicalAvailableBytes.State != "stale" || value.CommittedBytes.Value == nil {
		t.Fatal("invalid difference or stale source escaped field-scoped validation")
	}
	resources.CleanupFailed = true
	wire.Resources = &resources
	wire.Error = "typed cleanup failure"
	data, _ = json.Marshal(wire)
	if read := parseWindowsResourceResult(string(data), 1, station, now, time.Minute); read.Outcome != "cleanup_failed" || read.Value == nil {
		t.Fatal("typed cleanup outcome lost partial counters")
	}
	wire.Hostname = "wrong-host"
	data, _ = json.Marshal(wire)
	if parseWindowsResources(string(data), station, now, time.Minute).Value != nil {
		t.Fatal("unbound Windows resource result accepted")
	}
}

func TestOptionalResourceCleanupIsFatalButKeepsModeFacts(t *testing.T) {
	station := statusFixtureStation()
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","restartInhibited":false,"wslOff":false}`, 0, station, time.Now())
	}, "", nil)
	fetch := withWindowsResources(guard.collector(func(context.Context, Station) Row { return emptyRow("drtalos") }), map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) Reading {
		return Reading{State: "unknown", Outcome: "cleanup_failed"}
	}, guard)
	var final View
	err := collectWithModeGuard(context.Background(), []Station{{Name: "drtalos"}}, fetch, time.Now, func(view View) error { final = view; return nil }, nil, guard)
	if err == nil || final.Complete || final.Stations[0].HostObservation.Value != "responding" || final.Stations[0].WSLObservation.Value != "present" {
		t.Fatalf("cleanup lost or erased independent mode: %v %+v", err, final)
	}
}

func TestOptionalResourcesDoNotGateGuestOrEraseMode(t *testing.T) {
	station := statusFixtureStation()
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","modeRecorded":false,"restartInhibited":false,"wslOff":false}`, 0, station, time.Now())
	}, "", nil)
	guestStarted := make(chan struct{})
	releaseResource := make(chan struct{})
	base := guard.collector(func(context.Context, Station) Row { close(guestStarted); return emptyRow("drtalos") })
	fetch := withWindowsResources(base, map[string]fleetmode.Station{"drtalos": station}, func(ctx context.Context, _ fleetmode.Station) Reading {
		select {
		case <-releaseResource:
		case <-ctx.Done():
		}
		return Unknown("optional query denied or timed out")
	}, guard)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan Row, 1)
	go func() { done <- fetch(ctx, Station{Name: "drtalos"}) }()
	select {
	case <-guestStarted:
	case <-ctx.Done():
		t.Fatal("optional resource query became a guest precondition")
	}
	close(releaseResource)
	row := <-done
	if row.ModeIntent.Value != "compute" || row.HostObservation.Value != "responding" || row.WSLObservation.Value != "present" || row.RestartInhibition.Value != false || row.WindowsResources.State != "unknown" {
		t.Fatalf("optional error erased verified mode: %+v", row)
	}
}

func TestVRResourceReadIsWindowsOnlyAndOwnerExclusionSkipsIt(t *testing.T) {
	station := statusFixtureStation()
	reads := 0
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"vr","modeRecorded":true,"restartInhibited":true,"wslOff":true}`, 0, station, time.Now())
	}, "", nil)
	base := guard.collector(func(context.Context, Station) Row { t.Error("VR invoked Linux"); return emptyRow("drtalos") })
	read := func(context.Context, fleetmode.Station) Reading { reads++; return Unknown("Windows-only fixture") }
	row := withWindowsResources(base, map[string]fleetmode.Station{"drtalos": station}, read, guard)(context.Background(), Station{Name: "drtalos"})
	if reads != 1 || row.ConfiguredSSH.Outcome != "not_probed" || row.WSLObservation.Value != "off" {
		t.Fatal("VR resource read touched guest or lost mode")
	}
	guard = newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		t.Error("excluded Windows read")
		return statusObservation{}
	}, "", map[string]string{"drtalos": "owner exclusion"})
	withWindowsResources(guard.collector(func(context.Context, Station) Row { t.Error("excluded Linux read"); return Row{} }), map[string]fleetmode.Station{"drtalos": station}, read, guard)(context.Background(), Station{Name: "drtalos"})
	if reads != 1 {
		t.Fatal("owner exclusion invoked optional resources")
	}
}

func TestWindowsResourceFactsAgeOnEveryCollectedFrame(t *testing.T) {
	at := time.Now().UTC()
	current := at
	station := statusFixtureStation()
	resources := fleetmode.WindowsResources{
		SchemaVersion:            1,
		PhysicalAvailableBytes:   windowsFact(at.Add(-50*time.Second).Format(time.RFC3339Nano), uint64(12)),
		AutomaticManagedPagefile: windowsFact(at.Format(time.RFC3339Nano), false),
		BackingVolumes:           []fleetmode.BackingVolume{{Kind: "pagefile", BindingSource: "fixture", AvailableToCallerBytes: windowsFact(at.Add(-50*time.Second).Format(time.RFC3339Nano), uint64(3))}},
	}
	data, _ := json.Marshal(fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &resources})
	reading := parseWindowsResources(string(data), station, at, time.Minute)
	release := make(chan struct{})
	var first, final View
	err := Collect(context.Background(), []Station{{Name: "fast"}, {Name: "slow"}}, func(_ context.Context, s Station) Row {
		row := emptyRow(s.Name)
		if s.Name == "fast" {
			row.WindowsResources = reading
		} else {
			<-release
		}
		return row
	}, func() time.Time { return current }, func(view View) error {
		if view.Stations[0].WindowsResources.Value != nil && first.Stations == nil {
			first = view
			current = at.Add(20 * time.Second)
			close(release)
		}
		if view.Complete {
			final = view
		}
		return nil
	})
	if err != nil || !final.Complete {
		t.Fatalf("collector did not settle: %v", err)
	}
	old := first.Stations[0].WindowsResources.Value.(fleetmode.WindowsResources)
	got := final.Stations[0].WindowsResources.Value.(fleetmode.WindowsResources)
	if old.PhysicalAvailableBytes.State != "current" || old.BackingVolumes[0].AvailableToCallerBytes.State != "current" {
		t.Fatal("later aging mutated an emitted snapshot")
	}
	if got.PhysicalAvailableBytes.State != "stale" || got.BackingVolumes[0].AvailableToCallerBytes.State != "stale" || got.AutomaticManagedPagefile.State != "current" {
		t.Fatal("final frame did not age independent source times")
	}
	if got.PhysicalAvailableBytes.ObservedAt != resources.PhysicalAvailableBytes.ObservedAt || got.AutomaticManagedPagefile.ObservedAt != resources.AutomaticManagedPagefile.ObservedAt {
		t.Fatal("rendering retimed source evidence")
	}
}

func TestLowTimeoutCLIRetainsLateResourceCleanupAndFacts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	configDir := filepath.Join(dir, "devkit")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(path string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	inventory := filepath.Join(dir, "inventory.json")
	if err := os.WriteFile(inventory, []byte("{\"version\":1,\"stations\":[{\"name\":\"drtalos\"}]}"), 0600); err != nil {
		t.Fatal(err)
	}
	modePath := filepath.Join(dir, "mode.json")
	modeConfig := fleetmode.Config{SchemaVersion: 1}
	for i, name := range []string{"Derp", "Talos", "Lich", "Queen"} {
		station := statusFixtureStation()
		station.Name = name
		station.Host = "192.0.2." + string(rune('1'+i))
		station.ExpectedHostname = "WINDOWS-" + name
		modeConfig.Stations = append(modeConfig.Stations, station)
	}
	write(modePath, modeConfig)
	write(filepath.Join(configDir, "fleet-diagnostics.json"), Config{InventoryPath: inventory, TimeoutSeconds: 1, RefreshSeconds: 1, StaleSeconds: 60, FleetModeConfigPath: modePath, FleetModeStations: map[string]string{"drtalos": "Talos"}})
	calls := 0
	cycle := func(ctx context.Context, stations []Station, _ Collector, now func() time.Time, emit func(View) error, _ *publicationSource, guard *modeGuard) error {
		calls++
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) < 13*time.Second {
			t.Fatal("cycle omitted resource minimum and settlement window")
		}
		station := guard.bindings["drtalos"]
		guard.read = func(context.Context, fleetmode.Station) statusObservation {
			return parseWindowsStatus("{\"name\":\"Talos\",\"hostname\":\"WINDOWS-Talos\",\"mode\":\"vr\",\"modeRecorded\":true,\"restartInhibited\":true,\"wslOff\":true}", 0, station, time.Now())
		}
		base := guard.collector(func(context.Context, Station) Row { t.Error("VR fixture invoked Linux"); return Row{} })
		read := func(ctx context.Context, _ fleetmode.Station) Reading {
			select {
			case <-time.After(10100 * time.Millisecond):
			case <-ctx.Done():
				return Unknown("resource canceled before late cleanup result")
			}
			at := time.Now().UTC().Format(time.RFC3339Nano)
			return Reading{State: "current", Outcome: "cleanup_failed", Value: fleetmode.WindowsResources{SchemaVersion: 1, CleanupFailed: true, PhysicalAvailableBytes: windowsFact(at, uint64(42))}}
		}
		return collectWithModeGuard(ctx, stations, withWindowsResources(base, guard.bindings, read, guard), now, emit, nil, guard)
	}
	var stdout, stderr bytes.Buffer
	code := mainWithModeCollector(context.Background(), []string{"--snapshot"}, &stdout, &stderr, false, cycle)
	var final View
	if err := json.Unmarshal(stdout.Bytes(), &final); err != nil {
		t.Fatal(err)
	}
	if code != 2 || calls != 1 || final.Complete || final.Stations[0].WindowsResources.Outcome != "cleanup_failed" {
		t.Fatalf("late cleanup lost: code%d calls%d final%+v stderr%s", code, calls, final, stderr.String())
	}
	resources, ok := final.Stations[0].WindowsResources.Value.(map[string]any)
	if !ok || resources["physicalAvailableBytes"].(map[string]any)["value"] != float64(42) {
		t.Fatal("late verified partial facts were discarded")
	}
}
