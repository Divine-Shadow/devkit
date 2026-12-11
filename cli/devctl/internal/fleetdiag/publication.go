package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"devkit/cli/devctl/internal/execx"
)

const publicationSchema = "devkit/fleet-observations/v1"
const publicationLimit = 2 << 20

// WorkerIdentity names an existing supplied incarnation, never a new identity.
type WorkerIdentity struct {
	Station    string `json:"station"`
	Slot       string `json:"slot"`
	UUID       string `json:"workerUuid"`
	Generation string `json:"workerGeneration"`
}
type CurrentWorker struct {
	WorkerIdentity
	ObservedAt string `json:"observedAt"`
	ReceiptRef string `json:"receiptRef"`
}
type AllocationIdentity struct {
	WorkerIdentity
	RequestRef string `json:"requestRef"`
}
type ActivityTarget struct {
	Provider       string `json:"provider"`
	Target         string `json:"target"`
	ThreadID       string `json:"threadId"`
	TurnID         string `json:"turnId,omitempty"`
	ReadBindingRef string `json:"readBindingRef"`
}
type PublishedPlacement struct {
	AllocationIdentity
	TicketIDs      []string        `json:"ticketIds"`
	OwnerThreadID  string          `json:"ownerThreadId"`
	ObservedAt     string          `json:"observedAt"`
	ReceiptRef     string          `json:"receiptRef"`
	ActivityTarget *ActivityTarget `json:"activityTarget,omitempty"`
}
type PublishedWithdrawal struct {
	AllocationIdentity
	EffectiveAt string `json:"effectiveAt"`
	Disposition string `json:"disposition"`
	ReceiptRef  string `json:"receiptRef"`
}
type PublishedActivity struct {
	AllocationIdentity
	ActivityTarget
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	ObservedAt string `json:"observedAt"`
}
type PublishedFit struct {
	WorkerIdentity
	Workload   string `json:"workload"`
	Scope      string `json:"scope"`
	Fit        string `json:"fit"`
	ObservedAt string `json:"observedAt"`
	ReceiptRef string `json:"receiptRef"`
}
type PublicationCoverage struct {
	Station      string `json:"station"`
	Assignments  string `json:"assignments"`
	Activity     string `json:"activity"`
	Availability string `json:"availability"`
}
type AssignmentSet struct {
	Coverage   string               `json:"coverage"`
	Placements []PublishedPlacement `json:"placements"`
}
type ActivitySet struct {
	Coverage          string              `json:"coverage"`
	Observations      []PublishedActivity `json:"observations"`
	StaleObservations []PublishedActivity `json:"staleObservations,omitempty"`
	times             []time.Time
	all               []PublishedActivity
	history           int
}
type FitSet struct {
	Coverage          string         `json:"coverage"`
	Observations      []PublishedFit `json:"observations"`
	StaleObservations []PublishedFit `json:"staleObservations,omitempty"`
	times             []time.Time
}

type publication struct {
	profileRows           map[string][]PublishedResourceProfile
	profileRejected       int
	profileFailure        string
	profilePresent        bool
	generated             time.Time
	coverage              map[string]PublicationCoverage
	workers               map[string]CurrentWorker
	conflicts             map[string]bool
	placements            map[string]PublishedPlacement
	withdrawn             map[string]bool
	activities            []PublishedActivity
	fits                  []PublishedFit
	failures              map[string]string
	stationPlacements     map[string][]PublishedPlacement
	stationActivities     map[string][]PublishedActivity
	stationFits           map[string][]PublishedFit
	prepared              map[string]Row
	preparedWithoutNative map[string]Row
	nativeBindings        map[string]nativeBindingRow
	nativeReads           map[string]nativeReadRecord
	nativeAutoKeys        map[string]bool
	nativeCoverage        map[string]bool
	nativePinKeys         map[WorkerIdentity]string
	nativeHistory         map[string][]PublishedActivity
}

