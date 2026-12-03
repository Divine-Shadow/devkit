package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func updateTestCommand(path string, update workerUpdate) *exec.Cmd {
	cmd := publicationTestCommand(path, "", "")
	cmd.Env = append(cmd.Env, "FLEET_TEST_PUBLICATION_UPDATE=1")
	data, _ := json.Marshal(update)
	cmd.Stdin = bytes.NewReader(data)
	return cmd
}
func terminalFixtureUpdate(t *testing.T, path string) (workerUpdate, workerUpdate) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err = json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	placement := fixtureEntry(doc, "placements")
	withdrawal := map[string]any{}
	for _, k := range []string{"station", "slot", "workerUuid", "workerGeneration", "requestRef"} {
		withdrawal[k] = placement[k]
	}
	withdrawal["effectiveAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	withdrawal["disposition"] = "ended"
	withdrawal["receiptRef"] = "real-test-terminal"
	doc["withdrawals"] = []any{withdrawal}
	decisions, _ := json.Marshal(doc)
	raw, _ := json.Marshal(fixtureEntry(doc, "currentWorkers"))
	var worker CurrentWorker
	json.Unmarshal(raw, &worker)
	worker.ObservedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return workerUpdate{Decisions: decisions}, workerUpdate{Workers: []CurrentWorker{worker}}
}
func assertEndedPublication(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), time.Now(), time.Minute)
	if row.Assignments.State != "unknown" || row.Activity.State != "unknown" || row.Availability.State != "current" {
		t.Fatalf("terminal lost or independent fit erased: %+v", row)
	}
}
func TestConcurrentPublisherAndObserverPreserveWithdrawal(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("supported Linux publication writer")
	}
	path := currentPublicationFixturePath(t)
	terminal, worker := terminalFixtureUpdate(t, path)
	start := make(chan struct{})
	failures := make(chan error, 2)
	var group sync.WaitGroup
	for _, update := range []workerUpdate{terminal, worker} {
		group.Add(1)
		go func(u workerUpdate) {
			defer group.Done()
			<-start
			_, err := readRegularBytesCommand(context.Background(), updateTestCommand(path, u))
			failures <- err
		}(update)
	}
	close(start)
	group.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	assertEndedPublication(t, path)
	// Replaying an accepted placement cannot erase its durable terminal.
	if _, err := readRegularBytesCommand(context.Background(), updateTestCommand(path, terminal)); err != nil {
		t.Fatal(err)
	}
	assertEndedPublication(t, path)
}
func TestPublicationCancellationBeforeAndAfterAtomicReplace(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("supported Linux publication writer")
	}
	path := currentPublicationFixturePath(t)
	terminal, worker := terminalFixtureUpdate(t, path)
	before, _ := os.ReadFile(path)
	unlock, err := lockPublication(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	_, err = readRegularBytesCommand(ctx, updateTestCommand(path, terminal))
	cancel()
	unlock()
	if err == nil {
		t.Fatal("blocked lock ignored cancellation")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(before, after) {
		t.Fatal("cancelled waiting writer changed publication")
	}
	signal := filepath.Join(t.TempDir(), "replaced")
	cmd := updateTestCommand(path, terminal)
	cmd.Env = append(cmd.Env, "FLEET_TEST_AFTER_REPLACE="+signal)
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := readRegularBytesCommand(ctx, cmd); done <- err }()
	deadline := time.After(2 * time.Second)
wait:
	for {
		select {
		case <-deadline:
			t.Fatal("writer did not replace")
		default:
			if _, err := os.Stat(signal); err == nil {
				break wait
			}
			time.Sleep(time.Millisecond)
		}
	}
	cancel()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("cancelled writer unexpectedly succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("writer cleanup did not settle")
	}
	assertEndedPublication(t, path)
	if _, err = readRegularBytesCommand(context.Background(), updateTestCommand(path, worker)); err != nil {
		t.Fatal(err)
	}
	assertEndedPublication(t, path)
}

