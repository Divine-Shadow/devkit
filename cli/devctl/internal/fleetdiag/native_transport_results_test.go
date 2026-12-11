package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func transportResultFixture(t *testing.T) (currentWorkerBinding, nativeBindingRow, []byte) {
	t.Helper()
	notification, association, _, _ := nativeWireFixture(t)
	now := time.Now().UTC()
	dir := t.TempDir()
	pin := currentWorkerBinding{WorkerIdentity: WorkerIdentity{Station: "fixture-node", Slot: "1", UUID: association.WorkerUUID, Generation: association.WorkerGeneration}, Root: association.Root, WorkspaceID: association.WorkspaceID, NativeActivityExecutable: "/nix/store/fixture-product-worker-codex-server/bin/product-worker-codex-server", NativeActivityNotificationPath: filepath.Join(dir, "notification.json"), NativeActivityResultPath: filepath.Join(dir, "result.json"), ReceivingReceipt: filepath.Join(dir, "owner-receipt.json")}
	envelope := nativeWireEnvelope(t, association, now)
	envelope["nativeLinuxSampleAt"] = now.Add(-time.Second).Format(time.RFC3339Nano)
	raw := encodeNativeWire(t, envelope)
	for name, data := range map[string][]byte{pin.NativeActivityNotificationPath: notification, pin.NativeActivityResultPath: raw, pin.ReceivingReceipt: []byte(`{"scope":"fixture owned public receiving"}`)} {
		if err := os.WriteFile(name, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	row := nativeBindingRow{Station: pin.Station, Slot: pin.Slot, RequestRef: "fixture-request", Association: association, State: "bound", ObservedAt: now.Format(time.RFC3339Nano)}
	document := map[string]any{"schemaVersion": publicationSchema, "generatedAt": now.Format(time.RFC3339Nano), "coverage": []PublicationCoverage{{Station: pin.Station, Assignments: "partial", Activity: "none", Availability: "none"}}, "currentWorkers": []CurrentWorker{}, "placements": []PublishedPlacement{{AllocationIdentity: row.allocation(), TicketIDs: []string{"bsp-fixture"}, OwnerThreadID: "fixture-owner", ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-placement"}}, "withdrawals": []PublishedWithdrawal{}, "nativeActivityBindings": []nativeBindingRow{row}}
	return pin, row, encodeNativeWire(t, document)
}

func TestNativeTransportResultBindingsAreExclusiveAndTyped(t *testing.T) {
	pin, _, _ := transportResultFixture(t)
	encode := func(b currentWorkerBinding) []byte {
		return encodeNativeWire(t, map[string]any{"schemaVersion": "environment/fleet-current-worker-bindings/v1", "bindings": []currentWorkerBinding{b}})
	}
	bindings, err := parseCurrentWorkerBindings(encode(pin), []Station{{Name: pin.Station}})
	if err != nil || len(bindings) != 1 {
		t.Fatalf("public-result binding refused: %v", err)
	}
	for _, name := range []string{"missing-notification", "missing-result", "relative-result", "no-receipt", "mixed-context", "mixed-receiving-directory", "mutable-native", "wrong-station"} {
		t.Run(name, func(t *testing.T) {
			b := pin
			switch name {
			case "missing-notification":
				b.NativeActivityNotificationPath = ""
			case "missing-result":
				b.NativeActivityResultPath = ""
			case "relative-result":
				b.NativeActivityResultPath = "relative.json"
			case "no-receipt":
				b.ReceivingReceipt = ""
			case "mixed-context":
				b.Context.Path = "/some/context"
			case "mixed-receiving-directory":
				b.ReceivingDirectory = "/some/receiving"
			case "mutable-native":
				b.NativeActivityExecutable = "/tmp/product-worker-codex-server"
			case "wrong-station":
				b.Station = "foreign-station"
			}
			if _, err := parseCurrentWorkerBindings(encode(b), []Station{{Name: pin.Station}}); err == nil {
				t.Fatal("invalid/mixed transport binding accepted")
			}
		})
	}
	changed := pin
	changed.NativeActivityResultPath += ".new"
	if nativePinBinding(pin) == nativePinBinding(changed) {
		t.Fatal("cached native observation survived result-source change")
	}
}

func TestNativeTransportResultsReachExistingRefreshAndExpire(t *testing.T) {
	pin, row, data := transportResultFixture(t)
	initial, err := parsePublication(data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	merge := func(update workerUpdate) (*publication, error) {
		var err error
		data, err = mergeWorkerUpdate(data, update, time.Now())
		if err != nil {
			return nil, err
		}
		return parsePublication(data, time.Now())
	}
	writeWorker := func(_ context.Context, u workerUpdate) (*publication, error) { return merge(u) }
	writeNative := func(_ context.Context, u nativeReadUpdate) (*publication, error) {
		return merge(workerUpdate{NativeRead: &u})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	last := initial
	if err := refreshObservations(ctx, initial, []currentWorkerBinding{pin}, time.Second, time.Minute, readCurrentWorker, writeWorker, readNativeActivity, writeNative, func(p *publication, _ error) { last = p }); err != nil {
		t.Fatal(err)
	}
	result := last.apply(emptyRow(pin.Station), time.Now(), time.Minute)
	if result.Assignments.State != "current" || result.Activity.State != "current" || result.Availability.State != "unknown" {
		t.Fatalf("configured public-result refresh failed: %+v", result)
	}
	activity := result.Activity.Value.(ActivitySet).Observations[0]
	if activity.ThreadID != row.Association.ThreadID || activity.TurnID != row.Association.TurnID || activity.Status != "inProgress" {
		t.Fatalf("refresh lost exact observation: %#v", activity)
	}
	later := last.apply(emptyRow(pin.Station), time.Now().Add(2*time.Minute), time.Minute)
	if later.Activity.State == "current" || later.Assignments.State == "current" {
		t.Fatal("polling retained file renewed old source times")
	}
	// Explicit terminal still defeats a retained successful public file.
	withdrawal := PublishedWithdrawal{AllocationIdentity: row.allocation(), EffectiveAt: time.Now().UTC().Format(time.RFC3339Nano), Disposition: "ended", ReceiptRef: "fixture-terminal"}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["withdrawals"] = []PublishedWithdrawal{withdrawal}
	ended, err := parsePublication(encodeNativeWire(t, doc), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got := eligibleNativeReads(ended, []currentWorkerBinding{pin}, time.Now(), time.Minute); len(got) != 0 {
		t.Fatal("withdrawn allocation read was revived")
	}
}

func TestNativeTransportResultUnavailableAndDriftNeverRefreshIdentity(t *testing.T) {
	for _, name := range []string{"unavailable", "missing-result", "wrong-notification", "missing-worker-time", "future-worker-time"} {
		t.Run(name, func(t *testing.T) {
			pin, row, _ := transportResultFixture(t)
			raw, err := os.ReadFile(pin.NativeActivityResultPath)
			if err != nil {
				t.Fatal(err)
			}
			var envelope map[string]any
			if err = json.Unmarshal(raw, &envelope); err != nil {
				t.Fatal(err)
			}
			switch name {
			case "unavailable":
				envelope["authoring"] = map[string]any{"exit": 69, "status": "native-activity-observation-unavailable", "privateBodyExported": false}
			case "missing-result":
				if err = os.Remove(pin.NativeActivityResultPath); err != nil {
					t.Fatal(err)
				}
			case "wrong-notification":
				notification, _ := os.ReadFile(pin.NativeActivityNotificationPath)
				if err = os.WriteFile(pin.NativeActivityNotificationPath, []byte(strings.Replace(string(notification), row.Association.WorkerUUID, "foreign", 1)), 0600); err != nil {
					t.Fatal(err)
				}
			case "missing-worker-time":
				delete(envelope, "nativeLinuxSampleAt")
			case "future-worker-time":
				envelope["nativeLinuxSampleAt"] = time.Now().Add(time.Hour).Format(time.RFC3339Nano)
			}
			if name != "missing-result" {
				if err = os.WriteFile(pin.NativeActivityResultPath, encodeNativeWire(t, envelope), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if w, err := readCurrentWorker(ctx, pin); err == nil || w != (CurrentWorker{}) {
				t.Fatalf("failed source became fresh worker: %#v %v", w, err)
			}
			if name == "unavailable" || name == "missing-result" || name == "wrong-notification" {
				if sample, err := readNativeActivity(ctx, pin, row); err == nil || sample != (nativeReadRecord{}) {
					t.Fatalf("failed source became native activity: %#v %v", sample, err)
				}
			}
		})
	}
}

func TestNativeTransportResultCleanupFailureRemainsIncomplete(t *testing.T) {
	for _, failAt := range []string{"notification", "result"} {
		t.Run(failAt, func(t *testing.T) {
			pin, row, data := transportResultFixture(t)
			cleanData := append([]byte(nil), data...)
			injected := func(_ context.Context, path string) ([]byte, error) {
				if path == pin.NativeActivityNotificationPath && failAt == "notification" || path == pin.NativeActivityResultPath && failAt == "result" {
					return nil, fmt.Errorf("owned fixture managed reader: %w", errPublicationCleanup)
				}
				return os.ReadFile(path)
			}
			if _, _, err := readNativeTransportResultUsing(context.Background(), pin, injected); !errors.Is(err, errPublicationCleanup) {
				t.Fatalf("cleanup class erased at %s: %v", failAt, err)
			}
			if _, err := readNativeTransportWorkerUsing(context.Background(), pin, injected); !errors.Is(err, errPublicationCleanup) {
				t.Fatalf("worker wrapper lost cleanup: %v", err)
			}
			if _, err := readNativeTransportObservationUsing(context.Background(), pin, row, injected); !errors.Is(err, errPublicationCleanup) {
				t.Fatalf("native wrapper lost cleanup: %v", err)
			}
			initial, err := parsePublication(data, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			projectionSeen := false
			readWorker := func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
				return readNativeTransportWorkerUsing(ctx, b, injected)
			}
			writeWorker := func(_ context.Context, u workerUpdate) (*publication, error) {
				if len(u.Workers) != 0 || len(u.Invalidations) != 1 || u.Invalidations[0] != pin.WorkerIdentity {
					t.Fatalf("cleanup failure refreshed a worker: %#v", u)
				}
				changed, err := mergeWorkerUpdate(data, u, time.Now())
				if err != nil {
					return nil, err
				}
				return parsePublication(changed, time.Now())
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			err = refreshObservations(ctx, initial, []currentWorkerBinding{pin}, time.Second, time.Minute, readWorker, writeWorker, nil, nil, func(p *publication, err error) {
				projectionSeen = true
				row := p.apply(emptyRow(pin.Station), time.Now(), time.Minute)
				if row.Assignments.State == "current" || row.Activity.State == "current" {
					t.Fatal("cleanup failure promoted observations")
				}
			})
			if !errors.Is(err, errPublicationCleanup) || !projectionSeen {
				t.Fatalf("receiving completed despite cleanup failure: err=%v projectionSeen=%v", err, projectionSeen)
			}
			data = append([]byte(nil), cleanData...)
			worker, err := readNativeTransportWorker(context.Background(), pin)
			if err != nil {
				t.Fatal(err)
			}
			data, err = mergeWorkerUpdate(data, workerUpdate{Workers: []CurrentWorker{worker}}, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			initial, err = parsePublication(data, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			merge := func(u workerUpdate) (*publication, error) {
				var err error
				data, err = mergeWorkerUpdate(data, u, time.Now())
				if err != nil {
					return nil, err
				}
				return parsePublication(data, time.Now())
			}
			nativeRead := func(ctx context.Context, b currentWorkerBinding, row nativeBindingRow) (nativeReadRecord, error) {
				return readNativeTransportObservationUsing(ctx, b, row, injected)
			}
			nativeWrite := func(_ context.Context, u nativeReadUpdate) (*publication, error) {
				if u.Sample != nil || u.InvalidateBefore == "" {
					t.Fatal("cleanup failure supplied activity")
				}
				return merge(workerUpdate{NativeRead: &u})
			}
			err = refreshObservations(ctx, initial, []currentWorkerBinding{pin}, time.Second, time.Minute, func(context.Context, currentWorkerBinding) (CurrentWorker, error) { return worker, nil }, func(_ context.Context, u workerUpdate) (*publication, error) { return merge(u) }, nativeRead, nativeWrite, func(p *publication, _ error) {
				if p.apply(emptyRow(pin.Station), time.Now(), time.Minute).Activity.State == "current" {
					t.Fatal("native cleanup became activity")
				}
			})
			if !errors.Is(err, errPublicationCleanup) {
				t.Fatalf("native refresh lost cleanup classification: %v", err)
			}

		})
	}
}