func boundedText(s string) bool {
	if s == "" || len(s) > 4096 {
		return false
	}
	for _, c := range s {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}
func (w WorkerIdentity) valid() bool {
	return safeName(w.Station) && boundedText(w.Slot) && boundedText(w.UUID) && boundedText(w.Generation)
}

// Length-prefixed JSON keys avoid separator collisions in opaque source values.
func (w WorkerIdentity) slotKey() string {
	b, _ := json.Marshal([]string{w.Station, w.Slot})
	return string(b)
}
func (a AllocationIdentity) key() string { b, _ := json.Marshal(a); return string(b) }
func (a AllocationIdentity) valid() bool {
	return a.WorkerIdentity.valid() && boundedText(a.RequestRef)
}
func (a ActivityTarget) valid() bool {
	return (a.Provider == "app" || a.Provider == "native") && boundedText(a.Target) && boundedText(a.ThreadID) && boundedText(a.ReadBindingRef) && (a.TurnID == "" || boundedText(a.TurnID))
}
func (v PublishedPlacement) valid(now time.Time) bool {
	if !v.AllocationIdentity.valid() || !boundedText(v.OwnerThreadID) || !boundedText(v.ReceiptRef) || len(v.TicketIDs) == 0 || len(v.TicketIDs) > 64 {
		return false
	}
	for _, id := range v.TicketIDs {
		if !safeName(id) {
			return false
		}
	}
	_, ok := sourceTime(v.ObservedAt, now)
	return ok
}
func (a PublishedActivity) valid(now time.Time) bool {
	if !a.AllocationIdentity.valid() || !a.ActivityTarget.valid() {
		return false
	}
	validStatus := a.Kind == "turn" && a.TurnID != "" && (a.Status == "inProgress" || a.Status == "completed" || a.Status == "failed" || a.Status == "interrupted") || a.Kind == "thread" && a.TurnID == "" && (a.Status == "active" || a.Status == "idle")
	_, ok := sourceTime(a.ObservedAt, now)
	return validStatus && ok
}
func (a PublishedActivity) observationKey() string {
	b, _ := json.Marshal([]string{a.key(), a.Provider, a.Target, a.ThreadID, a.TurnID, a.ReadBindingRef, a.Kind})
	return string(b)
}
func (f PublishedFit) valid(now time.Time) bool {
	_, ok := sourceTime(f.ObservedAt, now)
	return ok && f.WorkerIdentity.valid() && boundedText(f.Workload) && boundedText(f.Scope) && boundedText(f.ReceiptRef) && (f.Fit == "fits" || f.Fit == "does_not_fit")
}
func (f PublishedFit) observationKey() string {
	b, _ := json.Marshal([]any{f.WorkerIdentity, f.Workload, f.Scope})
	return string(b)
}
func sourceTime(value string, now time.Time) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, value)
	return t.UTC(), err == nil && !t.IsZero() && !t.After(now.Add(5*time.Second))
}

func decodeEntries[T any](raw json.RawMessage) ([]T, error) {
	var values []T
	if len(raw) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(raw, &values); err != nil {
		return nil, err
	}
	if len(values) > 512 {
		return nil, fmt.Errorf("too many observations")
	}
	return values, nil
}

const publicationReadArgument = "__fleet-diagnostics-read-publication"

var errPublicationCleanup = errors.New("observation publication helper cleanup failed")

// PublicationReadMain is a fixed internal self-helper. Only the isolated child
// performs potentially blocking filesystem operations. Verify the opened object,
// not an earlier path stat; never read a FIFO/device or an unbounded stream.
func PublicationReadMain(args []string, stdout io.Writer) (bool, int) {
	if len(args) == 0 || (args[0] != publicationReadArgument && args[0] != nativeTransportReadArgument) {
		return false, 0
	}
	if len(args) != 2 {
		return true, 2
	}
	if args[0] == nativeTransportReadArgument {
		return true, nativeTransportPublicReadFile(args[1], stdout)
	}
	return true, publicationReadFile(args[1], stdout)
}
func publicationReadFile(path string, stdout io.Writer) int {
	f, err := os.Open(path)
	if err != nil {
		return 1
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 1
	}
	data, err := io.ReadAll(io.LimitReader(f, publicationLimit+1))
	if err != nil || len(data) > publicationLimit {
		return 1
	}
	if _, err = stdout.Write(data); err != nil {
		return 1
	}
	return 0
}
func readPublication(ctx context.Context, path string) (*publication, error) {
	data, err := readRegularBytes(ctx, path)
	if err != nil {
		return nil, err
	}
	return parsePublication(data, time.Now())
}
func readRegularBytes(ctx context.Context, path string) ([]byte, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("publication self-reader unavailable")
	}
	return readRegularBytesCommand(ctx, exec.Command(executable, publicationReadArgument, path))
}
func readPublicationCommand(parent context.Context, cmd *exec.Cmd) (*publication, error) {
	data, err := readRegularBytesCommand(parent, cmd)
	if err != nil {
		return nil, err
	}
	return parsePublication(data, time.Now())
}
func readRegularBytesCommand(parent context.Context, cmd *exec.Cmd) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	stdout := &probeOutput{limit: publicationLimit, cancel: cancel}
	stderr := &probeOutput{limit: 4096, cancel: cancel}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	result := execx.RunManagedCommand(ctx, execx.ManagedPolicy{TerminationGrace: time.Second}, cmd)
	if execx.IsManagedCleanupError(result.Err) {
		return nil, fmt.Errorf("%w: %v", errPublicationCleanup, result.Err)
	}
	if result.Err != nil || result.Code != 0 || ctx.Err() != nil || stdout.overflow || stderr.overflow {
		return nil, fmt.Errorf("observation publication read unavailable, cancelled or exceeded bounds")
	}
	return stdout.data, nil
}

