package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func nativeRuntimePublication(t *testing.T) ([]byte, *publication, []currentWorkerBinding) {
	t.Helper()
	document, input, pin := nativePublicationFixture(t)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	document["generatedAt"], _ = json.Marshal(stamp)
	input.Association.AssociatedAt = stamp
	input.ObservedAt = stamp
	var workers []CurrentWorker
	json.Unmarshal(document["currentWorkers"], &workers)
	workers[0].ObservedAt = stamp
	slow := workers[0]
	slow.Station = "slow-node"
	workers = append(workers, slow)
	document["currentWorkers"], _ = json.Marshal(workers)
	var placements []PublishedPlacement
	json.Unmarshal(document["placements"], &placements)
	copy := placements[0]
	copy.Station = "slow-node"
	placements = append(placements, copy)
	document["placements"], _ = json.Marshal(placements)
	var coverage []PublicationCoverage
	json.Unmarshal(document["coverage"], &coverage)
	coverage = append(coverage, PublicationCoverage{Station: "slow-node", Assignments: "partial", Activity: "none", Availability: "none"})
	document["coverage"], _ = json.Marshal(coverage)
	if err := mergeNativeBinding(document, input, &pin, time.Now()); err != nil {
		t.Fatal(err)
	}
	pin.NativeActivityExecutable = "/nix/store/fixture-product-worker-codex-server/bin/product-worker-codex-server"
	data, _ := json.Marshal(document)
	p, err := parsePublication(data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return data, p, []currentWorkerBinding{pin, {WorkerIdentity: slow.WorkerIdentity}}
}

func TestNativeReadArrivesBeforeUnrelatedMetadataDeadline(t *testing.T) {
	data, initial, pins := nativeRuntimePublication(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	slowStarted := make(chan struct{})
	frames := make(chan View, 24)
	done := make(chan error, 1)
	readWorker := func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
		if b.Station == "slow-node" {
			close(slowStarted)
			<-ctx.Done()
			return CurrentWorker{}, ctx.Err()
		}
		return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReceiptRef: "fixture-metadata"}, nil
	}
	readNative := func(ctx context.Context, b currentWorkerBinding, row nativeBindingRow) (nativeReadRecord, error) {
		select {
		case <-slowStarted:
		case <-ctx.Done():
			return nativeReadRecord{}, ctx.Err()
		}
		return nativeReadRecord{Station: row.Station, Slot: row.Slot, RequestRef: row.RequestRef, Association: row.Association, Kind: "turn", Status: "inProgress", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReaderBinding: nativePinBinding(b)}, nil
	}
	writeWorker := func(ctx context.Context, u workerUpdate) (*publication, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		next, err := mergeWorkerUpdate(data, u, time.Now())
		if err != nil {
			return nil, err
		}
		data = next
		return parsePublication(data, time.Now())
	}
	writeNative := func(ctx context.Context, u nativeReadUpdate) (*publication, error) {
		return writeWorker(ctx, workerUpdate{NativeRead: &u})
	}
	source := &publicationSource{staleAfter: time.Minute, run: func(ctx context.Context, emit func(*publication, error)) error {
		emit(initial, nil)
		return refreshObservations(ctx, initial, pins, time.Second, time.Minute, readWorker, writeWorker, readNative, writeNative, emit)
	}}
	go func() {
		done <- collect(ctx, []Station{{Name: "fixture-node"}, {Name: "slow-node"}}, func(ctx context.Context, s Station) Row { <-ctx.Done(); return emptyRow(s.Name) }, time.Now, func(v View) error { frames <- v; return nil }, source)
	}()
	found := false
	deadline := time.After(700 * time.Millisecond)
wait:
	for {
		select {
		case view := <-frames:
			for _, row := range view.Stations {
				if row.Name == "fixture-node" && row.Activity.State == "current" {
					if view.Complete || row.Memory.State != "unknown" {
						t.Fatal("native result conflated with telemetry settlement")
					}
					found = true
					break wait
				}
			}
		case <-deadline:
			t.Fatal("healthy native result waited for unrelated metadata/telemetry")
		}
	}
	if !found {
		t.Fatal("native result missing")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("source readers did not settle cancellation")
	}
}

func TestNativeWriteCannotRestoreFailedWorkerAndCleanupStaysFatal(t *testing.T) {
	for _, cleanup := range []bool{false, true} {
		t.Run(map[bool]string{false: "failed-worker", true: "native-cleanup"}[cleanup], func(t *testing.T) {
			data, initial, pins := nativeRuntimePublication(t)
			failed := make(chan struct{})
			failure := errors.New("fixture write unavailable")
			reader := func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
				if b.Station == "slow-node" {
					return CurrentWorker{}, failure
				}
				return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReceiptRef: "fixture-metadata"}, nil
			}
			native := func(ctx context.Context, b currentWorkerBinding, row nativeBindingRow) (nativeReadRecord, error) {
				select {
				case <-failed:
				case <-ctx.Done():
					return nativeReadRecord{}, ctx.Err()
				}
				if cleanup {
					return nativeReadRecord{}, errPublicationCleanup
				}
				return nativeReadRecord{Station: row.Station, Slot: row.Slot, RequestRef: row.RequestRef, Association: row.Association, Kind: "turn", Status: "inProgress", ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReaderBinding: nativePinBinding(b)}, nil
			}
			writer := func(ctx context.Context, u workerUpdate) (*publication, error) {
				if len(u.Invalidations) > 0 {
					close(failed)
					return nil, failure
				}
				next, err := mergeWorkerUpdate(data, u, time.Now())
				if err != nil {
					return nil, err
				}
				data = next
				return parsePublication(data, time.Now())
			}
			nativeWriter := func(ctx context.Context, u nativeReadUpdate) (*publication, error) {
				return writer(ctx, workerUpdate{NativeRead: &u})
			}
			var last *publication
			err := refreshObservations(context.Background(), initial, pins, time.Second, time.Minute, reader, writer, native, nativeWriter, func(p *publication, _ error) { last = p })
			if cleanup && !errors.Is(err, errPublicationCleanup) {
				t.Fatal("native cleanup failure lost", err)
			}
			if row := last.apply(emptyRow("slow-node"), time.Now(), time.Minute); row.Assignments.State != "unknown" {
				t.Fatal("native update restored failed worker from old file")
			}
			row := last.apply(emptyRow("fixture-node"), time.Now(), time.Minute)
			if row.Assignments.State != "current" {
				t.Fatal("native failure erased healthy worker")
			}
			if cleanup && row.Activity.State != "unknown" {
				t.Fatal("cleanup failure became valid activity")
			}
			if !cleanup && row.Activity.State != "current" {
				t.Fatal("healthy independent native read lost")
			}
		})
	}
}
