package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

func TestPolicySkipPreservesSharedEvidenceAndIndependentApp(t *testing.T) {
	data, initial, pins := nativeRuntimePublication(t)
	pin := pins[0]
	pin.ReceivingDirectory = "/fixture/unexecuted-receiving"
	pin.ReceivingReceipt = pin.ReceivingDirectory + "/RECIPIENT-BINDING.json"
	pin.Context.Path = pin.ReceivingDirectory + "/context"
	var native nativeBindingRow
	for _, row := range initial.nativeBindings {
		native = row
		break
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	var placements []PublishedPlacement
	json.Unmarshal(document["placements"], &placements)
	app := placements[0]
	app.RequestRef = "fixture-app-request"
	app.ActivityTarget = &ActivityTarget{Provider: "app", Target: "public-app", ThreadID: "app-thread", TurnID: "app-turn", ReadBindingRef: "app-read"}
	placements = append(placements, app)
	document["placements"], _ = json.Marshal(placements)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	appSample := PublishedActivity{AllocationIdentity: app.AllocationIdentity, ActivityTarget: *app.ActivityTarget, Kind: "turn", Status: "inProgress", ObservedAt: stamp}
	document["activities"], _ = json.Marshal([]PublishedActivity{appSample})
	var coverage []PublicationCoverage
	json.Unmarshal(document["coverage"], &coverage)
	for i := range coverage {
		if coverage[i].Station == pin.Station {
			coverage[i].Activity = "partial"
		}
	}
	document["coverage"], _ = json.Marshal(coverage)
	nativeSample := nativeReadRecord{Station: native.Station, Slot: native.Slot, RequestRef: native.RequestRef, Association: native.Association, Kind: "turn", Status: "inProgress", ObservedAt: time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano), ReaderBinding: nativePinBinding(pin)}
	document["nativeActivityObservations"], _ = json.Marshal([]nativeReadRecord{nativeSample})
	data, _ = json.Marshal(document)
	unchanged := append([]byte(nil), data...)
	pinData, _ := json.Marshal(map[string]any{"schemaVersion": "environment/fleet-current-worker-bindings/v1", "bindings": []currentWorkerBinding{pin}})
	station := statusFixtureStation()
	guard := newModeGuard(map[string]fleetmode.Station{pin.Station: station}, func(context.Context, fleetmode.Station) statusObservation {
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"vr","modeRecorded":true,"restartInhibited":true,"wslOff":true}`, 0, station, time.Now())
	}, "", nil)
	var reads, writes atomic.Int32
	deps := observationSourceDependencies{
		readFile: func(_ context.Context, path string) ([]byte, error) {
			if path == "/fixture/publication" {
				return data, nil
			}
			return pinData, nil
		},
		beforeRead: guard.beforeRead, nativeAllowed: guard.nativeAllowed,
		readWorker: func(context.Context, currentWorkerBinding) (CurrentWorker, error) {
			reads.Add(1)
			return CurrentWorker{}, errors.New("must not read guest")
		},
		readNative: func(context.Context, currentWorkerBinding, nativeBindingRow) (nativeReadRecord, error) {
			reads.Add(1)
			return nativeReadRecord{}, errors.New("must not read native")
		},
		writeWorker: func(context.Context, workerUpdate) (*publication, error) {
			writes.Add(1)
			return nil, errors.New("must not invalidate shared workers")
		},
		writeNative: func(context.Context, nativeReadUpdate) (*publication, error) {
			writes.Add(1)
			return nil, errors.New("must not invalidate shared native evidence")
		},
	}
	stations := []Station{{Name: pin.Station}}
	source := newObservationSource(Config{PublicationPath: "/fixture/publication", CurrentWorkerBindingsPath: "/fixture/pins", TimeoutSeconds: 1, StaleSeconds: 60}, stations, deps)
	var final View
	err := collectWithModeGuard(context.Background(), stations, guard.collector(func(context.Context, Station) Row { reads.Add(1); return emptyRow(pin.Station) }), time.Now, func(view View) error {
		final = view
		for _, row := range view.Stations {
			if set, ok := row.Activity.Value.(ActivitySet); ok {
				for _, a := range set.Observations {
					if a.Provider == "native" {
						t.Error("suppressed native escaped provider filter")
					}
				}
			}
		}
		return nil
	}, source, guard)
	if err != nil || !final.Complete || reads.Load() != 0 || writes.Load() != 0 || !bytes.Equal(data, unchanged) {
		t.Fatalf("policy caused a probe/write/failure: %v reads%d writes%d", err, reads.Load(), writes.Load())
	}
	row := final.Stations[0]
	set, ok := row.Activity.Value.(ActivitySet)
	if !ok || row.Activity.State != "current" || len(set.Observations) != 1 || set.Observations[0].Provider != "app" || set.Observations[0].ObservedAt != stamp {
		t.Fatalf("independent App observation lost/retimed: %+v", row.Activity)
	}
}

func TestModeWaitPrecedesGuestProbeTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var accepted int
	err := observeCurrentWorkersWithPolicy(ctx, []currentWorkerBinding{{}}, 100*time.Millisecond,
		func(probe context.Context, _ currentWorkerBinding) (CurrentWorker, error) {
			if probe.Err() != nil {
				return CurrentWorker{}, probe.Err()
			}
			return CurrentWorker{}, nil
		},
		func(policy context.Context, _ currentWorkerBinding) error {
			time.Sleep(200 * time.Millisecond)
			return policy.Err()
		},
		func(update workerUpdate) error {
			if len(update.Invalidations) > 0 {
				t.Error("mode wait consumed the guest deadline")
			}
			accepted++
			return nil
		})
	if err != nil || accepted != 1 {
		t.Fatalf("probe did not get its own budget: %v accepted%d", err, accepted)
	}
}

func TestIntentHelperCleanupFailsActualCollection(t *testing.T) {
	station := statusFixtureStation()
	var probes atomic.Int32
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		probes.Add(1)
		return unknownStatus("unexpected", station)
	}, "/fixture/mode.json", nil)
	guard.readFile = func(context.Context, string) ([]byte, error) {
		return nil, fmt.Errorf("typed managed helper failure: %w", errPublicationCleanup)
	}
	var final View
	err := collectWithModeGuard(context.Background(), []Station{{Name: "drtalos"}}, guard.collector(func(context.Context, Station) Row { probes.Add(1); return emptyRow("drtalos") }), time.Now, func(view View) error { final = view; return nil }, nil, guard)
	if !errors.Is(err, errPublicationCleanup) || final.Complete || probes.Load() != 0 || !guard.cleanupFailed() {
		t.Fatalf("cleanup failure was swallowed: %v complete%t probes%d", err, final.Complete, probes.Load())
	}
}