type publicationSource struct {
	read          func(context.Context) (*publication, error)
	run           func(context.Context, func(*publication, error)) error
	staleAfter    time.Duration
	nativeAllowed func(string) bool
}

func parsePublication(data []byte, now time.Time) (*publication, error) {
	if len(data) > publicationLimit {
		return nil, fmt.Errorf("observation publication exceeds bounded input")
	}
	var wire struct {
		SchemaVersion  string          `json:"schemaVersion"`
		GeneratedAt    string          `json:"generatedAt"`
		Coverage       json.RawMessage `json:"coverage"`
		CurrentWorkers json.RawMessage `json:"currentWorkers"`
		Placements     json.RawMessage `json:"placements"`
		Withdrawals    json.RawMessage `json:"withdrawals"`
		Activities     json.RawMessage `json:"activities"`
		Availability   json.RawMessage `json:"availability"`
		NativeBindings json.RawMessage `json:"nativeActivityBindings"`
		NativeReads    json.RawMessage `json:"nativeActivityObservations"`
	}
	if json.Unmarshal(data, &wire) != nil || wire.SchemaVersion != publicationSchema {
		return nil, fmt.Errorf("unsupported or invalid observation publication")
	}
	generated, ok := sourceTime(wire.GeneratedAt, now)
	if !ok {
		return nil, fmt.Errorf("invalid observation publication time")
	}
	p := &publication{generated: generated, coverage: map[string]PublicationCoverage{}, workers: map[string]CurrentWorker{}, conflicts: map[string]bool{}, placements: map[string]PublishedPlacement{}, withdrawn: map[string]bool{}, failures: map[string]string{}}
	var nativeErr error
	p.nativeBindings, _, nativeErr = normalizeNativeBindings(wire.NativeBindings, now)
	if nativeErr != nil {
		p.failures["nativeBindings"] = "native association source malformed"
	}
	p.nativeReads, nativeErr = normalizeNativeReads(wire.NativeReads, now)
	if nativeErr != nil {
		p.failures["nativeReads"] = "native observation source malformed"
	}
	coverage, err := decodeEntries[PublicationCoverage](wire.Coverage)
	if err != nil {
		return nil, fmt.Errorf("invalid observation coverage")
	}
	for _, c := range coverage {
		if !safeName(c.Station) {
			continue
		}
		if _, exists := p.coverage[c.Station]; exists {
			return nil, fmt.Errorf("duplicate observation coverage")
		}
		p.coverage[c.Station] = c
	}
	workers, err := decodeEntries[CurrentWorker](wire.CurrentWorkers)
	if err != nil {
		p.failures["workers"] = "current worker receiving malformed"
	}
	for _, w := range workers {
		if !w.WorkerIdentity.valid() || !boundedText(w.ReceiptRef) {
			continue
		}
		if _, ok := sourceTime(w.ObservedAt, now); !ok {
			continue
		}
		key := w.slotKey()
		old, exists := p.workers[key]
		if exists && old.WorkerIdentity != w.WorkerIdentity {
			p.conflicts[key] = true
			continue
		}
		observed, _ := sourceTime(w.ObservedAt, now)
		oldTime, _ := sourceTime(old.ObservedAt, now)
		if !exists || observed.After(oldTime) {
			p.workers[key] = w
		}
	}
	withdrawals, err := decodeEntries[PublishedWithdrawal](wire.Withdrawals)
	if err != nil {
		p.failures["placements"] = "withdrawal source malformed"
	}
	for _, w := range withdrawals {
		if !w.AllocationIdentity.valid() {
			continue
		}
		// An invalid terminal record conservatively quarantines its exact identity.
		// Old terminal dispositions never expire into a revived allocation.
		p.withdrawn[w.key()] = true
		_, _ = sourceTime(w.EffectiveAt, now)
	}
	placements, err := decodeEntries[PublishedPlacement](wire.Placements)
	if err != nil {
		p.failures["placements"] = "placement source malformed"
	}
	duplicate := map[string]bool{}
	for _, v := range placements {
		if !v.valid(now) {
			continue
		}
		key := v.key()
		if _, exists := p.placements[key]; exists {
			duplicate[key] = true
		}
		p.placements[key] = v
	}
	for key := range duplicate {
		delete(p.placements, key)
	}
	p.activities, err = decodeEntries[PublishedActivity](wire.Activities)
	if err != nil {
		p.failures["activities"] = "activity source malformed"
	}
	p.fits, err = decodeEntries[PublishedFit](wire.Availability)
	if err != nil {
		p.failures["availability"] = "availability source malformed"
	}
	p.indexResourceProfiles(data, now)
	p.prepareIndex(now)
	return p, nil
}

