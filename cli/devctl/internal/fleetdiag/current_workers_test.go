package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"
)

func TestGuestWorkerIdentityMustMatchEveryPin(t *testing.T) {
	b := currentWorkerBinding{WorkerIdentity: WorkerIdentity{Station: "fixture-node", Slot: "1", UUID: "worker", Generation: "generation"}, Root: "/workspaces/fixture", ReceivingReceipt: "fixture-receipt"}
	good := map[string]string{"uuid": "worker", "generation": "generation", "cwd": b.Root, "observedAt": fixtureNow().Format(time.RFC3339Nano)}
	for _, field := range []string{"uuid", "generation", "cwd", "observedAt"} {
		changed := map[string]string{}
		for k, v := range good {
			changed[k] = v
		}
		changed[field] = "different"
		data, _ := json.Marshal(changed)
		if _, err := decodeCurrentWorker(data, b, fixtureNow()); err == nil {
			t.Fatalf("accepted changed %s", field)
		}
	}
	data, _ := json.Marshal(good)
	got, err := decodeCurrentWorker(data, b, fixtureNow())
	if err != nil || got.ObservedAt != good["observedAt"] {
		t.Fatal("valid guest read lost source time", err)
	}
}

func TestCollectorKeepsHealthyWorkerWhenOtherBindingCannotPublish(t *testing.T) {
	for _, cleanup := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "cleanup"}[cleanup], func(t *testing.T) {
			data, err := os.ReadFile(currentPublicationFixturePath(t))
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			json.Unmarshal(data, &doc)
			for _, field := range []string{"coverage", "currentWorkers", "placements"} {
				raw, _ := json.Marshal(fixtureEntry(doc, field))
				var entry map[string]any
				json.Unmarshal(raw, &entry)
				entry["station"] = "slow-node"
				doc[field] = append(doc[field].([]any), entry)
			}
			data, _ = json.Marshal(doc)
			initial, err := parsePublication(data, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			bindings := []currentWorkerBinding{}
			for _, name := range []string{"fixture-node", "slow-node"} {
				for _, worker := range initial.workers {
					if worker.Station == name {
						bindings = append(bindings, currentWorkerBinding{WorkerIdentity: worker.WorkerIdentity})
					}
				}
			}
			healthyWritten := make(chan struct{})
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			read := func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
				if b.Station == "slow-node" {
					<-healthyWritten
					if cleanup {
						return CurrentWorker{}, errPublicationCleanup
					}
					<-ctx.Done()
					return CurrentWorker{}, ctx.Err()
				}
				return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReceiptRef: "healthy-guest-read"}, nil
			}
			write := func(ctx context.Context, u workerUpdate) (*publication, error) {
				if len(u.Invalidations) > 0 {
					if cleanup {
						return nil, errPublicationCleanup
					}
					return nil, ctx.Err()
				}
				updated, err := mergeWorkerUpdate(data, u, time.Now())
				if err != nil {
					return nil, err
				}
				value, err := parsePublication(updated, time.Now())
				close(healthyWritten)
				return value, err
			}
			source := &publicationSource{staleAfter: time.Minute, run: func(ctx context.Context, emit func(*publication, error)) error {
				emit(initial, nil)
				return refreshWorkerPublication(ctx, initial, bindings, time.Second, read, write, emit)
			}}
			var last View
			healthySeen := false
			err = collect(ctx, []Station{{Name: "fixture-node"}, {Name: "slow-node"}}, func(ctx context.Context, s Station) Row { <-ctx.Done(); return emptyRow(s.Name) }, time.Now, func(v View) error {
				last = v
				for _, row := range v.Stations {
					if row.Name == "fixture-node" && row.Assignments.State == "current" {
						healthySeen = true
					}
				}
				return nil
			}, source)
			if cleanup && !errors.Is(err, errPublicationCleanup) {
				t.Fatalf("cleanup failure not returned: %v", err)
			}
			if !healthySeen {
				t.Fatal("healthy update never delivered")
			}
			for _, row := range last.Stations {
				if row.Name == "fixture-node" && row.Assignments.State != "current" {
					t.Fatal("deadline erased healthy binding")
				}
				if row.Name == "slow-node" && row.Assignments.State != "unknown" {
					t.Fatal("failed binding retained old verification")
				}
			}
			if cleanup && last.Complete {
				t.Fatal("real cleanup failure marked complete")
			}
		})
	}
}

