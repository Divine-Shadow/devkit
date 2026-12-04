package fleetdiag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func profileExport(t *testing.T, now time.Time, rows []PublishedResourceProfile, floors []ResourceProfileRetirement) []byte {
	t.Helper()
	if rows == nil {
		rows = []PublishedResourceProfile{}
	}
	if floors == nil {
		floors = []ResourceProfileRetirement{}
	}
	doc := publicationFixture(t)
	doc["generatedAt"] = now.Format(time.RFC3339Nano)
	doc["resourceProfiles"] = rows
	doc["resourceProfileRetirements"] = floors
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func fixtureRetirement(r PublishedResourceProfile, through uint64, now time.Time) ResourceProfileRetirement {
	return ResourceProfileRetirement{NamespaceRef: r.NamespaceRef, OwnerRef: r.OwnerRef, Scope: r.Scope.orderScope(), ThroughSequence: through, DecisionAt: now.Format(time.RFC3339Nano), SourceObservedAt: now.Format(time.RFC3339Nano), PublicReceiptRef: "fixture-closed-through-receipt"}
}
func TestProfileRetirementCompactsSequentialEndsWithLongLivedException(t *testing.T) {
	now := fixtureNow()
	live := fixtureProfile(now, "running")
	data := profileExport(t, now, []PublishedResourceProfile{live}, []ResourceProfileRetirement{})
	var floor ResourceProfileRetirement
	for serial := uint64(2); serial <= 140; serial++ {
		now = now.Add(time.Second)
		if serial == 77 {
			continue
		}
		end := fixtureProfile(now, "ended")
		end.PhaseSequence = serial
		end.ProfileRef = profileOriginRef(end.NamespaceRef, serial)
		floor = fixtureRetirement(live, serial, now)
		floor.Outstanding = []ResourceProfileException{profileException(live)}
		input := profileExport(t, now, []PublishedResourceProfile{end}, []ResourceProfileRetirement{floor})
		next, err := mergeWorkerUpdate(data, workerUpdate{Decisions: input}, now)
		if err != nil {
			t.Fatalf("phase %d: %v", serial, err)
		}
		data = next
		raw, _, _ := optionalProfileField(data, "resourceProfiles")
		rows, rejected, err := readResourceProfiles(raw, now)
		if err != nil || rejected != 0 || len(rows) != 1 || rows[0].ProfileRef != live.ProfileRef {
			t.Fatal("compaction lost outstanding phase or accumulated terminal history")
		}
	}
	for _, serial := range []uint64{2, 100} {
		retry := fixtureProfile(now, "running")
		retry.PhaseSequence = serial
		retry.ProfileRef = profileOriginRef(retry.NamespaceRef, serial)
		if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{retry}, nil)}, now.Add(time.Second)); err == nil {
			t.Fatal("seen old phase revived in fresh export")
		}
	}
	unseen := fixtureProfile(now, "running")
	unseen.PhaseSequence = 77
	unseen.ProfileRef = profileOriginRef(unseen.NamespaceRef, 77)
	if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{unseen}, nil)}, now.Add(time.Second)); err == nil {
		t.Fatal("unseen old phase revived")
	}
	forged := floor
	forged.DecisionAt = now.Add(time.Second).Format(time.RFC3339Nano)
	forged.SourceObservedAt = forged.DecisionAt
	forged.Outstanding = append(append([]ResourceProfileException{}, floor.Outstanding...), profileException(unseen))
	if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{unseen}, []ResourceProfileRetirement{forged})}, now.Add(time.Second)); err == nil {
		t.Fatal("new pre-floor exception introduced")
	}
	// A genuine terminal removes only its exact outstanding exception.
	ended := live
	ended.State = "ended"
	ended.DecisionAt = now.Add(time.Second).Format(time.RFC3339Nano)
	ended.SourceObservedAt = ended.DecisionAt
	settled, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{ended}, nil)}, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	raw, _, _ := optionalProfileField(settled, "resourceProfileRetirements")
	floors, err := readProfileRetirements(raw, now.Add(time.Second))
	if err != nil || len(floors) != 1 || len(floors[0].Outstanding) != 0 {
		t.Fatal("accepted end did not retire exception")
	}
	if _, err = mergeWorkerUpdate(settled, workerUpdate{Decisions: profileExport(t, now.Add(2*time.Second), []PublishedResourceProfile{live}, nil)}, now.Add(2*time.Second)); err == nil {
		t.Fatal("ended exception revived")
	}
}
func TestProfileRetirementCannotEraseUnresolvedOrRetargetScope(t *testing.T) {
	now := fixtureNow()
	live := fixtureProfile(now, "running")
	live.State = "unknown"
	data := profileExport(t, now, []PublishedResourceProfile{live}, nil)
	floor := fixtureRetirement(live, 100, now.Add(time.Second))
	if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), nil, []ResourceProfileRetirement{floor})}, now.Add(time.Second)); err == nil {
		t.Fatal("unresolved phase erased by floor")
	}
	floor.Outstanding = []ResourceProfileException{profileException(live)}
	data, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), nil, []ResourceProfileRetirement{floor})}, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"regression", "scope", "future", "old-decision", "exception-missing", "namespace-reset"} {
		next := floor
		next.DecisionAt = now.Add(2 * time.Second).Format(time.RFC3339Nano)
		next.SourceObservedAt = next.DecisionAt
		switch kind {
		case "namespace-reset":
			next.NamespaceRef = "fixture-reset"
		case "regression":
			next.ThroughSequence = 99
		case "scope":
			next.Scope.PairedWindowsPoolRef = "wrong-pool"
		case "future":
			next.DecisionAt = "2099-01-01T00:00:00Z"
			next.SourceObservedAt = next.DecisionAt
		case "old-decision":
			next.ThroughSequence = 101
			next.DecisionAt = now.Add(-time.Hour).Format(time.RFC3339Nano)
		case "exception-missing":
			next.Outstanding = nil
		}
		if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(2*time.Second), nil, []ResourceProfileRetirement{next})}, now.Add(2*time.Second)); err == nil {
			t.Fatalf("retirement accepted %s", kind)
		}
	}
	// Mutable lifecycle clocks do not move immutable ordering origin beyond a floor.
	changed := live
	changed.PhaseSequence = 101
	changed.DecisionAt = now.Add(2 * time.Second).Format(time.RFC3339Nano)
	if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(2*time.Second), []PublishedResourceProfile{changed}, nil)}, now.Add(2*time.Second)); err == nil {
		t.Fatal("immutable phase origin changed")
	}
}
func TestProfileOutstandingOverflowPreservesPublishedFile(t *testing.T) {
	now := fixtureNow()
	rows := []PublishedResourceProfile{}
	for i := 1; i <= resourceProfileLimit; i++ {
		r := fixtureProfile(now, "running")
		r.PhaseSequence = uint64(i)
		r.ProfileRef = profileOriginRef(r.NamespaceRef, r.PhaseSequence)
		rows = append(rows, r)
	}
	data := profileExport(t, now, rows, nil)
	extra := fixtureProfile(now, "running")
	extra.PhaseSequence = 129
	extra.ProfileRef = profileOriginRef(extra.NamespaceRef, 129)
	path := t.TempDir() + "/publication.json"
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code := updatePublicationFile(path, &output, func(current []byte) ([]byte, error) {
		return mergeWorkerUpdate(current, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{extra}, nil)}, now.Add(time.Second))
	})
	after, err := os.ReadFile(path)
	if err != nil || code == 0 || !bytes.Equal(after, data) {
		t.Fatal("outstanding overflow evicted issued truth or replaced last-good file")
	}
}