func (p *publication) workerTimes(w WorkerIdentity, now time.Time) ([]time.Time, bool) {
	current, ok := p.workers[w.slotKey()]
	if !ok || p.conflicts[w.slotKey()] || current.WorkerIdentity != w {
		return nil, false
	}
	observed, ok := sourceTime(current.ObservedAt, now)
	if !ok {
		return nil, false
	}
	return []time.Time{observed}, true
}
func (p *publication) placementTimes(a AllocationIdentity, now time.Time) (PublishedPlacement, []time.Time, bool) {
	key := a.key()
	v, ok := p.placements[key]
	if !ok || p.withdrawn[key] || p.failures["placements"] != "" {
		return v, nil, false
	}
	times, ok := p.workerTimes(a.WorkerIdentity, now)
	if !ok {
		return v, nil, false
	}
	// A current Scheduler placement is durable until exact withdrawal or an
	// actual conflicting incarnation. Its decision time is provenance, not a TTL.
	return v, times, true
}
func observationReading(source string, value any, times []time.Time, now time.Time, staleAfter time.Duration) Reading {
	oldest := times[0]
	for _, t := range times {
		if t.Before(oldest) {
			oldest = t
		}
	}
	state := "current"
	if now.Sub(oldest) > staleAfter {
		state = "stale"
	}
	observed := now.UTC()
	return Reading{State: state, Source: source, SampledAt: &oldest, ObservedAt: &observed, Detail: "partial coverage of explicitly bound observations; absence never means idle or available", Value: value}
}

// prepareIndex does all joining, key construction and duplicate detection once,
// in the asynchronous publication job, rather than on the telemetry event loop.
func (p *publication) prepareIndex(now time.Time) {
	p.stationPlacements = map[string][]PublishedPlacement{}
	p.stationActivities = map[string][]PublishedActivity{}
	p.stationFits = map[string][]PublishedFit{}
	p.prepared = map[string]Row{}
	p.preparedWithoutNative = map[string]Row{}
	nativeActivities := p.prepareNativeActivities(now)
	activities := make([]PublishedActivity, 0, len(p.activities)+len(nativeActivities))
	for _, activity := range p.activities {
		if p.coverage[activity.Station].Activity == "partial" && !p.nativeAutoKeys[activity.observationKey()] {
			activities = append(activities, activity)
		}
	}
	for _, key := range sortedKeys(nativeActivities) {
		activities = append(activities, nativeActivities[key])
	}
	keys := make([]string, 0, len(p.placements))
	for key := range p.placements {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		v := p.placements[key]
		p.stationPlacements[v.Station] = append(p.stationPlacements[v.Station], v)
	}
	activityKeys := make([]string, len(activities))
	activityCounts := map[string]int{}
	for i, a := range activities {
		if !a.valid(now) {
			continue
		}
		activityKeys[i] = a.observationKey()
		activityCounts[activityKeys[i]]++
	}
	for i, a := range activities {
		if !a.valid(now) {
			continue
		}
		if activityCounts[activityKeys[i]] == 1 {
			p.stationActivities[a.Station] = append(p.stationActivities[a.Station], a)
		}
	}
	fitKeys := make([]string, len(p.fits))
	fitCounts := map[string]int{}
	for i, f := range p.fits {
		if !f.valid(now) {
			continue
		}
		fitKeys[i] = f.observationKey()
		fitCounts[fitKeys[i]]++
	}
	for i, f := range p.fits {
		if !f.valid(now) {
			continue
		}
		if fitCounts[fitKeys[i]] == 1 {
			p.stationFits[f.Station] = append(p.stationFits[f.Station], f)
		}
	}
	for station := range p.coverage {
		p.prepared[station] = p.prepareStation(emptyRow(station), now, time.Minute)
		p.preparedWithoutNative[station] = p.prepareStationWithNative(emptyRow(station), now, time.Minute, false)
	}
	for station := range p.nativeCoverage {
		if _, exists := p.prepared[station]; !exists {
			p.prepared[station] = p.prepareStation(emptyRow(station), now, time.Minute)
			p.preparedWithoutNative[station] = p.prepareStationWithNative(emptyRow(station), now, time.Minute, false)
		}
	}
}