func TestLaterHealthyMergeCannotRestoreQuarantinedBinding(t *testing.T) {
	data, err := os.ReadFile(currentPublicationFixturePath(t))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(data, &doc)
	for _, field := range []string{"coverage", "currentWorkers", "placements"} {
		raw, _ := json.Marshal(fixtureEntry(doc, field))
		var entry map[string]any
		json.Unmarshal(raw, &entry)
		entry["station"] = "failed-node"
		doc[field] = append(doc[field].([]any), entry)
	}
	data, _ = json.Marshal(doc)
	initial, err := parsePublication(data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	bindings := []currentWorkerBinding{}
	for _, worker := range initial.workers {
		bindings = append(bindings, currentWorkerBinding{WorkerIdentity: worker.WorkerIdentity})
	}
	invalidationFailed := make(chan struct{})
	failure := errors.New("write unavailable")
	read := func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
		if b.Station == "failed-node" {
			return CurrentWorker{}, failure
		}
		<-invalidationFailed
		return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReceiptRef: "healthy"}, nil
	}
	write := func(ctx context.Context, u workerUpdate) (*publication, error) {
		if len(u.Invalidations) > 0 {
			close(invalidationFailed)
			return nil, failure
		}
		updated, err := mergeWorkerUpdate(data, u, time.Now())
		if err != nil {
			return nil, err
		}
		return parsePublication(updated, time.Now())
	}
	var last *publication
	err = refreshWorkerPublication(context.Background(), initial, bindings, time.Second, read, write, func(p *publication, _ error) { last = p })
	if !errors.Is(err, failure) {
		t.Fatal("write failure lost")
	}
	if row := last.apply(emptyRow("failed-node"), time.Now(), time.Minute); row.Assignments.State != "unknown" {
		t.Fatal("later healthy merge restored failed route from stable file")
	}
	if row := last.apply(emptyRow("fixture-node"), time.Now(), time.Minute); row.Assignments.State != "current" {
		t.Fatal("healthy route lost")
	}
}

func TestWorkerRoutesDeliverIndependentlyAndSettle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	slowStarted := make(chan struct{})
	slowSettled := make(chan struct{})
	updates := make(chan workerUpdate, 2)
	done := make(chan error, 1)
	bindings := []currentWorkerBinding{{WorkerIdentity: WorkerIdentity{Station: "slow"}}, {WorkerIdentity: WorkerIdentity{Station: "fast"}}}
	read := func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
		if b.Station == "slow" {
			close(slowStarted)
			<-ctx.Done()
			close(slowSettled)
			return CurrentWorker{}, ctx.Err()
		}
		<-slowStarted
		return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano)}, nil
	}
	go func() {
		done <- observeCurrentWorkers(ctx, bindings, time.Second, read, func(u workerUpdate) error { updates <- u; return nil })
	}()
	select {
	case u := <-updates:
		if len(u.Workers) != 1 || u.Workers[0].Station != "fast" {
			t.Fatal("healthy route withheld")
		}
	case <-time.After(time.Second):
		t.Fatal("healthy route blocked")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("routes did not join")
	}
	select {
	case <-slowSettled:
	default:
		t.Fatal("reported completion before child reader settled")
	}
	failed := <-updates
	if len(failed.Invalidations) != 1 || failed.Invalidations[0].Station != "slow" || failed.InvalidateBefore == "" {
		t.Fatal("failed route did not invalidate exact pin")
	}
	err := observeCurrentWorkers(context.Background(), bindings[:1], time.Second, func(context.Context, currentWorkerBinding) (CurrentWorker, error) {
		return CurrentWorker{}, errPublicationCleanup
	}, func(workerUpdate) error { return nil })
	if !errors.Is(err, errPublicationCleanup) {
		t.Fatal("cleanup failure swallowed")
	}
}

func TestWorkerMergePreservesWithdrawalsAndIndependentTimes(t *testing.T) {
	fixture := publicationFixture(t)
	data, _ := json.Marshal(fixture)
	var old CurrentWorker
	raw, _ := json.Marshal(fixtureEntry(fixture, "currentWorkers"))
	json.Unmarshal(raw, &old)
	terminal := publicationFixture(t)
	terminal["withdrawals"] = []any{map[string]any{"station": old.Station, "slot": old.Slot, "workerUuid": old.UUID, "workerGeneration": old.Generation, "requestRef": "fixture-request", "effectiveAt": "2026-12-03T12:00:01Z", "disposition": "ended", "receiptRef": "terminal"}}
	decisions, _ := json.Marshal(terminal)
	ended, err := mergeWorkerUpdate(data, workerUpdate{Decisions: decisions}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	old.ObservedAt = fixtureNow().Format(time.RFC3339Nano)
	refreshed, err := mergeWorkerUpdate(ended, workerUpdate{Workers: []CurrentWorker{old}}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(refreshed, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow(old.Station), fixtureNow(), time.Minute)
	if row.Assignments.State != "unknown" || row.Activity.State != "unknown" || row.Availability.State != "current" {
		t.Fatal("late worker sample revived ended allocation or erased independent fit")
	}
	var after map[string]any
	json.Unmarshal(refreshed, &after)
	if fixtureEntry(after, "placements")["observedAt"] != fixtureEntry(fixture, "placements")["observedAt"] || fixtureEntry(after, "activities")["observedAt"] != fixtureEntry(fixture, "activities")["observedAt"] {
		t.Fatal("worker refresh retimed independent evidence")
	}
	newer := fixtureNow().Add(time.Second)
	old.ObservedAt = newer.Format(time.RFC3339Nano)
	refreshed, err = mergeWorkerUpdate(refreshed, workerUpdate{Workers: []CurrentWorker{old}}, newer)
	if err != nil {
		t.Fatal(err)
	}
	refreshed, err = mergeWorkerUpdate(refreshed, workerUpdate{Invalidations: []WorkerIdentity{old.WorkerIdentity}, InvalidateBefore: fixtureNow().Format(time.RFC3339Nano)}, newer)
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(refreshed, &after)
	if len(after["currentWorkers"].([]any)) != 1 {
		t.Fatal("late failed read erased a newer observation")
	}
}