func TestProfileNamespaceConflictBeforeFirstFloorPreservesLastGood(t *testing.T) {
	now := fixtureNow()
	live := fixtureProfile(now, "running")
	data := profileExport(t, now, []PublishedResourceProfile{live}, nil)
	conflicting := fixtureProfile(now, "running")
	conflicting.NamespaceRef = "fixture-second-namespace"
	conflicting.PhaseSequence = 2
	conflicting.ProfileRef = profileOriginRef(conflicting.NamespaceRef, 2)
	path := t.TempDir() + "/publication.json"
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code := updatePublicationFile(path, &output, func(current []byte) ([]byte, error) {
		return mergeWorkerUpdate(current, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{conflicting}, nil)}, now.Add(time.Second))
	})
	after, err := os.ReadFile(path)
	if err != nil || code == 0 || !bytes.Equal(after, data) {
		t.Fatal("namespace conflict without floor hid issued phase or replaced last-good publication")
	}
}

func TestWorkerReplacementUsesOneStableRetirementDomain(t *testing.T) {
	now := fixtureNow()
	data := profileExport(t, now, nil, nil)
	slot := "1"
	var last PublishedResourceProfile
	for serial := uint64(1); serial <= 140; serial++ {
		now = now.Add(time.Second)
		r := fixtureProfile(now, "running")
		r.Scope.Kind = "worker"
		r.Scope.Slot = &slot
		uuid, generation := fmt.Sprintf("fixture-worker-%d", serial), fmt.Sprintf("fixture-generation-%d", serial)
		r.Scope.WorkerUUID = &uuid
		r.Scope.WorkerGeneration = &generation
		r.PhaseSequence = serial
		r.ProfileRef = profileOriginRef(r.NamespaceRef, serial)
		var err error
		data, err = mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now, []PublishedResourceProfile{r}, nil)}, now)
		if err != nil {
			t.Fatalf("replacement %d: %v", serial, err)
		}
		now = now.Add(time.Second)
		r.State = "ended"
		r.DecisionAt = now.Format(time.RFC3339Nano)
		r.SourceObservedAt = r.DecisionAt
		floor := fixtureRetirement(r, serial, now)
		data, err = mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now, []PublishedResourceProfile{r}, []ResourceProfileRetirement{floor})}, now)
		if err != nil {
			t.Fatal(err)
		}
		raw, _, _ := optionalProfileField(data, "resourceProfileRetirements")
		floors, err := readProfileRetirements(raw, now)
		if err != nil || len(floors) != 1 || floors[0].ThroughSequence != serial {
			t.Fatal("worker churn grew permanent retirement state")
		}
		last = r
	}
	reused := last
	reused.State = "running"
	reused.PhaseSequence++
	reused.DecisionAt = now.Add(time.Second).Format(time.RFC3339Nano)
	if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{reused}, nil)}, now.Add(time.Second)); err == nil {
		t.Fatal("old profileRef reused at a later sequence")
	}
	reused.ProfileRef = profileOriginRef(reused.NamespaceRef, reused.PhaseSequence)
	if reused.ProfileRef == last.ProfileRef {
		t.Fatal("different origin retained old public lifecycle key")
	}
	if _, err := mergeWorkerUpdate(data, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{reused}, nil)}, now.Add(time.Second)); err != nil {
		t.Fatal("new valid phase origin rejected", err)
	}
}