func (p *publication) prepareStation(row Row, now time.Time, staleAfter time.Duration) Row {
	return p.prepareStationWithNative(row, now, staleAfter, true)
}

func (p *publication) prepareStationWithNative(row Row, now time.Time, staleAfter time.Duration, nativeAllowed bool) Row {
	c, ok := p.coverage[row.Name]
	if !ok && !p.nativeCoverage[row.Name] {
		return row
	}
	if p.nativeCoverage[row.Name] {
		c.Activity = "partial"
	}
	row.Assignments = Unknown("assignments not covered by Scheduler publication")
	row.Activity = Unknown("activity not covered by Scheduler publication")
	row.Availability = Unknown("scoped fit not covered by Scheduler publication")
	assignments := []PublishedPlacement{}
	assignmentTimes := []time.Time{}
	decisionTimes := []time.Time{}
	activities := []PublishedActivity{}
	activityTimes := []time.Time{}
	fits := []PublishedFit{}
	fitTimes := []time.Time{}
	for _, v := range p.stationPlacements[row.Name] {
		_, times, ok := p.placementTimes(v.AllocationIdentity, now)
		if !ok {
			continue
		}
		assignments = append(assignments, v)
		assignmentTimes = append(assignmentTimes, times...)
		decision, _ := sourceTime(v.ObservedAt, now)
		decisionTimes = append(decisionTimes, decision)
	}
	for _, a := range p.stationActivities[row.Name] {
		// Filter guest-derived providers before joining their timestamps with
		// independent App observations. The latter keep their own freshness.
		if !nativeAllowed && a.Provider == "native" {
			continue
		}
		if !a.valid(now) {
			continue
		}
		v, times, ok := p.placementTimes(a.AllocationIdentity, now)
		if !ok {
			continue
		}
		if v.ActivityTarget == nil {
			if !p.nativeAutoKeys[a.observationKey()] {
				continue
			}
		} else {
			target := *v.ActivityTarget
			if !target.valid() || a.Provider != target.Provider || a.Target != target.Target || a.ThreadID != target.ThreadID || a.ReadBindingRef != target.ReadBindingRef || (target.TurnID != "" && a.TurnID != target.TurnID) {
				continue
			}
		}
		if a.Kind == "turn" {
			if a.TurnID == "" || (a.Status != "inProgress" && a.Status != "completed" && a.Status != "failed" && a.Status != "interrupted") {
				continue
			}
		} else if a.Kind == "thread" {
			if a.TurnID != "" || (a.Status != "active" && a.Status != "idle") {
				continue
			}
		} else {
			continue
		}
		observed, ok := sourceTime(a.ObservedAt, now)
		if !ok {
			continue
		}
		activities = append(activities, a)
		activityTimes = append(activityTimes, oldestTime(append(times, observed)))
	}
	for _, f := range p.stationFits[row.Name] {
		if !f.valid(now) {
			continue
		}
		times, ok := p.workerTimes(f.WorkerIdentity, now)
		if !ok {
			continue
		}
		observed, ok := sourceTime(f.ObservedAt, now)
		if !ok {
			continue
		}
		fits = append(fits, f)
		fitTimes = append(fitTimes, oldestTime(append(times, observed)))
	}
	if c.Assignments == "partial" {
		row.Assignments = Unknown("no current generation-matched placement in partial coverage")
		if p.failures["placements"] != "" {
			row.Assignments.Detail = p.failures["placements"]
		} else if len(assignments) > 0 {
			row.Assignments = observationReading("Scheduler verified placements", AssignmentSet{"partial", assignments}, assignmentTimes, now, staleAfter)
			row.Assignments.VerifiedAt = row.Assignments.SampledAt
			oldest := decisionTimes[0]
			for _, at := range decisionTimes {
				if at.Before(oldest) {
					oldest = at
				}
			}
			row.Assignments.SampledAt = &oldest
		}
	}
	if c.Activity == "partial" {
		row.Activity = Unknown("no generation-matched supported actor observation in partial coverage")
		history := p.nativeHistory[row.Name]
		if len(activities) > 0 {
			activities, activityTimes = sortTimed(activities, activityTimes)
			row.Activity = observationReading("bound public App/native observation", activitySetWithHistory(activities, activityTimes, history), activityTimes, now, staleAfter)
		} else if len(history) > 0 {
			sampled, _ := sourceTime(history[0].ObservedAt, now)
			for _, a := range history {
				at, _ := sourceTime(a.ObservedAt, now)
				if at.Before(sampled) {
					sampled = at
				}
			}
			observed := now.UTC()
			row.Activity = Reading{State: "unknown", Source: "bound native observation history", SampledAt: &sampled, ObservedAt: &observed, Value: activitySetWithHistory(nil, nil, history), Detail: "compatible trusted native pin not verified in this refresh; retained source observations are historical"}
		} else if p.failures["activities"] != "" {
			row.Activity.Detail = p.failures["activities"]
		} else if p.failures["nativeReads"] != "" {
			row.Activity.Detail = p.failures["nativeReads"]
		}
	}
	if c.Availability == "partial" {
		row.Availability = Unknown("no generation-matched scoped Scheduler fit observation in partial coverage")
		if p.failures["availability"] != "" {
			row.Availability.Detail = p.failures["availability"]
		} else if len(fits) > 0 {
			fits, fitTimes = sortTimed(fits, fitTimes)
			row.Availability = observationReading("Scheduler workload-scoped fit", FitSet{Coverage: "partial", Observations: fits, times: fitTimes}, fitTimes, now, staleAfter)
		}
	}
	return row
}

