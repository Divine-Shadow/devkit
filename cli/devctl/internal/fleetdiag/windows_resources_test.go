package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
	cycle := func(ctx context.Context, stations []Station, _ Collector, now func() time.Time, emit func(View) error, _ *publicationSource, guard *modeGuard, _ *payloadSource) error {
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

func TestNativeVolumeDiagnosticKeepsPartialFactsAndNumericCause(t *testing.T) {
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	station := statusFixtureStation()
	nativeCode := uint32(5)
	exit := 1
	diagnostic := &fleetmode.ResourceDiagnostic{Stage: "file_open", Phase: "open_retained_file", API: "CreateFileW", NativeError: &nativeCode, HelperOutcome: "exit_failed", HelperExitCode: &exit, CleanupOutcome: "settled"}
	current := windowsFact(at, uint64(100))
	resources := fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: windowsFact(at, uint64(42)), PagefileUsage: windowsFact(at, []fleetmode.PagefileUsage{}), BackingVolumes: []fleetmode.BackingVolume{{Kind: "pagefile", ConfiguredPath: "C:\\pagefile.sys", BindingSource: "Win32_PageFileUsage.Name", Diagnostic: diagnostic, AvailableToCallerBytes: current, TotalFreeBytes: current, TotalBytesForCaller: current}, {Kind: "pagefile", BindingSource: "independent volume", AvailableToCallerBytes: current, TotalFreeBytes: current, TotalBytesForCaller: current}}}
	parse := func() fleetmode.WindowsResources {
		data, _ := json.Marshal(fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &resources})
		reading := parseWindowsResourceResult(string(data), 0, station, now, time.Minute)
		value, ok := reading.Value.(fleetmode.WindowsResources)
		if !ok {
			t.Fatalf("partial result rejected: %+v", reading)
		}
		return value
	}
	got := parse()
	for _, fact := range []fleetmode.ResourceFact[uint64]{got.BackingVolumes[0].AvailableToCallerBytes, got.BackingVolumes[0].TotalFreeBytes, got.BackingVolumes[0].TotalBytesForCaller} {
		if fact.State != "unknown" || fact.Value != nil {
			t.Fatal("failed volume retained capacity")
		}
	}
	if got.BackingVolumes[1].TotalFreeBytes.State != "current" || got.PagefileUsage.State != "current" {
		t.Fatal("failure erased independent volume or pagefile fact")
	}
	d := got.BackingVolumes[0].Diagnostic
	if got.PhysicalAvailableBytes.State != "current" || got.BackingVolumes[0].TotalFreeBytes.Value != nil || d == nil || d.Stage != "file_open" || *d.NativeError != 5 || d.HelperOutcome != "exit_failed" || *d.HelperExitCode != 1 {
		t.Fatal("volume cause erased independent physical fact or created backing capacity")
	}
	diagnostic.Stage = "raw failure C:\\private"
	got = parse()
	if got.BackingVolumes[0].Diagnostic.Stage != "unverified_diagnostic" || got.BackingVolumes[0].Diagnostic.NativeError != nil || got.PhysicalAvailableBytes.State != "current" {
		t.Fatal("unsafe diagnostic leaked or erased valid unrelated data")
	}
}