func TestOpaqueWorkerSlotsCanEnterAndRetireSameDomain(t *testing.T) {
	now := fixtureNow()
	for _, slot := range []string{"slot 1", strings.Repeat("s", 129)} {
		r := fixtureProfile(now, "ended")
		r.Scope.Kind = "worker"
		r.Scope.Slot = &slot
		uuid, generation := "fixture-worker", "fixture-generation"
		r.Scope.WorkerUUID = &uuid
		r.Scope.WorkerGeneration = &generation
		if !r.valid(now) {
			t.Fatal("supported opaque worker slot rejected at phase")
		}
		floor := fixtureRetirement(r, 1, now)
		raw, _ := json.Marshal([]ResourceProfileRetirement{floor})
		if _, err := readProfileRetirements(raw, now); err != nil {
			t.Fatal("phase-valid opaque slot cannot retire", err)
		}
		if _, err := mergeWorkerUpdate(profileExport(t, now, nil, nil), workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{r}, []ResourceProfileRetirement{floor})}, now.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
	}
}
func TestDocumentedResourceProfileExampleIsCanonical(t *testing.T) {
	doc, err := os.ReadFile("../../../../kit/docs/fleet-resource-profiles.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(doc), "\r\n", "\n")
	start := strings.Index(text, "```json\n")
	if start < 0 {
		t.Fatal("no documented JSON example")
	}
	text = text[start+len("```json\n"):]
	end := strings.Index(text, "```")
	if end < 0 {
		t.Fatal("unterminated JSON example")
	}
	raw, present, err := optionalProfileField([]byte(text[:end]), "resourceProfiles")
	if err != nil || !present {
		t.Fatal("invalid documented profile envelope", err)
	}
	rows, rejected, err := readResourceProfiles(raw, fixtureNow())
	if err != nil || rejected != 0 || len(rows) != 1 {
		t.Fatal("documented example is not accepted canonical wire data", err)
	}
}

func TestNamespaceCannotMoveToAnotherDomainBeforeOrAfterRetirement(t *testing.T) {
	now := fixtureNow()
	live := fixtureProfile(now, "running")
	initial := profileExport(t, now, []PublishedResourceProfile{live}, nil)
	moved := live
	moved.PhaseSequence = 2
	moved.ProfileRef = profileOriginRef(moved.NamespaceRef, 2)
	moved.Scope.LinuxPhysicalPoolRef = "fixture-other-physical-pool"
	update := workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{moved}, nil)}
	if _, err := mergeWorkerUpdate(initial, update, now.Add(time.Second)); err == nil {
		t.Fatal("namespace retargeted before any floor")
	}
	ended := live
	ended.State = "ended"
	ended.DecisionAt = now.Add(time.Second).Format(time.RFC3339Nano)
	ended.SourceObservedAt = ended.DecisionAt
	floor := fixtureRetirement(ended, 1, now.Add(time.Second))
	retired, err := mergeWorkerUpdate(initial, workerUpdate{Decisions: profileExport(t, now.Add(time.Second), []PublishedResourceProfile{ended}, []ResourceProfileRetirement{floor})}, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	update.Decisions = profileExport(t, now.Add(2*time.Second), []PublishedResourceProfile{moved}, nil)
	if _, err := mergeWorkerUpdate(retired, update, now.Add(2*time.Second)); err == nil {
		t.Fatal("namespace retargeted after terminal compaction")
	}
}