func refreshPublicationReading(r Reading, now time.Time, staleAfter time.Duration) Reading {
	// Sorted immutable source times permit a binary-search slice boundary, not
	// a full observation scan/allocation on each emitted telemetry frame.
	var times []time.Time
	switch value := r.Value.(type) {
	case ActivitySet:
		times = value.times
	case FitSet:
		times = value.times
	}
	if len(times) > 0 {
		split := sort.Search(len(times), func(i int) bool { return !times[i].Before(now.Add(-staleAfter)) })
		r.State = "stale"
		sample := times[0]
		if split < len(times) {
			r.State = "current"
			sample = times[split]
		}
		r.SampledAt = &sample
		switch value := r.Value.(type) {
		case ActivitySet:
			value.StaleObservations = value.all[:value.history+split]
			value.Observations = value.all[value.history+split:]
			r.Value = value
		case FitSet:
			value.StaleObservations = value.Observations[:split]
			value.Observations = value.Observations[split:]
			r.Value = value
		}
		observed := now.UTC()
		r.ObservedAt = &observed
		return r
	}
	if value, ok := r.Value.(ActivitySet); ok && value.history > 0 {
		observed := now.UTC()
		r.ObservedAt = &observed
		return r
	}
	freshness := r.SampledAt
	if r.VerifiedAt != nil {
		freshness = r.VerifiedAt
	}
	if freshness != nil {
		r.State = "current"
		if now.Sub(*freshness) > staleAfter {
			r.State = "stale"
		}
		observed := now.UTC()
		r.ObservedAt = &observed
	}
	return r
}

func activitySetWithHistory(current []PublishedActivity, times []time.Time, history []PublishedActivity) ActivitySet {
	all := make([]PublishedActivity, 0, len(current)+len(history))
	all = append(all, history...)
	all = append(all, current...)
	return ActivitySet{Coverage: "partial", Observations: all[len(history):], StaleObservations: all[:len(history)], times: times, all: all, history: len(history)}
}

