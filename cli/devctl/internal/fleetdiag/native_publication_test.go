package fleetdiag

import (
	"encoding/json"
	"testing"
	"time"
)

func nativePublicationFixture(t *testing.T) (map[string]json.RawMessage, nativeBindingInput, currentWorkerBinding) {
	t.Helper()
	base := publicationFixture(t)
	delete(fixtureEntry(base, "placements"), "activityTarget")
	base["activities"] = []any{}
	raw, _ := json.Marshal(base)
	var document map[string]json.RawMessage
	json.Unmarshal(raw, &document)
	association := nativeAssociationFixture()
	association.Target = "product-worker-1"
	input := nativeBindingInput{SchemaVersion: 1, Operation: "bind", Station: "fixture-node", Slot: "1", RequestRef: "fixture-request", Association: association, ObservedAt: "2026-12-03T12:00:01Z"}
	pin := currentWorkerBinding{WorkerIdentity: input.allocation().WorkerIdentity, Root: association.Root, WorkspaceID: association.WorkspaceID, NativeActivityExecutable: nativeFixtureExecutable}
	return document, input, pin
}
func nativeFixtureRow(t *testing.T, document map[string]json.RawMessage) Row {
	t.Helper()
	data, _ := json.Marshal(document)
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	pins := []currentWorkerBinding{}
	for _, row := range p.nativeBindings {
		pins = append(pins, currentWorkerBinding{WorkerIdentity: row.allocation().WorkerIdentity, Root: row.Association.Root, WorkspaceID: row.Association.WorkspaceID, NativeActivityExecutable: nativeFixtureExecutable})
	}
	return p.withNativePins(pins, fixtureNow()).apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
}
func nativeSampleFixture(input nativeBindingInput, status string) nativeReadRecord {
	pin := currentWorkerBinding{WorkerIdentity: input.allocation().WorkerIdentity, Root: input.Association.Root, WorkspaceID: input.Association.WorkspaceID, NativeActivityExecutable: nativeFixtureExecutable}
	return nativeReadRecord{Station: input.Station, Slot: input.Slot, RequestRef: input.RequestRef, Association: input.Association, Kind: "turn", Status: status, ObservedAt: "2026-12-03T12:00:02Z", ReaderBinding: nativePinBinding(pin)}
}