func TestMalformedVolumeDiagnosticPreservesStrictIndependentFacts(t *testing.T) {
	now := time.Now().UTC()
	station := statusFixtureStation()
	current := windowsFact(now.Format(time.RFC3339Nano), uint64(42))
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, BackingVolumes: []fleetmode.BackingVolume{{Kind: "pagefile", BindingSource: "verified path", TotalFreeBytes: current}}}}
	data, _ := json.Marshal(wire)
	var envelope map[string]json.RawMessage
	json.Unmarshal(data, &envelope)
	var resources map[string]json.RawMessage
	json.Unmarshal(envelope["resources"], &resources)
	var volumes []map[string]json.RawMessage
	json.Unmarshal(resources["backingVolumes"], &volumes)
	for _, malformed := range []string{`"wrong type"`, `{"stage":3}`, `{"stage":"file_open","unknownMember":true}`, `{"stage":"file_open","nativeError":"five"}`} {
		t.Run(malformed, func(t *testing.T) {
			volumes[0]["diagnostic"] = json.RawMessage(malformed)
			resources["backingVolumes"], _ = json.Marshal(volumes)
			envelope["resources"], _ = json.Marshal(resources)
			encoded, _ := json.Marshal(envelope)
			got := parseWindowsResources(string(encoded), station, now, time.Minute)
			value, ok := got.Value.(fleetmode.WindowsResources)
			if !ok || value.PhysicalAvailableBytes.State != "current" || value.BackingVolumes[0].Diagnostic.Stage != "unverified_diagnostic" || value.BackingVolumes[0].TotalFreeBytes.Value != nil {
				t.Fatalf("optional diagnostic erased unrelated facts or retained failed capacity: %+v", got)
			}
		})
	}
	for _, scope := range []string{"station", "resources", "volume"} {
		t.Run("strict_"+scope, func(t *testing.T) {
			var object map[string]any
			json.Unmarshal(data, &object)
			switch scope {
			case "station":
				object["unknownMember"] = true
			case "resources":
				object["resources"].(map[string]any)["unknownMember"] = true
			case "volume":
				object["resources"].(map[string]any)["backingVolumes"].([]any)[0].(map[string]any)["unknownMember"] = true
			}
			encoded, _ := json.Marshal(object)
			if got := parseWindowsResources(string(encoded), station, now, time.Minute); got.Value != nil {
				t.Fatalf("strict envelope widened: %+v", got)
			}
		})
	}
	for _, malformed := range []string{`null`, `{"resources":null}`, `{"resources":{"backingVolumes":[null]}}`} {
		if got := parseWindowsResources(malformed, station, now, time.Minute); got.Value != nil {
			t.Fatalf("invalid envelope accepted: %+v", got)
		}
	}
}

func TestCaseFoldedVolumeDiagnosticsAreIndependentAndConservative(t *testing.T) {
	now := time.Now().UTC()
	station := statusFixtureStation()
	current := windowsFact(now.Format(time.RFC3339Nano), uint64(42))
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, BackingVolumes: []fleetmode.BackingVolume{{Kind: "pagefile", BindingSource: "verified path", AvailableToCallerBytes: current, TotalFreeBytes: current, TotalBytesForCaller: current}}}}
	data, _ := json.Marshal(wire)
	for _, test := range []struct{ name, fields, stage string }{
		{"valid", `"Diagnostic":{"stage":"file_open"}`, "file_open"},
		{"malformed", `"DIAGNOSTIC":{"stage":3}`, "unverified_diagnostic"},
		{"unknown", `"dIaGnOsTiC":{"stage":"file_open","extra":true}`, "unverified_diagnostic"},
		{"collision", `"diagnostic":null,"Diagnostic":{"stage":"file_open"}`, "unverified_diagnostic"},
		{"reverse_collision", `"Diagnostic":{"stage":"file_open"},"diagnostic":null`, "unverified_diagnostic"},
		{"identical_collision", `"diagnostic":{"stage":"file_open"},"diagnostic":null`, "unverified_diagnostic"},
		{"reverse_identical_collision", `"diagnostic":null,"diagnostic":{"stage":"file_open"}`, "unverified_diagnostic"},
	} {
		for _, parentVariant := range []bool{false, true} {
			t.Run(test.name, func(t *testing.T) {
				// Insert raw keys to preserve both distinct spellings and their order.
				input := strings.Replace(string(data), `"backingVolumes":[{`, `"backingVolumes":[{`+test.fields+`,`, 1)
				if parentVariant {
					input = strings.Replace(input, `"resources":`, `"ReSoUrCeS":`, 1)
					input = strings.Replace(input, `"backingVolumes":`, `"BackingVolumes":`, 1)
				}
				got := parseWindowsResources(input, station, now, time.Minute)
				value, ok := got.Value.(fleetmode.WindowsResources)
				if !ok || value.PhysicalAvailableBytes.State != "current" {
					t.Fatalf("lost independent facts: %+v", got)
				}
				volume := value.BackingVolumes[0]
				if volume.Diagnostic == nil || volume.Diagnostic.Stage != test.stage {
					t.Fatalf("diagnostic bypass: %+v", volume)
				}
				for _, fact := range []fleetmode.ResourceFact[uint64]{volume.AvailableToCallerBytes, volume.TotalFreeBytes, volume.TotalBytesForCaller} {
					if fact.Value != nil || fact.State != "unknown" {
						t.Fatal("case variant retained failed capacity")
					}
				}
			})
		}
	}
}