func oldestTime(times []time.Time) time.Time {
	oldest := times[0]
	for _, at := range times {
		if at.Before(oldest) {
			oldest = at
		}
	}
	return oldest
}
func sortTimed[T any](values []T, times []time.Time) ([]T, []time.Time) {
	order := make([]int, len(times))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool { return times[order[i]].Before(times[order[j]]) })
	sorted := make([]T, len(values))
	stamps := make([]time.Time, len(times))
	for i, position := range order {
		sorted[i] = values[position]
		stamps[i] = times[position]
	}
	return sorted, stamps
}

// Rendering only looks up this station's immutable prepared values and evaluates
// freshness from their retained source time. It never scans other stations.
func (p *publication) apply(row Row, now time.Time, staleAfter time.Duration) Row {
	return p.applyWithNative(row, now, staleAfter, true)
}

func (p *publication) applyWithNative(row Row, now time.Time, staleAfter time.Duration, nativeAllowed bool) Row {
	row.ResourceProfiles = p.resourceProfileReading(row.Name, now, staleAfter, nativeAllowed)
	rows := p.prepared
	if !nativeAllowed {
		rows = p.preparedWithoutNative
	}
	prepared, ok := rows[row.Name]
	if !ok {
		return row
	}
	row.Assignments = refreshPublicationReading(prepared.Assignments, now, staleAfter)
	row.Activity = refreshPublicationReading(prepared.Activity, now, staleAfter)
	row.Availability = refreshPublicationReading(prepared.Availability, now, staleAfter)
	return row
}

func publicationEmitter(emit func(View) error, p *publication, readErr error, staleAfter time.Duration) func(View) error {
	return publicationEmitterWithPolicy(emit, p, readErr, staleAfter, nil)
}

func publicationEmitterWithPolicy(emit func(View) error, p *publication, readErr error, staleAfter time.Duration, nativeAllowed func(string) bool) func(View) error {
	return func(v View) error {
		// Overlay even the initial frame: a slow telemetry probe cannot delay an
		// independently supplied assignment or activity observation for that row.
		for i, row := range v.Stations {
			if readErr != nil || p == nil {
				row.Assignments = Unknown("configured observation publication unavailable or invalid")
				row.Activity = Unknown("configured observation publication unavailable or invalid")
				row.Availability = Unknown("configured observation publication unavailable or invalid")
				row.ResourceProfiles = Unknown("configured resource-profile publication unavailable or invalid")
			} else {
				allowed := nativeAllowed == nil || nativeAllowed(row.Name)
				row = p.applyWithNative(row, v.RefreshedAt, staleAfter, allowed)
			}
			v.Stations[i] = row
		}
		return emit(v)
	}
}

func publicationSummary(r Reading) string {
	parts := []string{}
	total := 0
	switch value := r.Value.(type) {
	case AssignmentSet:
		total = len(value.Placements)
		for i, v := range value.Placements {
			if i == 4 {
				break
			}
			parts = append(parts, "slot "+v.Slot+": "+strings.Join(v.TicketIDs, ","))
		}
	case ActivitySet:
		total = len(value.Observations)
		for i, v := range value.Observations {
			if i == 4 {
				break
			}
			parts = append(parts, "slot "+v.Slot+": "+v.Provider+" "+v.Kind+" "+v.Status)
		}
	case FitSet:
		total = len(value.Observations)
		for i, v := range value.Observations {
			if i == 4 {
				break
			}
			parts = append(parts, "slot "+v.Slot+": "+v.Workload+" "+v.Fit+" ("+v.Scope+")")
		}
	}
	if len(parts) == 0 {
		return r.String()
	}
	if total > len(parts) {
		parts = append(parts, fmt.Sprintf("%d more", total-len(parts)))
	}
	for i, part := range parts {
		runes := []rune(part)
		if len(runes) > 160 {
			parts[i] = string(runes[:160]) + "…"
		}
	}
	verified := ""
	if r.VerifiedAt != nil {
		verified = " worker verified@" + r.VerifiedAt.Format(time.RFC3339)
	}
	return r.String() + verified + " [partial: " + strings.Join(parts, "; ") + "]"
}
