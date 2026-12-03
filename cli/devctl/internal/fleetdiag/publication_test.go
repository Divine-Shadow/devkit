package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func publicationFixture(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile("testdata/publication-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err = json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}
func fixtureEntry(v map[string]any, field string) map[string]any {
	return v[field].([]any)[0].(map[string]any)
}
func fixtureNow() time.Time { return time.Date(2026, 12, 3, 12, 0, 5, 0, time.UTC) }
func applyFixture(t *testing.T, v map[string]any) Row {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	row := emptyRow("fixture-node")
	row.ConfiguredSSH.Outcome = "timeout"
	return p.apply(row, fixtureNow(), time.Minute)
}

func TestPublicationProvidesIndependentBoundReadings(t *testing.T) {
	row := applyFixture(t, publicationFixture(t))
	if row.Assignments.State != "current" || row.Activity.State != "current" || row.Availability.State != "current" || row.ConfiguredSSH.Outcome != "timeout" || row.HostObservation.State != "unknown" {
		t.Fatalf("independent readings conflated: %+v", row)
	}
	assignments := row.Assignments.Value.(AssignmentSet)
	if len(assignments.Placements) != 1 || assignments.Placements[0].TicketIDs[0] != "bsp-fixture" || assignments.Coverage != "partial" {
		t.Fatalf("assignment lost: %+v", assignments)
	}
	if row.Activity.Value.(ActivitySet).Observations[0].Status != "inProgress" {
		t.Fatal("live bound turn status lost")
	}
	var out bytes.Buffer
	if err := renderTerminal(&out, View{Stations: []Row{row}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"bsp-fixture", "native turn inProgress", "fixture-workload fits", "partial"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("terminal omits useful %q", want)
		}
	}
}

func TestPublicationGenerationAndActorBindingFailuresStayUnknown(t *testing.T) {
	for _, field := range []string{"workerGeneration", "workerUuid"} {
		v := publicationFixture(t)
		fixtureEntry(v, "currentWorkers")[field] = "replacement"
		row := applyFixture(t, v)
		if row.Assignments.State != "unknown" || row.Activity.State != "unknown" || row.Availability.State != "unknown" {
			t.Fatalf("old incarnation survived %s: %+v", field, row)
		}
	}
	for _, field := range []string{"workerGeneration", "requestRef", "threadId", "turnId", "target", "provider", "readBindingRef"} {
		v := publicationFixture(t)
		fixtureEntry(v, "activities")[field] = "unbound"
		row := applyFixture(t, v)
		if row.Activity.State != "unknown" || row.Assignments.State != "current" || row.Availability.State != "current" {
			t.Fatalf("actor mismatch affected wrong fields %s: %+v", field, row)
		}
	}
	v := publicationFixture(t)
	delete(fixtureEntry(v, "placements"), "activityTarget")
	if row := applyFixture(t, v); row.Activity.State != "unknown" || row.Assignments.State != "current" {
		t.Fatal("invented native binding from owner thread")
	}
}

func TestPublicationWithdrawalsAreExactAndNeverRevive(t *testing.T) {
	v := publicationFixture(t)
	withdrawal := map[string]any{"station": "fixture-node", "slot": "1", "workerUuid": "fixture-worker", "workerGeneration": "fixture-generation", "requestRef": "fixture-request", "effectiveAt": "2026-12-01T00:00:00Z", "disposition": "ended", "receiptRef": "fixture-terminal"}
	v["withdrawals"] = []any{withdrawal}
	row := applyFixture(t, v)
	if row.Assignments.State != "unknown" || row.Activity.State != "unknown" || row.Availability.State != "current" {
		t.Fatal("terminal revived or manufactured release/fit")
	}
	withdrawal["requestRef"] = "another-attempt"
	if row = applyFixture(t, v); row.Assignments.State != "current" || row.Activity.State != "current" {
		t.Fatal("withdrawal invalidated another allocation")
	}
	withdrawal["requestRef"] = "fixture-request"
	fixtureEntry(v, "currentWorkers")["workerGeneration"] = "new-generation"
	fixtureEntry(v, "placements")["workerGeneration"] = "new-generation"
	fixtureEntry(v, "placements")["requestRef"] = "new-attempt"
	row = applyFixture(t, v)
	if row.Assignments.State != "current" || row.Activity.State != "unknown" {
		t.Fatal("replacement inherited old activity or old withdrawal")
	}
}

func TestPublicationSourceFailuresAndTimesAreIndependent(t *testing.T) {
	v := publicationFixture(t)
	v["activities"] = "malformed provider source"
	row := applyFixture(t, v)
	if row.Activity.State != "unknown" || row.Assignments.State != "current" || row.Availability.State != "current" {
		t.Fatal("one source erased other fields")
	}
	v = publicationFixture(t)
	fixtureEntry(v, "activities")["observedAt"] = "2026-12-03T11:00:00Z"
	row = applyFixture(t, v)
	if row.Activity.State != "stale" || row.Assignments.State != "current" || row.Availability.State != "current" {
		t.Fatal("export time renewed stale actor observation")
	}
	v = publicationFixture(t)
	fixtureEntry(v, "placements")["observedAt"] = "2026-12-03T11:00:00Z"
	row = applyFixture(t, v)
	if row.Assignments.State != "current" || row.Activity.State != "current" || row.Availability.State != "current" || row.Assignments.SampledAt.Format(time.RFC3339) != "2026-12-03T11:00:00Z" || row.Assignments.VerifiedAt == nil {
		t.Fatal("durable decision expired or its original time was rewritten")
	}
	v = publicationFixture(t)
	fixtureEntry(v, "activities")["observedAt"] = "2026-12-04T00:00:00Z"
	row = applyFixture(t, v)
	if row.Activity.State != "unknown" || row.Assignments.State != "current" {
		t.Fatal("future status accepted")
	}
	v = publicationFixture(t)
	fixtureEntry(v, "activities")["status"] = "completed"
	row = applyFixture(t, v)
	if row.Activity.State != "current" || row.Assignments.State != "current" || row.Availability.Value.(FitSet).Observations[0].Fit != "fits" {
		t.Fatal("completed turn implicitly released assignment or rewrote scoped fit")
	}
}

func TestPreparedPublicationExpiresFromRetainedSourceTime(t *testing.T) {
	v := publicationFixture(t)
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	fresh := p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
	old := p.apply(emptyRow("fixture-node"), fixtureNow().Add(2*time.Minute), time.Minute)
	if fresh.Assignments.State != "current" || old.Assignments.State != "stale" || old.Activity.State != "stale" || old.Availability.State != "stale" || !fresh.Assignments.SampledAt.Equal(*old.Assignments.SampledAt) {
		t.Fatal("cached render renewed source time instead of expiring it")
	}
}

func TestFreshActivityAndFitAreIndependentOfExpiredIdentities(t *testing.T) {
	v := publicationFixture(t)
	delete(fixtureEntry(v, "placements")["activityTarget"].(map[string]any), "turnId")
	for _, field := range []string{"activities", "availability"} {
		old := fixtureEntry(v, field)
		raw, _ := json.Marshal(old)
		var fresh map[string]any
		json.Unmarshal(raw, &fresh)
		old["observedAt"] = "2026-12-03T11:00:00Z"
		if field == "activities" {
			fresh["turnId"] = "fresh-turn"
		} else {
			fresh["workload"] = "fresh-workload"
			fresh["scope"] = "fresh-demand"
		}
		v[field] = append(v[field].([]any), fresh)
	}
	data, _ := json.Marshal(v)
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
	if row.Activity.State != "current" || row.Availability.State != "current" {
		t.Fatal("expired identity poisoned fresh observation")
	}
	activity := row.Activity.Value.(ActivitySet)
	fit := row.Availability.Value.(FitSet)
	if len(activity.Observations) != 1 || activity.Observations[0].TurnID != "fresh-turn" || len(activity.StaleObservations) != 1 || len(fit.Observations) != 1 || fit.Observations[0].Workload != "fresh-workload" || len(fit.StaleObservations) != 1 {
		t.Fatal("fresh and historical evidence not separated")
	}
	later := p.apply(emptyRow("fixture-node"), fixtureNow().Add(2*time.Minute), time.Minute)
	if later.Activity.State != "stale" || later.Availability.State != "stale" || len(later.Activity.Value.(ActivitySet).Observations) != 0 || len(later.Activity.Value.(ActivitySet).StaleObservations) != 2 {
		t.Fatal("cached source-time boundary failed to expire current subset")
	}
}

func TestPublicationIndexKeepsStationsIndependent(t *testing.T) {
	v := publicationFixture(t)
	v["coverage"] = append(v["coverage"].([]any), map[string]any{"station": "other-node", "assignments": "partial", "activity": "partial", "availability": "partial"})
	for _, field := range []string{"currentWorkers", "placements", "activities", "availability"} {
		data, err := json.Marshal(fixtureEntry(v, field))
		if err != nil {
			t.Fatal(err)
		}
		var entry map[string]any
		if err = json.Unmarshal(data, &entry); err != nil {
			t.Fatal(err)
		}
		entry["station"], entry["slot"], entry["workerUuid"], entry["workerGeneration"] = "other-node", "2", "other-worker", "other-generation"
		if field == "placements" || field == "activities" {
			entry["requestRef"] = "other-request"
		}
		if field == "placements" {
			entry["ticketIds"] = []any{"bsp-other"}
			target := entry["activityTarget"].(map[string]any)
			target["threadId"], target["turnId"], target["target"], target["readBindingRef"] = "other-thread", "other-turn", "other-target", "other-read"
		}
		if field == "activities" {
			entry["threadId"], entry["turnId"], entry["target"], entry["readBindingRef"], entry["status"] = "other-thread", "other-turn", "other-target", "other-read", "completed"
		}
		v[field] = append(v[field].([]any), entry)
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	first := p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
	second := p.apply(emptyRow("other-node"), fixtureNow(), time.Minute)
	if first.Assignments.Value.(AssignmentSet).Placements[0].TicketIDs[0] != "bsp-fixture" || second.Assignments.Value.(AssignmentSet).Placements[0].TicketIDs[0] != "bsp-other" || first.Activity.Value.(ActivitySet).Observations[0].Status != "inProgress" || second.Activity.Value.(ActivitySet).Observations[0].Status != "completed" {
		t.Fatal("indexed station fields crossed bindings")
	}
}

func TestPublicationPartialEmptyAndConflictingReceiving(t *testing.T) {
	v := publicationFixture(t)
	v["placements"] = []any{}
	row := applyFixture(t, v)
	if row.Assignments.State != "unknown" || row.Activity.State != "unknown" {
		t.Fatal("empty partial input invented no assignment or idle")
	}
	v = publicationFixture(t)
	other := map[string]any{"station": "fixture-node", "slot": "1", "workerUuid": "other-worker", "workerGeneration": "other-generation", "observedAt": "2026-12-03T12:00:00Z", "receiptRef": "other-receiving"}
	v["currentWorkers"] = append(v["currentWorkers"].([]any), other)
	row = applyFixture(t, v)
	if row.Assignments.State != "unknown" || row.Activity.State != "unknown" || row.Availability.State != "unknown" {
		t.Fatal("conflicting current receiving selected arbitrary winner")
	}
	v = publicationFixture(t)
	v["activities"] = append(v["activities"].([]any), fixtureEntry(v, "activities"))
	row = applyFixture(t, v)
	if row.Activity.State != "unknown" || row.Assignments.State != "current" {
		t.Fatal("duplicate actor observation selected arbitrary winner")
	}
}

func TestPublicationAvailableBeforeSlowTelemetrySettles(t *testing.T) {
	data, err := os.ReadFile("testdata/publication-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	frames := make(chan View, 4)
	fetch := func(ctx context.Context, s Station) Row { <-ctx.Done(); return emptyRow(s.Name) }
	emit := publicationEmitter(func(v View) error { frames <- v; return nil }, p, nil, time.Minute)
	go func() { done <- Collect(ctx, []Station{{Name: "fixture-node"}}, fetch, fixtureNow, emit) }()
	select {
	case v := <-frames:
		if v.Complete || v.Stations[0].Assignments.State != "current" || v.Stations[0].Activity.State != "current" {
			t.Fatal("publication waited for offline telemetry")
		}
	case <-time.After(time.Second):
		t.Fatal("initial view blocked")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("collection did not settle")
	}
}

func TestPublicationBoundedFileAndUnavailableOptionalSource(t *testing.T) {
	path := filepath.Join(t.TempDir(), "projection.json")
	if _, err := readPublicationCommand(context.Background(), publicationTestCommand(path, "", "")); err == nil {
		t.Fatal("missing publication accepted")
	}
	if _, err := readPublicationCommand(context.Background(), publicationTestCommand(filepath.Dir(path), "", "")); err == nil {
		t.Fatal("directory accepted as data")
	}
	if _, err := parsePublication(bytes.Repeat([]byte("x"), publicationLimit+1), fixtureNow()); err == nil {
		t.Fatal("unbounded publication accepted")
	}
	row := emptyRow("fixture-node")
	row.Memory = Reading{State: "current", Value: Memory{AvailableBytes: 42}}
	var got View
	emit := publicationEmitter(func(v View) error { got = v; return nil }, nil, errors.New("unavailable"), time.Minute)
	if err := emit(View{Stations: []Row{row}}); err != nil {
		t.Fatal(err)
	}
	if got.Stations[0].Memory.State != "current" || got.Stations[0].Assignments.State != "unknown" {
		t.Fatal("optional failure erased telemetry")
	}
}
