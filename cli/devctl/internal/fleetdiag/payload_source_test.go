package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

// Production self-read helpers must dispatch in the test executable too, so
// whole-CLI fixtures use the same managed file read rather than the Go flag parser.
func TestMain(m *testing.M) {
	if handled, code := PublicationReadMain(os.Args[1:], os.Stdout); handled {
		os.Exit(code)
	}
	if handled, code := HostReceiverQualificationMain(os.Args[1:], os.Stdout); handled {
		os.Exit(code)
	}
	os.Exit(m.Run())
}
func payloadPinData(t *testing.T, bindings ...hostPayloadBinding) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"schemaVersion": "devkit/fleet-host-payload-bindings/v1", "bindings": bindings})
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func payloadSingle(t *testing.T, reading Reading) PayloadMemoryObservation {
	t.Helper()
	set, ok := reading.Value.(PayloadMemorySet)
	if !ok || len(set.Observations) != 1 {
		t.Fatalf("missing scoped payload observation: %+v", reading)
	}
	return set.Observations[0]
}
func TestPayloadIndependentUpdatesAndPerFrameExpiry(t *testing.T) {
	now := fixtureNow()
	fast := payloadFixtureBinding()
	slow := fast
	slow.Station = "fixture-slow"
	stations := []Station{{Name: fast.Station}, {Name: slow.Station}}
	data := payloadPinData(t, fast, slow)
	observed, err := decodePayloadMemory(payloadFixtureWire(t, fast, now), fast, now, now)
	if err != nil {
		t.Fatal(err)
	}
	var seconds atomic.Int64
	clock := func() time.Time { return now.Add(time.Duration(seconds.Load()) * time.Second) }
	payloadRelease := make(chan struct{})
	telemetryRelease := make(chan struct{})
	var releasePayload, releaseTelemetry sync.Once
	source := makePayloadSource("/fixture/host-pins", stations, stations, time.Second, time.Second, func(context.Context, string) ([]byte, error) { return data, nil }, func(ctx context.Context, b hostPayloadBinding) (PayloadMemoryObservation, error) {
		if b.Station == fast.Station {
			return observed, nil
		}
		select {
		case <-payloadRelease:
			return unknownPayloadObservation(b, "fixture unavailable"), errors.New("fixture unavailable")
		case <-ctx.Done():
			return unknownPayloadObservation(b, "cancelled"), ctx.Err()
		}
	}, nil)
	fetch := func(ctx context.Context, s Station) Row {
		if s.Name == slow.Station {
			select {
			case <-telemetryRelease:
			case <-ctx.Done():
			}
		}
		row := emptyRow(s.Name)
		row.Memory = Reading{State: "current", Value: Memory{AvailableBytes: 1024}}
		return row
	}
	independent, expired := false, false
	var final View
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = collectSources(ctx, stations, fetch, clock, func(view View) error {
		final = view
		r := view.Stations[0]
		if r.Name != fast.Station {
			t.Fatal("unexpected roster order")
		}
		set, ok := r.PayloadMemory.Value.(PayloadMemorySet)
		if !ok || len(set.Observations) != 1 {
			return nil
		}
		state := set.Observations[0].State
		if state == "current" && r.Memory.State == "current" && view.Stations[1].Reachability.Detail == "awaiting sample" {
			independent = true
			seconds.Store(2)
			releasePayload.Do(func() { close(payloadRelease) })
		}
		if state == "stale" {
			expired = true
			releaseTelemetry.Do(func() { close(telemetryRelease) })
		}
		return nil
	}, nil, source)
	if err != nil || !independent || !expired || !final.Complete {
		t.Fatal("slow host/telemetry hid independent data or stale payload remained current", err)
	}
	if payloadSingle(t, final.Stations[0].PayloadMemory).State != "stale" || payloadSingle(t, final.Stations[1].PayloadMemory).State != "unknown" {
		t.Fatal("one failed binding erased healthy history or stayed current")
	}
}
func TestPayloadPinFailureAndReplacementDoNotReuseCurrentFacts(t *testing.T) {
	b := payloadFixtureBinding()
	stations := []Station{{Name: b.Station}}
	now := time.Now()
	original := payloadFixtureWire(t, b, now)
	pins := payloadPinData(t, b)
	var pinErr error
	var reads int
	source := makePayloadSource("/fixture/host-pins", stations, stations, time.Second, time.Minute, func(context.Context, string) ([]byte, error) { return pins, pinErr }, func(ctx context.Context, b hostPayloadBinding) (PayloadMemoryObservation, error) {
		reads++
		return decodePayloadMemory(original, b, now, now)
	}, nil)
	var reading Reading
	run := func() {
		t.Helper()
		if err := source.run(context.Background(), func(_ string, r Reading) { reading = r }); err != nil {
			t.Fatal(err)
		}
	}
	run()
	if payloadSingle(t, reading).State != "current" || reads != 1 {
		t.Fatal("initial exact pin failed")
	}
	pinErr = errors.New("unreadable")
	run()
	if reading.State != "unknown" || reading.Value != nil || reads != 1 {
		t.Fatal("unreadable pin retained current payload or launched a read")
	}
	pinErr = nil
	replacement := b
	replacement.Generation = "33333333-3333-4333-8333-333333333333"
	pins = payloadPinData(t, replacement)
	run()
	if payloadSingle(t, reading).State != "unknown" || reads != 2 {
		t.Fatal("old incarnation attached to replacement pin")
	}
	pins = []byte(`{"schemaVersion":"invalid"}`)
	run()
	if reading.State != "unknown" || reading.Value != nil || reads != 2 {
		t.Fatal("invalid pin reused a prior verification")
	}
}
func TestFourVRLanesNeverInvokeHostPayloadOrLinux(t *testing.T) {
	names := []string{"derpinator", "drtalos", "davidlich", "spacequeen"}
	stations := []Station{}
	pins := []hostPayloadBinding{}
	windows := map[string]fleetmode.Station{}
	for _, name := range names {
		stations = append(stations, Station{Name: name})
		b := payloadFixtureBinding()
		b.Station = name
		b.StationPolicy = "windows-guarded"
		pins = append(pins, b)
		w := statusFixtureStation()
		w.Name = "fixture-" + name
		windows[name] = w
	}
	guard := newModeGuard(windows, func(_ context.Context, w fleetmode.Station) statusObservation {
		data, _ := json.Marshal(map[string]any{"name": w.Name, "hostname": w.ExpectedHostname, "mode": "vr", "modeRecorded": true, "restartInhibited": true, "wslOff": true})
		return parseWindowsStatus(string(data), 0, w, time.Now())
	}, "", nil)
	data := payloadPinData(t, pins...)
	var hostReads, linuxReads atomic.Int32
	source := makePayloadSource("/fixture/host-pins", stations, stations, time.Second, time.Minute, func(context.Context, string) ([]byte, error) { return data, nil }, func(context.Context, hostPayloadBinding) (PayloadMemoryObservation, error) {
		hostReads.Add(1)
		return PayloadMemoryObservation{}, errors.New("forbidden fixture host read")
	}, guard.allowedPayload)
	var final View
	err := collectWithPayloadModeGuard(context.Background(), stations, guard.collector(func(_ context.Context, s Station) Row { linuxReads.Add(1); return emptyRow(s.Name) }), time.Now, func(view View) error { final = view; return nil }, nil, guard, source)
	if err != nil || !final.Complete || hostReads.Load() != 0 || linuxReads.Load() != 0 {
		t.Fatal("VR policy issued host/Linux read or failed collection", err)
	}
	for _, row := range final.Stations {
		if row.ConfiguredSSH.Outcome != "not_probed" || payloadSingle(t, row.PayloadMemory).State != "unknown" || row.ModeIntent.Value != "vr" {
			t.Fatal("VR scope or independent Windows facts lost")
		}
	}
}
func TestPayloadInitialViewDoesNotWaitForPinIO(t *testing.T) {
	station := Station{Name: "fixture-node"}
	entered := make(chan struct{})
	var once sync.Once
	source := makePayloadSource("/fixture/pins", []Station{station}, []Station{station}, time.Second, time.Minute, func(ctx context.Context, _ string) ([]byte, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		return nil, ctx.Err()
	}, func(context.Context, hostPayloadBinding) (PayloadMemoryObservation, error) {
		t.Fatal("must not execute host")
		return PayloadMemoryObservation{}, nil
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	initial := make(chan View, 1)
	done := make(chan error, 1)
	go func() {
		done <- collectSources(ctx, []Station{station}, func(context.Context, Station) Row { return emptyRow(station.Name) }, time.Now, func(view View) error {
			select {
			case initial <- view:
			default:
			}
			return nil
		}, nil, source)
	}()
	select {
	case view := <-initial:
		if view.Complete || view.Stations[0].PayloadMemory.State != "unknown" {
			t.Error("initial field state incorrect")
		}
	case <-time.After(time.Second):
		t.Fatal("pin I/O blocked initial view")
	}
	<-entered
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("pin helper did not settle")
	}
}
func TestPayloadCleanupStopsActualCLIBeforeAnotherWatchCycle(t *testing.T) {
	for _, mode := range []string{"--snapshot", "--watch"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", dir)
			configDir := filepath.Join(dir, "devkit")
			if err := os.Mkdir(configDir, 0700); err != nil {
				t.Fatal(err)
			}
			inventory := filepath.Join(dir, "inventory.json")
			if err := os.WriteFile(inventory, []byte(`{"version":1,"stations":[{"name":"fixture-node"}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			b := payloadFixtureBinding()
			pinPath := filepath.Join(dir, "host-pins.json")
			if err := os.WriteFile(pinPath, payloadPinData(t, b), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60, HostPayloadBindingsPath: pinPath}
			data, _ := json.Marshal(cfg)
			if err := os.WriteFile(filepath.Join(configDir, "fleet-diagnostics.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			calls := 0
			cycle := func(ctx context.Context, stations []Station, _ Collector, now func() time.Time, emit func(View) error, _ *publicationSource, guard *modeGuard, _ *payloadSource) error {
				calls++
				if calls > 1 {
					return errPublicationCleanup
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) < 40*time.Second {
					t.Fatal("low timeout cycle omitted payload queue/settlement")
				}
				b := payloadFixtureBinding()
				pins := payloadPinData(t, b)
				source := makePayloadSource("/fixture/pins", stations, stations, time.Second, time.Minute, func(context.Context, string) ([]byte, error) { return pins, nil }, func(context.Context, hostPayloadBinding) (PayloadMemoryObservation, error) {
					time.Sleep(10100 * time.Millisecond)
					return unknownPayloadObservation(b, "fixture cleanup failure"), errors.Join(context.DeadlineExceeded, errPublicationCleanup)
				}, guard.allowedPayload)
				return collectWithPayloadModeGuard(ctx, stations, func(context.Context, Station) Row { return emptyRow(b.Station) }, now, emit, nil, guard, source)
			}
			var stdout, stderr bytes.Buffer
			code := mainWithModeCollector(context.Background(), []string{mode}, &stdout, &stderr, false, cycle)
			if code == 0 || calls != 1 || !strings.Contains(stderr.String(), errPublicationCleanup.Error()) {
				t.Fatal("cleanup lost to deadline or watch restarted", code, stderr.String())
			}
			decoder := json.NewDecoder(&stdout)
			var final View
			frames := 0
			for {
				var frame View
				err := decoder.Decode(&frame)
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal("malformed cleanup CLI output", err)
				}
				frames++
				final = frame
			}
			if frames == 0 {
				t.Fatal("cleanup CLI emitted no frames")
			}
			if final.Complete {
				t.Fatal("unsettled host helper emitted complete terminal view")
			}
		})
	}
}

func TestGuardedPayloadWithoutWindowsBindingDoesNotRead(t *testing.T) {
	b := payloadFixtureBinding()
	b.StationPolicy = "windows-guarded"
	stations := []Station{{Name: b.Station}}
	data := payloadPinData(t, b)
	guard := newModeGuard(nil, nil, "", nil)
	var reads atomic.Int32
	source := makePayloadSource("/fixture/pins", stations, stations, time.Second, time.Minute, func(context.Context, string) ([]byte, error) { return data, nil }, func(context.Context, hostPayloadBinding) (PayloadMemoryObservation, error) {
		reads.Add(1)
		return PayloadMemoryObservation{}, nil
	}, guard.allowedPayload)
	var final Reading
	if err := source.run(context.Background(), func(_ string, r Reading) { final = r }); err != nil {
		t.Fatal(err)
	}
	if reads.Load() != 0 || payloadSingle(t, final).State != "unknown" {
		t.Fatal("missing Windows policy mapping became a host read")
	}
}

func TestActualCLIProtectsGuardedStationWithoutWindowsMap(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	configDir := filepath.Join(dir, "devkit")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	b := payloadFixtureBinding()
	b.StationPolicy = "windows-guarded"
	inventory := filepath.Join(dir, "inventory.json")
	if err := os.WriteFile(inventory, []byte(`{"version":1,"stations":[{"name":"fixture-node"},{"name":"fixture-unrelated"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	pins := filepath.Join(dir, "host-pins.json")
	if err := os.WriteFile(pins, payloadPinData(t, b), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60, HostPayloadBindingsPath: pins}
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(filepath.Join(configDir, "fleet-diagnostics.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	var protected, unrelated atomic.Int32
	cycle := func(ctx context.Context, stations []Station, _ Collector, now func() time.Time, emit func(View) error, _ *publicationSource, guard *modeGuard, payload *payloadSource) error {
		if payload == nil || guard.unmappedPolicy == nil {
			t.Fatal("actual CLI did not install shared protected-station policy")
		}
		fetch := guard.collector(func(_ context.Context, s Station) Row {
			if s.Name == b.Station {
				protected.Add(1)
			} else {
				unrelated.Add(1)
			}
			row := emptyRow(s.Name)
			row.Memory = Reading{State: "current", Value: Memory{AvailableBytes: 123}}
			return row
		})
		err := collectWithPayloadModeGuard(ctx, stations, fetch, now, emit, nil, guard, payload)
		if guard.nativeAllowed(b.Station) || !errors.Is(guard.beforeRead(ctx, currentWorkerBinding{WorkerIdentity: b.WorkerIdentity}), errCollectionSuppressed) {
			t.Fatal("missing Windows policy admitted worker/native route")
		}
		return err
	}
	var stdout, stderr bytes.Buffer
	if code := mainWithModeCollector(context.Background(), []string{"--snapshot"}, &stdout, &stderr, false, cycle); code != 0 {
		t.Fatal(code, stderr.String())
	}
	var view View
	if err := json.Unmarshal(stdout.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Complete || protected.Load() != 0 || unrelated.Load() != 1 {
		t.Fatalf("whole CLI policy: complete=%v protected=%d unrelated=%d", view.Complete, protected.Load(), unrelated.Load())
	}
	for _, row := range view.Stations {
		if row.Name == b.Station {
			var set PayloadMemorySet
			raw, err := json.Marshal(row.PayloadMemory.Value)
			if err != nil || json.Unmarshal(raw, &set) != nil || len(set.Observations) != 1 || set.Observations[0].State != "unknown" {
				t.Fatal("JSON snapshot lost guarded scoped payload", row.PayloadMemory)
			}
			if row.ConfiguredSSH.Outcome != "not_probed" || row.CollectionPolicy.Value != "suppressed" {
				t.Fatal("guarded row was not visibly suppressed")
			}
		} else if row.Memory.State != "current" {
			t.Fatal("unrelated Linux-only facts erased")
		}
	}
}

func TestActualCLIMissingNullAndEmptyPayloadPolicies(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		allowed    bool
	}{{"missing", `{"schemaVersion":"devkit/fleet-host-payload-bindings/v1"}`, false}, {"null", `{"schemaVersion":"devkit/fleet-host-payload-bindings/v1","bindings":null}`, false}, {"empty", `{"schemaVersion":"devkit/fleet-host-payload-bindings/v1","bindings":[]}`, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", dir)
			configDir := filepath.Join(dir, "devkit")
			if err := os.Mkdir(configDir, 0700); err != nil {
				t.Fatal(err)
			}
			inventory := filepath.Join(dir, "inventory.json")
			if err := os.WriteFile(inventory, []byte(`{"version":1,"stations":[{"name":"fixture-node"},{"name":"fixture-mapped"}]}`), 0600); err != nil {
				t.Fatal(err)
			}
			pins := filepath.Join(dir, "pins.json")
			if err := os.WriteFile(pins, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			cfg := Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60, HostPayloadBindingsPath: pins}
			data, _ := json.Marshal(cfg)
			if err := os.WriteFile(filepath.Join(configDir, "fleet-diagnostics.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
			reads := map[string]int{}
			var mu sync.Mutex
			cycle := func(ctx context.Context, stations []Station, _ Collector, now func() time.Time, emit func(View) error, _ *publicationSource, guard *modeGuard, payload *payloadSource) error {
				// The already mapped Windows lane has independent positive mode evidence.
				// Install the ordinary maintained binding/read seam without contacting it.
				w := statusFixtureStation()
				guard.bindings = map[string]fleetmode.Station{"fixture-mapped": w}
				guard.entries["fixture-mapped"] = &modeGateEntry{done: make(chan struct{})}
				guard.read = func(context.Context, fleetmode.Station) statusObservation {
					return statusObservation{modeConsistent: true, inhibition: Reading{State: "current", Value: false}, wsl: Reading{State: "current", Value: "present"}, host: Reading{State: "current"}}
				}
				fetch := guard.collector(func(_ context.Context, s Station) Row {
					mu.Lock()
					reads[s.Name]++
					mu.Unlock()
					row := emptyRow(s.Name)
					row.Memory = Reading{State: "current", Value: Memory{AvailableBytes: 123}}
					return row
				})
				err := collectWithPayloadModeGuard(ctx, stations, fetch, now, emit, nil, guard, payload)
				if guard.nativeAllowed("fixture-node") != tc.allowed {
					t.Fatal("native policy disagrees with explicit array presence")
				}
				workerErr := guard.beforeRead(ctx, currentWorkerBinding{WorkerIdentity: WorkerIdentity{Station: "fixture-node"}})
				if (workerErr == nil) != tc.allowed {
					t.Fatal("worker policy disagrees with array presence")
				}
				return err
			}
			var stdout, stderr bytes.Buffer
			if code := mainWithModeCollector(context.Background(), []string{"--snapshot"}, &stdout, &stderr, false, cycle); code != 0 {
				t.Fatal(code, stderr.String())
			}
			var view View
			decoder := json.NewDecoder(&stdout)
			if err := decoder.Decode(&view); err != nil {
				t.Fatal(err)
			}
			var extra any
			if decoder.Decode(&extra) != io.EOF {
				t.Fatal("snapshot did not end at explicit EOF")
			}
			expected := 0
			if tc.allowed {
				expected = 1
			}
			if !view.Complete || reads["fixture-node"] != expected || reads["fixture-mapped"] != 1 {
				t.Fatal("policy presence admitted guarded read or erased mapped independent facts", reads)
			}
		})
	}
}