func TestPagefileOSVolumeScopeAndSourceTimeStayIndependent(t *testing.T) {
	now := time.Now().UTC()
	station := statusFixtureStation()
	current := windowsFact(now.Format(time.RFC3339Nano), uint64(42))
	volume := fleetmode.BackingVolume{Kind: "pagefile", IdentityScope: "cim_path_os_volume", BindingObservedAt: now.Add(-50 * time.Second).Format(time.RFC3339Nano), ConfiguredPath: `C:\pagefile.sys`, BindingSource: "Win32_PageFileUsage.Name", VolumePath: `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`, AvailableToCallerBytes: current, TotalFreeBytes: current, TotalBytesForCaller: current}
	parse := func(v fleetmode.BackingVolume) Reading {
		usage := windowsFact(volume.BindingObservedAt, []fleetmode.PagefileUsage{{Name: volume.ConfiguredPath}})
		usage.Source = "Win32_PageFileUsage (reported MB)"
		wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, PagefileUsage: usage, BackingVolumes: []fleetmode.BackingVolume{v}}}
		data, _ := json.Marshal(wire)
		return parseWindowsResources(string(data), station, now, time.Minute)
	}
	reading := parse(volume)
	initial := reading.Value.(fleetmode.WindowsResources)
	if initial.BackingVolumes[0].TotalFreeBytes.State != "current" {
		t.Fatal("valid OS-volume association rejected")
	}
	aged := ageWindowsResourceReading(reading, now.Add(11*time.Second)).Value.(fleetmode.WindowsResources)
	if aged.BackingVolumes[0].TotalFreeBytes.State != "stale" || aged.PhysicalAvailableBytes.State != "current" {
		t.Fatal("old CIM association refreshed by newer counters or erased independent memory")
	}
	for _, change := range []string{"unknown_scope", "missing_source_time", "wrong_kind", "wrong_source", "wrong_guid", "future_source", "wrong_retained_scope"} {
		t.Run(change, func(t *testing.T) {
			v := volume
			switch change {
			case "unknown_scope":
				v.IdentityScope = "pagefile_file_identity"
			case "wrong_retained_scope":
				v.IdentityScope = "retained_file"
			case "missing_source_time":
				v.BindingObservedAt = ""
			case "wrong_kind":
				v.Kind = "configured_wsl_vhd"
			case "wrong_source":
				v.BindingSource = "unverified path"
			case "wrong_guid":
				v.VolumePath = `C:\`
			case "future_source":
				v.BindingObservedAt = now.Add(time.Hour).Format(time.RFC3339Nano)
			}
			got := parse(v).Value.(fleetmode.WindowsResources)
			if got.BackingVolumes[0].TotalFreeBytes.Value != nil || got.PhysicalAvailableBytes.State != "current" {
				t.Fatal("invalid scope admitted capacity or erased memory")
			}
		})
	}
}

func TestPagefileVolumeRequiresSameEnvelopeRuntimeAssociation(t *testing.T) {
	now := time.Now().UTC()
	station := statusFixtureStation()
	at := now.Format(time.RFC3339Nano)
	current := windowsFact(at, uint64(42))
	for _, change := range []string{"missing", "duplicate", "wrong_path", "wrong_time", "wrong_source", "malformed_name", "later_than_counters", "relative", "unc", "alternate_stream", "dot_component", "name_alias"} {
		t.Run(change, func(t *testing.T) {
			v := fleetmode.BackingVolume{Kind: "pagefile", IdentityScope: "cim_path_os_volume", BindingObservedAt: at, ConfiguredPath: `C:\pagefile.sys`, BindingSource: "Win32_PageFileUsage.Name", VolumePath: `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`, AvailableToCallerBytes: current, TotalFreeBytes: current, TotalBytesForCaller: current}
			usage := windowsFact(at, []fleetmode.PagefileUsage{{Name: v.ConfiguredPath}})
			usage.Source = "Win32_PageFileUsage (reported MB)"
			switch change {
			case "missing":
				usage.Value = nil
			case "duplicate":
				*usage.Value = append(*usage.Value, fleetmode.PagefileUsage{Name: `c:\PAGEFILE.sys`})
			case "wrong_path":
				(*usage.Value)[0].Name = `D:\pagefile.sys`
			case "wrong_time":
				usage.ObservedAt = now.Add(-time.Second).Format(time.RFC3339Nano)
			case "wrong_source":
				usage.Source = "asserted path"
			case "malformed_name":
				(*usage.Value)[0].Name = "\n"
			case "later_than_counters":
				usage.ObservedAt = now.Add(time.Second).Format(time.RFC3339Nano)
				v.BindingObservedAt = usage.ObservedAt
			case "relative":
				v.ConfiguredPath = `pagefile.sys`
			case "unc":
				v.ConfiguredPath = `\\host\share\pagefile.sys`
			case "alternate_stream":
				v.ConfiguredPath = `C:\pagefile.sys:stream`
			case "dot_component":
				v.ConfiguredPath = `C:\dir\..\pagefile.sys`
			case "name_alias":
				v.ConfiguredPath = `C:\pagefile.sys.`
			}
			if change == "relative" || change == "unc" || change == "alternate_stream" || change == "dot_component" || change == "name_alias" {
				(*usage.Value)[0].Name = v.ConfiguredPath
			}
			independent := fleetmode.BackingVolume{Kind: "configured_wsl_vhd", BindingSource: "existing retained file", TotalFreeBytes: current}
			wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, PagefileUsage: usage, BackingVolumes: []fleetmode.BackingVolume{v, independent}}}
			data, _ := json.Marshal(wire)
			got := parseWindowsResources(string(data), station, now, time.Minute).Value.(fleetmode.WindowsResources)
			if got.BackingVolumes[0].TotalFreeBytes.Value != nil || got.PhysicalAvailableBytes.State != "current" || got.BackingVolumes[1].TotalFreeBytes.State != "current" {
				t.Fatal("bad association admitted counters or erased independent facts")
			}
		})
	}
}

func TestOptionalVolumeIdentityMetadataDoesNotFallBackOnAmbiguity(t *testing.T) {
	now := time.Now().UTC()
	station := statusFixtureStation()
	current := windowsFact(now.Format(time.RFC3339Nano), uint64(42))
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, BackingVolumes: []fleetmode.BackingVolume{{Kind: "pagefile", BindingSource: "legacy retained file", TotalFreeBytes: current}, {Kind: "configured_wsl_vhd", BindingSource: "independent retained file", TotalFreeBytes: current}}}}
	data, _ := json.Marshal(wire)
	for _, test := range []struct {
		name, fields string
		valid        bool
	}{
		{"legacy_absent", ``, true},
		{"legacy_single_empty", `"identityScope":"",`, true},
		{"legacy_single_empty_time", `"bindingObservedAt":"",`, true},
		{"scope_same_key", `"identityScope":"cim_path_os_volume","identityScope":"",`, false},
		{"scope_reverse", `"identityScope":"","identityScope":"cim_path_os_volume",`, false},
		{"scope_case_alias", `"IdentityScope":"cim_path_os_volume","identityScope":"",`, false},
		{"time_same_key", `"bindingObservedAt":"2026-12-04T00:00:00Z","bindingObservedAt":"",`, false},
		{"time_reverse", `"bindingObservedAt":"","bindingObservedAt":"2026-12-04T00:00:00Z",`, false},
		{"time_case_alias", `"BindingObservedAt":"2026-12-04T00:00:00Z","bindingObservedAt":"",`, false},
		{"scope_number", `"identityScope":3,`, false},
		{"scope_null", `"identityScope":null,`, false},
		{"time_object", `"bindingObservedAt":{},`, false},
		{"time_null", `"bindingObservedAt":null,`, false},
	} {
		for _, parentCase := range []bool{false, true} {
			t.Run(test.name, func(t *testing.T) {
				input := strings.Replace(string(data), `"backingVolumes":[{`, `"backingVolumes":[{`+test.fields, 1)
				if parentCase {
					input = strings.Replace(input, `"resources":`, `"Resources":`, 1)
					input = strings.Replace(input, `"backingVolumes":`, `"BackingVolumes":`, 1)
				}
				reading := parseWindowsResources(input, station, now, time.Minute)
				got, ok := reading.Value.(fleetmode.WindowsResources)
				if !ok || got.PhysicalAvailableBytes.State != "current" || got.BackingVolumes[1].TotalFreeBytes.State != "current" {
					t.Fatalf("identity field discarded independent facts: %+v", reading)
				}
				if (got.BackingVolumes[0].TotalFreeBytes.Value != nil) != test.valid {
					t.Fatal("ambiguous identity metadata fell back to legacy capacity")
				}
			})
		}
	}
}

func TestDuplicateRuntimeUsageCannotMergeAssociationEvidence(t *testing.T) {
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	station := statusFixtureStation()
	current := windowsFact(at, uint64(42))
	usage := windowsFact(at, []fleetmode.PagefileUsage{{Name: `D:\unrelated.sys`}})
	usage.Source = "Win32_PageFileUsage (reported MB)"
	volume := fleetmode.BackingVolume{Kind: "pagefile", IdentityScope: "cim_path_os_volume", BindingObservedAt: at, ConfiguredPath: `C:\pagefile.sys`, BindingSource: "Win32_PageFileUsage.Name", VolumePath: `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`, TotalFreeBytes: current}
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, PagefileUsage: usage, BackingVolumes: []fleetmode.BackingVolume{volume, {Kind: "configured_wsl_vhd", BindingSource: "independent retained VHD", TotalFreeBytes: current}, {Kind: "pagefile", BindingSource: "legacy retained pagefile", TotalFreeBytes: current}}}}
	data, _ := json.Marshal(wire)
	full, _ := json.Marshal(usage)
	sparse := `{"value":[{"name":"C:\\pagefile.sys","allocatedMB":null,"currentUsageMB":null,"peakUsageMB":null}]}`
	matching := usage
	matching.Value = &[]fleetmode.PagefileUsage{{Name: `C:\pagefile.sys`}}
	single, _ := json.Marshal(matching)
	baseField := `"pagefileUsage":` + string(full)
	parts := strings.TrimSuffix(string(full), "}") + `,"Value":[{"name":"C:\\pagefile.sys"}]}`
	for _, test := range []struct {
		name, replacement string
		ambiguous         bool
		admitted          bool
	}{
		{"canonical_sparse", baseField + `,"pagefileUsage":` + sparse, true, false},
		{"canonical_reverse", `"pagefileUsage":` + sparse + `,` + baseField, true, false},
		{"alias_sparse", baseField + `,"PagefileUsage":` + sparse, true, false},
		{"alias_reverse", `"PagefileUsage":` + sparse + `,` + baseField, true, false},
		{"duplicate_fact_value", `"pagefileUsage":` + parts, true, false},
		{"single_coherent", `"pagefileUsage":` + string(single), false, true},
		{"single_unrelated", baseField, false, false},
		{"null_legacy", `"pagefileUsage":null`, false, false},
	} {
		for _, ancestorCase := range []bool{false, true} {
			t.Run(test.name, func(t *testing.T) {
				input := strings.Replace(string(data), baseField, test.replacement, 1)
				if ancestorCase {
					input = strings.Replace(input, `"resources":`, `"Resources":`, 1)
				}
				reading := parseWindowsResources(input, station, now, time.Minute)
				got, ok := reading.Value.(fleetmode.WindowsResources)
				if !ok || got.PhysicalAvailableBytes.State != "current" || got.BackingVolumes[1].TotalFreeBytes.State != "current" || got.BackingVolumes[2].TotalFreeBytes.State != "current" {
					t.Fatalf("duplicate usage discarded independent observations: %+v", reading)
				}
				if test.ambiguous && (got.PagefileUsage.State != "unknown" || got.PagefileUsage.Value != nil) {
					t.Fatal("duplicate usage became a merged current fact")
				}
				if (got.BackingVolumes[0].TotalFreeBytes.Value != nil) != test.admitted {
					t.Fatal("incoherent usage admitted OS-volume association")
				}
			})
		}
	}
}

func TestRuntimePagefileRowsCannotMergeNameAliases(t *testing.T) {
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	station := statusFixtureStation()
	current := windowsFact(at, uint64(42))
	usage := windowsFact(at, []fleetmode.PagefileUsage{{Name: `C:\pagefile.sys`}})
	usage.Source = "Win32_PageFileUsage (reported MB)"
	volume := fleetmode.BackingVolume{Kind: "pagefile", IdentityScope: "cim_path_os_volume", BindingObservedAt: at, ConfiguredPath: `C:\pagefile.sys`, BindingSource: "Win32_PageFileUsage.Name", VolumePath: `\\?\Volume{01234567-89ab-cdef-0123-456789abcdef}\`, TotalFreeBytes: current}
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current, PagefileUsage: usage, BackingVolumes: []fleetmode.BackingVolume{volume, {Kind: "configured_wsl_vhd", BindingSource: "independent retained file", TotalFreeBytes: current}}}}
	data, _ := json.Marshal(wire)
	oldUsage, _ := json.Marshal(usage)
	quotedAt, _ := json.Marshal(at)
	for _, test := range []struct {
		name, row string
		admitted  bool
		unknown   bool
	}{
		{"alias_name", `{"name":"D:\\wrong.sys","Name":"C:\\pagefile.sys"}`, false, true},
		{"reverse_alias_name", `{"Name":"C:\\pagefile.sys","name":"D:\\wrong.sys"}`, false, true},
		{"duplicate_name", `{"name":"D:\\wrong.sys","name":"C:\\pagefile.sys"}`, false, true},
		{"reverse_duplicate_name", `{"name":"C:\\pagefile.sys","name":"D:\\wrong.sys"}`, false, true},
		{"equal_duplicate_name", `{"name":"C:\\pagefile.sys","name":"C:\\pagefile.sys"}`, false, true},
		{"duplicate_usage_counter", `{"name":"C:\\pagefile.sys","allocatedMB":1,"AllocatedMB":2}`, false, true},
		{"single_name", `{"Name":"C:\\pagefile.sys"}`, true, false},
		{"null_row", `null`, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			rawUsage := `{"state":"current","source":"Win32_PageFileUsage (reported MB)","observedAt":` + string(quotedAt) + `,"value":[` + test.row + `]}`
			input := strings.Replace(string(data), `"pagefileUsage":`+string(oldUsage), `"PagefileUsage":`+rawUsage, 1)
			reading := parseWindowsResources(input, station, now, time.Minute)
			got, ok := reading.Value.(fleetmode.WindowsResources)
			if !ok || got.PhysicalAvailableBytes.State != "current" || got.BackingVolumes[1].TotalFreeBytes.State != "current" {
				t.Fatalf("row ambiguity erased unrelated facts: %+v", reading)
			}
			if test.unknown && (got.PagefileUsage.State != "unknown" || got.PagefileUsage.Value != nil) {
				t.Fatal("row aliases merged into an authoritative usage fact")
			}
			if (got.BackingVolumes[0].TotalFreeBytes.Value != nil) != test.admitted {
				t.Fatal("unverified row name admitted association")
			}
		})
	}
}

func TestRemovingUsagePreservesOtherResourceMemberOrder(t *testing.T) {
	now := time.Now().UTC()
	station := statusFixtureStation()
	current := windowsFact(now.Format(time.RFC3339Nano), uint64(42))
	wire := fleetmode.StationResult{Name: station.Name, Hostname: station.ExpectedHostname, Mode: "resources", Resources: &fleetmode.WindowsResources{SchemaVersion: 1, PhysicalAvailableBytes: current}}
	data, _ := json.Marshal(wire)
	fact, _ := json.Marshal(current)
	original := `"physicalAvailableBytes":` + string(fact)
	for _, replacement := range []string{original + `,"PhysicalAvailableBytes":{"value":77}`, `"PhysicalAvailableBytes":{"value":77},` + original, original + `,"physicalAvailableBytes":{"value":77}`} {
		input := strings.Replace(string(data), original, replacement, 1)
		var ordinary fleetmode.StationResult
		if err := json.Unmarshal([]byte(input), &ordinary); err != nil {
			t.Fatal(err)
		}
		reading := parseWindowsResources(input, station, now, time.Minute)
		got, ok := reading.Value.(fleetmode.WindowsResources)
		if !ok || got.PhysicalAvailableBytes.Value == nil || *got.PhysicalAvailableBytes.Value != *ordinary.Resources.PhysicalAvailableBytes.Value {
			t.Fatalf("unrelated resource members were collapsed or reordered: %+v", reading)
		}
	}
}