func TestNativeBindingIsInertUntilIndependentWorkerAndRead(t *testing.T) {
	document, input, pin := nativePublicationFixture(t)
	document["currentWorkers"] = json.RawMessage(`[]`)
	if err := mergeNativeBinding(document, input, &pin, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	if row := nativeFixtureRow(t, document); row.Activity.State != "unknown" {
		t.Fatal("association became activity without worker/read")
	}
	sample := nativeSampleFixture(input, "inProgress")
	row := nativeBindingRow{Station: input.Station, Slot: input.Slot, RequestRef: input.RequestRef, Association: input.Association, State: "bound", ObservedAt: input.ObservedAt}
	if err := mergeNativeRead(document, nativeReadUpdate{Binding: row, Sample: &sample, StaleSeconds: 60}, fixtureNow()); err == nil {
		t.Fatal("native read published without independent current worker")
	}
	base := publicationFixture(t)
	document["currentWorkers"], _ = json.Marshal(base["currentWorkers"])
	if err := mergeNativeRead(document, nativeReadUpdate{Binding: row, Sample: &sample, StaleSeconds: 60}, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	actual := nativeFixtureRow(t, document)
	if actual.Activity.State != "current" || actual.Assignments.State != "current" || actual.Activity.Value.(ActivitySet).Observations[0].TurnID != input.Association.TurnID {
		t.Fatal("independent native read did not join")
	}
}

func TestNativeExactRetirementOrderingAndNoRevival(t *testing.T) {
	document, input, pin := nativePublicationFixture(t)
	if err := mergeNativeBinding(document, input, &pin, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	retired := input
	retired.Operation = "retire"
	retired.Disposition = "ended"
	retired.ObservedAt = "2026-12-03T12:00:03Z"
	if err := mergeNativeBinding(document, retired, nil, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	if err := mergeNativeBinding(document, input, &pin, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	rows, _, _ := normalizeNativeBindings(document["nativeActivityBindings"], fixtureNow())
	if rows[input.allocation().key()].State != "ended" {
		t.Fatal("delayed bind revived exact retired association")
	}
	replacement := input
	replacement.Association.AssociatedAt = "2026-12-03T12:00:04Z"
	replacement.Association.TurnID = "replacement-turn"
	replacement.Association.ReadBindingRef = "replacement_read"
	replacement.ObservedAt = "2026-12-03T12:00:04Z"
	if err := mergeNativeBinding(document, replacement, &pin, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	if err := mergeNativeBinding(document, retired, nil, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	rows, _, _ = normalizeNativeBindings(document["nativeActivityBindings"], fixtureNow())
	got := rows[input.allocation().key()]
	if got.State != "bound" || got.Association != replacement.Association {
		t.Fatal("old terminal erased successor")
	}
	sample := nativeSampleFixture(input, "inProgress")
	old := nativeBindingRow{Station: input.Station, Slot: input.Slot, RequestRef: input.RequestRef, Association: input.Association, State: "bound", ObservedAt: input.ObservedAt}
	if err := mergeNativeRead(document, nativeReadUpdate{Binding: old, Sample: &sample, StaleSeconds: 60}, fixtureNow()); err == nil {
		t.Fatal("late reader wrote against replaced association")
	}
}

func TestNativeContradictionsAndExactWithdrawalsStayUnknown(t *testing.T) {
	for _, change := range []string{"root", "workspace", "worker", "withdrawal", "actor"} {
		t.Run(change, func(t *testing.T) {
			document, input, pin := nativePublicationFixture(t)
			switch change {
			case "root":
				pin.Root = "/different"
			case "workspace":
				pin.WorkspaceID = "different"
			case "worker":
				document["currentWorkers"], _ = json.Marshal([]CurrentWorker{{WorkerIdentity: WorkerIdentity{Station: input.Station, Slot: input.Slot, UUID: "replacement", Generation: "new"}, ObservedAt: input.ObservedAt, ReceiptRef: "replacement-receiving"}})
			case "withdrawal":
				document["withdrawals"], _ = json.Marshal([]PublishedWithdrawal{{AllocationIdentity: input.allocation(), EffectiveAt: input.ObservedAt, Disposition: "ended", ReceiptRef: "actual-fixture-terminal"}})
			case "actor":
				var placements []PublishedPlacement
				json.Unmarshal(document["placements"], &placements)
				placements[0].ActivityTarget = &ActivityTarget{Provider: "native", Target: "product-worker-1", ThreadID: "different", TurnID: "different", ReadBindingRef: "different"}
				document["placements"], _ = json.Marshal(placements)
			}
			if err := mergeNativeBinding(document, input, &pin, fixtureNow()); err == nil {
				t.Fatalf("accepted %s mismatch", change)
			}
		})
	}
	document, input, pin := nativePublicationFixture(t)
	mergeNativeBinding(document, input, &pin, fixtureNow())
	conflicting := input
	conflicting.Association.TurnID = "same-time-other-turn"
	mergeNativeBinding(document, conflicting, &pin, fixtureNow())
	rows, _, _ := normalizeNativeBindings(document["nativeActivityBindings"], fixtureNow())
	if rows[input.allocation().key()].State != "conflict" {
		t.Fatal("same-time contradictory association not quarantined")
	}
}

func TestNativeFailureCutoffRejectsDelayedReadAndPreservesDecisionTime(t *testing.T) {
	document, input, pin := nativePublicationFixture(t)
	before := append([]byte(nil), document["placements"]...)
	coverage := append([]byte(nil), document["coverage"]...)
	if err := mergeNativeBinding(document, input, &pin, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	rows, _, _ := normalizeNativeBindings(document["nativeActivityBindings"], fixtureNow())
	binding := rows[input.allocation().key()]
	failure := nativeReadUpdate{Binding: binding, InvalidateBefore: "2026-12-03T12:00:03Z", StaleSeconds: 60, ReaderBinding: nativePinBinding(pin)}
	if err := mergeNativeRead(document, failure, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	sample := nativeSampleFixture(input, "inProgress")
	if err := mergeNativeRead(document, nativeReadUpdate{Binding: binding, Sample: &sample, StaleSeconds: 60}, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	if row := nativeFixtureRow(t, document); row.Activity.State != "unknown" {
		t.Fatal("late status crossed exact failure cutoff")
	}
	sample.ObservedAt = "2026-12-03T12:00:04Z"
	if err := mergeNativeRead(document, nativeReadUpdate{Binding: binding, Sample: &sample, StaleSeconds: 60}, fixtureNow()); err != nil {
		t.Fatal(err)
	}
	if row := nativeFixtureRow(t, document); row.Activity.State != "current" {
		t.Fatal("genuinely later read could not recover")
	}
	if string(before) != string(document["placements"]) || string(coverage) != string(document["coverage"]) {
		t.Fatal("native observation rewrote Scheduler decisions or coverage")
	}
}
