package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func fixtureProfile(now time.Time, state string) PublishedResourceProfile {
	linux, external := uint64(16<<30), uint64(2<<30)
	r := PublishedResourceProfile{NamespaceRef: "fixture-stable-phase-domain", PhaseSequence: 1, ProfileRef: profileOriginRef("fixture-stable-phase-domain", 1), OwnerRef: "fixture-scheduler", RequestRef: "fixture-request", PhaseRef: "fixture-serial-ci-and-broker", Scope: ResourceProfileScope{Kind: "host-tools", Station: "fixture-node", LinuxPhysicalPoolRef: "fixture-linux-pool", PairedWindowsPoolRef: "fixture-windows-pool"}, Budget: ResourceProfileBudget{&linux, &external}, State: state, DecisionAt: now.Add(-2 * time.Hour).Format(time.RFC3339Nano), SourceObservedAt: now.Add(-time.Second).Format(time.RFC3339Nano), PublicReceiptRef: "fixture-decision-receipt"}
	if state == "running" || state == "ended" {
		r.OriginalRefs = []string{"fixture-ci-original"}
		r.LifetimeReceiptRef = "fixture-owner-lifetime-receipt"
	}
	return r
}
func profileRaw(t *testing.T, rows ...PublishedResourceProfile) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func profileDocument(t *testing.T, rows ...PublishedResourceProfile) []byte {
	t.Helper()
	doc := publicationFixture(t)
	doc["resourceProfiles"] = rows
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func profileView(t *testing.T, reading Reading) ResourceProfileView {
	t.Helper()
	set, ok := reading.Value.(ResourceProfileSet)
	if !ok || len(set.Profiles) != 1 {
		t.Fatalf("missing partial profile: %+v", reading)
	}
	return set.Profiles[0]
}

func TestProfileCommitmentDoesNotExpireWithObservedActivity(t *testing.T) {
	now := fixtureNow()
	r := fixtureProfile(now, "running")
	r.Source = &ResourceProfileSource{ObservedAt: now.Add(-2 * time.Minute).Format(time.RFC3339Nano), ReceiptRef: "fixture-source-observation", ObservedGitCommit: strings.Repeat("a", 40), SourceRoot: "/fixture/source", EntryReceiptRef: "fixture-entry-receipt"}
	p, err := parsePublication(profileDocument(t, r), now)
	if err != nil {
		t.Fatal(err)
	}
	v := profileView(t, p.apply(emptyRow("fixture-node"), now, time.Minute).ResourceProfiles)
	if v.Decision.State != "running" || v.ObservedActivity.State != "unknown" || !v.NeedsReconciliation || v.SourceObservation.State != "stale" {
		t.Fatal("durable decision inferred current activity or approved entry")
	}
	r.ObservedActivity = &ResourceProfileActivity{Status: "executing", OriginalRef: r.OriginalRefs[0], ObservedAt: now.Add(-time.Second).Format(time.RFC3339Nano), ReceiptRef: "fixture-supported-owner-read"}
	p, err = parsePublication(profileDocument(t, r), now)
	if err != nil {
		t.Fatal(err)
	}
	fresh := profileView(t, p.apply(emptyRow("fixture-node"), now, time.Minute).ResourceProfiles)
	expired := profileView(t, p.apply(emptyRow("fixture-node"), now.Add(2*time.Minute), time.Minute).ResourceProfiles)
	if fresh.ObservedActivity.State != "current" || fresh.NeedsReconciliation {
		t.Fatal("fresh bound activity lost")
	}
	if expired.ObservedActivity.State != "unknown" || !expired.NeedsReconciliation || expired.Decision.State != "running" || *expired.Decision.Budget.LinuxTotalBytes != 16<<30 || expired.Decision.DecisionAt != r.DecisionAt || expired.Decision.SourceObservedAt != r.SourceObservedAt {
		t.Fatal("expiry released or retimed issued commitment")
	}
}

func TestWorkerProfileRequiresCurrentAllocationAndRespectsPolicy(t *testing.T) {
	now := fixtureNow()
	doc := publicationFixture(t)
	data, _ := json.Marshal(fixtureEntry(doc, "placements"))
	var placement PublishedPlacement
	json.Unmarshal(data, &placement)
	r := fixtureProfile(now, "running")
	r.RequestRef = placement.RequestRef
	r.Scope.Kind = "worker"
	r.Scope.Slot = &placement.Slot
	r.Scope.WorkerUUID = &placement.UUID
	r.Scope.WorkerGeneration = &placement.Generation
	r.ObservedActivity = &ResourceProfileActivity{Status: "executing", OriginalRef: r.OriginalRefs[0], ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-owner-read"}
	r.Source = &ResourceProfileSource{ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-source", EntryReceiptRef: "fixture-entry"}
	p, err := parsePublication(profileDocument(t, r), now)
	if err != nil {
		t.Fatal(err)
	}
	matched := profileView(t, p.apply(emptyRow("fixture-node"), now, time.Minute).ResourceProfiles)
	suppressed := profileView(t, p.applyWithNative(emptyRow("fixture-node"), now, time.Minute, false).ResourceProfiles)
	if matched.ScopeState != "current" || matched.ObservedActivity.State != "current" || matched.SourceObservation.State != "current" {
		t.Fatal("exact current allocation did not join")
	}
	if suppressed.ScopeState != "unknown" || suppressed.ObservedActivity.State != "unknown" || suppressed.SourceObservation.State != "unknown" || suppressed.SourceObservation.Value == nil || !suppressed.NeedsReconciliation {
		t.Fatal("policy suppression retained a guest activity claim")
	}

	withdrawnDoc := publicationFixture(t)
	withdrawnDoc["resourceProfiles"] = []PublishedResourceProfile{r}
	withdrawnDoc["withdrawals"] = []any{map[string]any{"station": r.Scope.Station, "slot": *r.Scope.Slot, "workerUuid": *r.Scope.WorkerUUID, "workerGeneration": *r.Scope.WorkerGeneration, "requestRef": r.RequestRef, "effectiveAt": now.Format(time.RFC3339Nano), "disposition": "ended", "receiptRef": "fixture-withdrawal"}}
	withdrawn := profileView(t, applyFixture(t, withdrawnDoc).ResourceProfiles)
	if withdrawn.ScopeState != "unknown" || withdrawn.SourceObservation.State != "unknown" || withdrawn.SourceObservation.Value == nil || withdrawn.Decision.State != "running" {
		t.Fatal("withdrawn worker retained current source or erased durable commitment/history")
	}
	replacement := "fixture-replacement"
	r.Scope.WorkerGeneration = &replacement
	p, err = parsePublication(profileDocument(t, r), now)
	if err != nil {
		t.Fatal(err)
	}
	v := profileView(t, p.apply(emptyRow("fixture-node"), now, time.Minute).ResourceProfiles)
	if v.ScopeState != "unknown" || v.ObservedActivity.State != "unknown" || v.SourceObservation.State != "unknown" || v.SourceObservation.Value == nil || v.Decision.State != "running" {
		t.Fatal("generation mismatch became current or silently ended commitment")
	}
}

func TestProfileTerminalAndSerialOriginalsSurviveRetries(t *testing.T) {
	now := fixtureNow()
	first := fixtureProfile(now, "running")
	second := first
	second.DecisionAt = now.Add(-time.Second).Format(time.RFC3339Nano)
	second.SourceObservedAt = now.Format(time.RFC3339Nano)
	second.OriginalRefs = []string{first.OriginalRefs[0], "fixture-broker-original"}
	merged, err := mergeResourceProfiles(profileRaw(t, first), profileRaw(t, second), now, true)
	if err != nil {
		t.Fatal(err)
	}
	ended := second
	ended.State = "ended"
	ended.DecisionAt = now.Format(time.RFC3339Nano)
	ended.PublicReceiptRef = "fixture-phase-end"
	merged, err = mergeResourceProfiles(merged, profileRaw(t, ended), now, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, retry := range []PublishedResourceProfile{first, second} {
		merged, err = mergeResourceProfiles(merged, profileRaw(t, retry), now, true)
		if err != nil {
			t.Fatal(err)
		}
	}
	rows, rejected, err := readResourceProfiles(merged, now.Add(24*time.Hour))
	if err != nil || rejected != 0 || len(rows) != 1 || rows[0].State != "ended" || len(rows[0].OriginalRefs) != 2 {
		t.Fatal("ended phase revived or serial originals treated as replacement")
	}
	retarget := second
	retarget.Scope.PairedWindowsPoolRef = "different-fixture-pool"
	if _, err = mergeResourceProfiles(profileRaw(t, first), profileRaw(t, retarget), now, true); err == nil {
		t.Fatal("same decision reference retargeted to a new physical pool")
	}
	staleNew := second
	staleNew.PhaseSequence = 2
	staleNew.ProfileRef = profileOriginRef(staleNew.NamespaceRef, staleNew.PhaseSequence)
	merged, err = mergeResourceProfiles(profileRaw(t, ended), profileRaw(t, staleNew), now, false)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, _ = readResourceProfiles(merged, now)
	if len(rows) != 1 {
		t.Fatal("older whole-export retry inserted a new live commitment")
	}
}

func TestProfileParsingRejectsAmbiguityWithoutErasingOtherSources(t *testing.T) {
	now := fixtureNow()
	good := fixtureProfile(now, "prepared")
	other := good
	other.PhaseSequence = 2
	other.ProfileRef = profileOriginRef(other.NamespaceRef, other.PhaseSequence)
	raw := profileRaw(t, good)
	entry := string(raw[1 : len(raw)-1])
	invalids := []string{
		strings.Replace(entry, `"linuxTotalBytes":17179869184`, `"linuxTotalBytes":null`, 1),
		strings.Replace(entry, `"state":"prepared"`, `"state":"prepared","State":"running"`, 1),
		strings.Replace(entry, `"ownerRef":"fixture-scheduler"`, `"ownerRef":"other","OwnerRef":"fixture-scheduler"`, 1),
		strings.Replace(entry, `"sourceObservedAt":"`+good.SourceObservedAt+`"`, `"sourceObservedAt":"2099-01-01T00:00:00Z"`, 1),
	}
	for _, invalid := range invalids {
		if invalid == entry {
			t.Fatal("fixture did not change source bytes")
		}
		otherRaw := profileRaw(t, other)
		joined := `[` + entry + `,` + invalid + `,` + string(otherRaw[1:len(otherRaw)-1]) + `]`
		rows, rejected, err := readResourceProfiles([]byte(joined), now)
		if err != nil || rejected == 0 || len(rows) != 1 || rows[0].ProfileRef != other.ProfileRef {
			t.Fatal("ambiguous claimed decision was admitted or erased an independent profile")
		}
	}
	doc := publicationFixture(t)
	doc["resourceProfiles"] = json.RawMessage(`{"not":"an array"}`)
	data, _ := json.Marshal(doc)
	p, err := parsePublication(data, now)
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), now, time.Minute)
	if row.ResourceProfiles.State != "unknown" || row.Assignments.State != "current" || row.Activity.State != "current" || row.Availability.State != "current" {
		t.Fatal("optional profile failure erased independent sources")
	}
}

func TestProfileExplicitZeroAndHostToolsIdentityRules(t *testing.T) {
	now := fixtureNow()
	r := fixtureProfile(now, "queued")
	zero := uint64(0)
	r.Budget.ExternalIncrementalBytes = &zero
	rows, rejected, err := readResourceProfiles(profileRaw(t, r), now)
	if err != nil || rejected != 0 || len(rows) != 1 || *rows[0].Budget.ExternalIncrementalBytes != 0 {
		t.Fatal("measured omission confused with an explicit planned zero")
	}
	empty := ""
	r.Scope.WorkerUUID = &empty
	if _, rejected, _ = readResourceProfiles(profileRaw(t, r), now); rejected == 0 {
		t.Fatal("host-tools scope accepted fabricated worker identity")
	}
	r = fixtureProfile(now, "running")
	r.ObservedActivity = &ResourceProfileActivity{Status: "executing", OriginalRef: "unmatched-original", ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-read"}
	if _, rejected, _ = readResourceProfiles(profileRaw(t, r), now); rejected == 0 {
		t.Fatal("activity joined an unissued original")
	}
}

func TestProfileActivityRefreshDoesNotRetimeOrRepriceDecision(t *testing.T) {
	now := fixtureNow()
	old := fixtureProfile(now, "running")
	fresh := old
	fresh.ObservedActivity = &ResourceProfileActivity{Status: "executing", OriginalRef: old.OriginalRefs[0], ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-new-supported-read"}
	merged, err := mergeResourceProfiles(profileRaw(t, old), profileRaw(t, fresh), now, true)
	if err != nil {
		t.Fatal(err)
	}
	rows, rejected, err := readResourceProfiles(merged, now)
	if err != nil || rejected != 0 || len(rows) != 1 || rows[0].ObservedActivity == nil || rows[0].DecisionAt != old.DecisionAt || rows[0].SourceObservedAt != old.SourceObservedAt {
		t.Fatal("fresh activity required retiming the durable decision")
	}
	changed := fresh
	larger := uint64(32 << 30)
	changed.Budget.LinuxTotalBytes = &larger
	changed.SourceObservedAt = now.Format(time.RFC3339Nano)
	if _, err = mergeResourceProfiles(profileRaw(t, old), profileRaw(t, changed), now, true); err == nil {
		t.Fatal("observation alone repriced the Scheduler budget")
	}
	changed.DecisionAt = now.Format(time.RFC3339Nano)
	if _, err = mergeResourceProfiles(profileRaw(t, old), profileRaw(t, changed), now, true); err != nil {
		t.Fatal("actual new Scheduler decision could not reprice the same phase")
	}
}

func TestEarlierSerialOriginalIsHistoricalNotCurrentPhaseActivity(t *testing.T) {
	now := fixtureNow()
	r := fixtureProfile(now, "running")
	r.OriginalRefs = append(r.OriginalRefs, "fixture-broker-original")
	r.ObservedActivity = &ResourceProfileActivity{Status: "executing", OriginalRef: r.OriginalRefs[0], ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-earlier-original-read"}
	p, err := parsePublication(profileDocument(t, r), now)
	if err != nil {
		t.Fatal(err)
	}
	v := profileView(t, p.apply(emptyRow("fixture-node"), now, time.Minute).ResourceProfiles)
	if v.ObservedActivity.State != "historical" || !v.NeedsReconciliation || v.Decision.State != "running" {
		t.Fatal("old serial original became current phase activity or ended the phase")
	}
}

func TestProfileDisplayIsIndependentOfTelemetry(t *testing.T) {
	now := fixtureNow()
	r := fixtureProfile(now, "running")
	p, err := parsePublication(profileDocument(t, r), now)
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), now, time.Minute)
	var table, terminal bytes.Buffer
	view := View{RefreshedAt: now, Complete: true, Stations: []Row{row}}
	if renderHealthTable(&table, view) != nil || renderTerminal(&terminal, view) != nil {
		t.Fatal("profile view failed")
	}
	if !strings.Contains(table.String(), "PHASE-DECISION") || !strings.Contains(table.String(), "running planned") || !strings.Contains(terminal.String(), "profile decisions=running planned") {
		t.Fatal("unavailable memory hid an independent decision")
	}
	if row.SourceProcess.State != "unknown" || row.Memory.State != "unknown" {
		t.Fatal("profile metadata manufactured a Source process or memory observation")
	}
}

func TestProfileFieldRolloutLeavesLegacyStreamShapeUntouched(t *testing.T) {
	data, _ := json.Marshal(publicationFixture(t))
	p, err := parsePublication(data, fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	row := p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
	legacy, _ := json.Marshal(row)
	if strings.Contains(string(legacy), `"resourceProfiles"`) {
		t.Fatal("new field leaked before explicit source rollout")
	}
	p, err = parsePublication(profileDocument(t, fixtureProfile(fixtureNow(), "prepared")), fixtureNow())
	if err != nil {
		t.Fatal(err)
	}
	enabled, _ := json.Marshal(p.apply(emptyRow("fixture-node"), fixtureNow(), time.Minute))
	if !strings.Contains(string(enabled), `"resourceProfiles"`) {
		t.Fatal("explicit new profile source omitted from snapshot")
	}
}

func TestProfilePublicationUpdateArrivesWhileTelemetryBlocked(t *testing.T) {
	path := currentPublicationFixturePath(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	json.Unmarshal(data, &doc)
	doc["resourceProfiles"] = []PublishedResourceProfile{fixtureProfile(time.Now(), "running")}
	data, _ = json.Marshal(doc)
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	command := publicationTestCommand(path, "", "")
	source := &publicationSource{staleAfter: time.Minute, read: func(ctx context.Context) (*publication, error) { return readPublicationCommand(ctx, command) }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan View, 4)
	done := make(chan error, 1)
	go func() {
		done <- collect(ctx, []Station{{Name: "fixture-node"}}, func(ctx context.Context, s Station) Row { <-ctx.Done(); return emptyRow(s.Name) }, time.Now, func(v View) error { frames <- v; return nil }, source)
	}()
	select {
	case initial := <-frames:
		if initial.Stations[0].ResourceProfiles.State != "unknown" {
			t.Fatal("initial frame did not precede source read")
		}
	case <-time.After(time.Second):
		t.Fatal("initial telemetry frame blocked")
	}
	select {
	case update := <-frames:
		if update.Complete || update.Stations[0].ResourceProfiles.State != "current" || update.Stations[0].Memory.State != "unknown" {
			t.Fatal("profile publication waited on telemetry")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("profile source did not arrive")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("profile collection did not settle")
	}
	if command.ProcessState == nil {
		t.Fatal("managed publication helper not joined")
	}
}

func TestConcurrentProfileEndAndWorkerRefreshRetainAllScopes(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux locked publisher")
	}
	path := currentPublicationFixturePath(t)
	data, _ := os.ReadFile(path)
	var doc map[string]any
	json.Unmarshal(data, &doc)
	r := fixtureProfile(time.Now(), "running")
	doc["resourceProfiles"] = []PublishedResourceProfile{r}
	data, _ = json.Marshal(doc)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	end, worker := terminalFixtureUpdate(t, path)
	json.Unmarshal(end.Decisions, &doc)
	r.State = "ended"
	r.PublicReceiptRef = "fixture-actual-phase-terminal"
	r.DecisionAt = time.Now().UTC().Format(time.RFC3339Nano)
	r.SourceObservedAt = r.DecisionAt
	doc["resourceProfiles"] = []PublishedResourceProfile{r}
	floor := fixtureRetirement(r, r.PhaseSequence, time.Now())
	doc["generatedAt"] = floor.SourceObservedAt
	doc["resourceProfileRetirements"] = []ResourceProfileRetirement{floor}
	end.Decisions, _ = json.Marshal(doc)
	start := make(chan struct{})
	failures := make(chan error, 2)
	var group sync.WaitGroup
	for _, update := range []workerUpdate{end, worker} {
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
	data, _ = os.ReadFile(path)
	raw, _, err := optionalProfileField(data, "resourceProfiles")
	if err != nil {
		t.Fatal(err)
	}
	rows, rejected, err := readResourceProfiles(raw, time.Now())
	if err != nil || rejected != 0 || len(rows) != 0 {
		t.Fatal("concurrent worker merge lost compaction")
	}
	floorsRaw, _, _ := optionalProfileField(data, "resourceProfileRetirements")
	floors, floorErr := readProfileRetirements(floorsRaw, time.Now())
	if floorErr != nil || len(floors) != 1 || floors[0].ThroughSequence != r.PhaseSequence {
		t.Fatal("concurrent update lost durable replay protection")
	}
}

func TestIssuedProfileCannotBecomeDemandThroughUnknown(t *testing.T) {
	now := fixtureNow()
	running := fixtureProfile(now, "running")
	running.ObservedActivity = &ResourceProfileActivity{Status: "executing", OriginalRef: running.OriginalRefs[0], ObservedAt: now.Format(time.RFC3339Nano), ReceiptRef: "fixture-read"}
	unknown := running
	unknown.State = "unknown"
	unknown.DecisionAt = now.Add(-time.Second).Format(time.RFC3339Nano)
	unknown.ObservedActivity = nil
	merged, err := mergeResourceProfiles(profileRaw(t, running), profileRaw(t, unknown), now, true)
	if err != nil {
		t.Fatal(err)
	}
	rows, rejected, err := readResourceProfiles(merged, now)
	if err != nil || rejected != 0 || len(rows) != 1 || len(rows[0].OriginalRefs) != 1 || rows[0].ObservedActivity == nil {
		t.Fatal("issued status or valid retained observation lost")
	}
	queued := fixtureProfile(now, "queued")
	queued.DecisionAt = now.Format(time.RFC3339Nano)
	if _, err := mergeResourceProfiles(merged, profileRaw(t, queued), now, true); err == nil {
		t.Fatal("issued unknown phase regressed to queued")
	}
	queued.OriginalRefs = running.OriginalRefs
	queued.LifetimeReceiptRef = running.LifetimeReceiptRef
	if _, rejected, _ := readResourceProfiles(profileRaw(t, queued), now); rejected == 0 {
		t.Fatal("demand-only input carried issued original")
	}
}