func TestDelayedWorkerCannotCrossPersistedInvalidation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux shared writer")
	}
	path := currentPublicationFixturePath(t)
	_, worker := terminalFixtureUpdate(t, path)
	ready := filepath.Join(t.TempDir(), "ready")
	release := filepath.Join(t.TempDir(), "release")
	cmd := updateTestCommand(path, worker)
	cmd.Env = append(cmd.Env, "FLEET_TEST_PUBLICATION_READY="+ready, "FLEET_TEST_PUBLICATION_RELEASE="+release)
	done := make(chan error, 1)
	go func() { _, err := readRegularBytesCommand(context.Background(), cmd); done <- err }()
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delayed sample did not start")
		}
		time.Sleep(time.Millisecond)
	}
	invalid := workerUpdate{Invalidations: []WorkerIdentity{worker.Workers[0].WorkerIdentity}, InvalidateBefore: time.Now().UTC().Format(time.RFC3339Nano)}
	if _, err := readRegularBytesCommand(context.Background(), updateTestCommand(path, invalid)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	p, err := parsePublication(data, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if row := p.apply(emptyRow("fixture-node"), time.Now(), time.Minute); row.Assignments.State != "unknown" {
		t.Fatal("delayed sample resurrected invalidated incarnation")
	}
}

func TestOldSchedulerRetryPreservesNewerSourceScopes(t *testing.T) {
	old := publicationFixture(t)
	old["generatedAt"] = "2026-12-03T12:00:01Z"
	oldRaw, _ := json.Marshal(old)
	newer := publicationFixture(t)
	newer["generatedAt"] = "2026-12-03T12:00:04Z"
	fixtureEntry(newer, "placements")["observedAt"] = "2026-12-03T12:00:03Z"
	fixtureEntry(newer, "placements")["ticketIds"] = []any{"bsp-new"}
	fixtureEntry(newer, "activities")["observedAt"] = "2026-12-03T12:00:03Z"
	fixtureEntry(newer, "activities")["status"] = "completed"
	fixtureEntry(newer, "availability")["observedAt"] = "2026-12-03T12:00:03Z"
	fixtureEntry(newer, "availability")["fit"] = "does_not_fit"
	fixtureEntry(newer, "coverage")["activity"] = "none"
	newerRaw, _ := json.Marshal(newer)
	result, err := mergeWorkerUpdate(oldRaw, workerUpdate{Decisions: newerRaw}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	result, err = mergeWorkerUpdate(result, workerUpdate{Decisions: oldRaw}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(result, &doc)
	if fixtureEntry(doc, "placements")["ticketIds"].([]any)[0] != "bsp-new" || fixtureEntry(doc, "activities")["status"] != "completed" || fixtureEntry(doc, "availability")["fit"] != "does_not_fit" || fixtureEntry(doc, "coverage")["activity"] != "none" {
		t.Fatal("old retry regressed newer source")
	}
	// Even a newer export cannot retime an older provider observation.
	old["generatedAt"] = "2026-12-03T12:00:05Z"
	oldRaw, _ = json.Marshal(old)
	result, err = mergeWorkerUpdate(result, workerUpdate{Decisions: oldRaw}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	json.Unmarshal(result, &doc)
	if fixtureEntry(doc, "activities")["status"] != "completed" || fixtureEntry(doc, "availability")["fit"] != "does_not_fit" || fixtureEntry(doc, "placements")["ticketIds"].([]any)[0] != "bsp-new" {
		t.Fatal("new export replaced newer provider evidence with old row")
	}
}

func TestInvalidFutureRowsCannotPoisonValidRecovery(t *testing.T) {
	base := publicationFixture(t)
	base["generatedAt"] = "2026-12-03T12:00:00Z"
	data, _ := json.Marshal(base)
	invalid := publicationFixture(t)
	invalid["generatedAt"] = "2026-12-03T12:00:02Z"
	for _, field := range []string{"placements", "activities", "availability"} {
		fixtureEntry(invalid, field)["observedAt"] = "2099-01-01T00:00:00Z"
	}
	raw, _ := json.Marshal(invalid)
	data, err := mergeWorkerUpdate(data, workerUpdate{Decisions: raw}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	recovered := publicationFixture(t)
	recovered["generatedAt"] = "2026-12-03T12:00:04Z"
	for _, field := range []string{"placements", "activities", "availability"} {
		fixtureEntry(recovered, field)["observedAt"] = "2026-12-03T12:00:03Z"
	}
	fixtureEntry(recovered, "activities")["status"] = "completed"
	fixtureEntry(recovered, "availability")["fit"] = "does_not_fit"
	fixtureEntry(recovered, "placements")["ticketIds"] = []any{"bsp-recovered"}
	raw, _ = json.Marshal(recovered)
	data, err = mergeWorkerUpdate(data, workerUpdate{Decisions: raw}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
	if row.Assignments.State != "current" || row.Activity.State != "current" || row.Availability.State != "current" || row.Assignments.Value.(AssignmentSet).Placements[0].TicketIDs[0] != "bsp-recovered" || row.Activity.Value.(ActivitySet).Observations[0].Status != "completed" || row.Availability.Value.(FitSet).Observations[0].Fit != "does_not_fit" {
		t.Fatal("future data poisoned subsequent valid observations")
	}
}

func TestPublisherNormalizesOptionalTurnIdentity(t *testing.T) {
	base := publicationFixture(t)
	base["generatedAt"] = "2026-12-03T12:00:00Z"
	activity := fixtureEntry(base, "activities")
	activity["kind"] = "thread"
	activity["status"] = "active"
	delete(activity, "turnId")
	delete(fixtureEntry(base, "placements")["activityTarget"].(map[string]any), "turnId")
	data, _ := json.Marshal(base)
	activity["turnId"] = ""
	activity["status"] = "idle"
	activity["observedAt"] = "2026-12-03T12:00:03Z"
	base["generatedAt"] = "2026-12-03T12:00:04Z"
	raw, _ := json.Marshal(base)
	data, err := mergeWorkerUpdate(data, workerUpdate{Decisions: raw}, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
	if row.Activity.State != "current" {
		t.Fatal("omitted/empty optional turn suppressed valid activity")
	}
	rows := row.Activity.Value.(ActivitySet).Observations
	if len(rows) != 1 || rows[0].Status != "idle" {
		t.Fatal("typed activity identity was not normalized")
	}
}
