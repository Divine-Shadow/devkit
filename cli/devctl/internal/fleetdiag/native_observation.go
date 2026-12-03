package fleetdiag

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type nativeReadRecord struct {
	Station       string            `json:"station"`
	Slot          string            `json:"slot"`
	RequestRef    string            `json:"requestRef"`
	Association   nativeAssociation `json:"association"`
	Kind          string            `json:"kind"`
	Status        string            `json:"status"`
	ObservedAt    string            `json:"observedAt"`
	ReaderBinding string            `json:"readerBinding"`
}

func (r nativeReadRecord) binding() nativeBindingRow {
	return nativeBindingRow{Station: r.Station, Slot: r.Slot, RequestRef: r.RequestRef, Association: r.Association}
}
func (r nativeReadRecord) key() string {
	data, _ := json.Marshal([]any{r.binding().allocation(), r.Association})
	return string(data)
}
func nativeReadScopeKey(binding nativeBindingRow, reader string) string {
	data, _ := json.Marshal([]any{binding.allocation(), binding.Association, reader})
	return string(data)
}
func (r nativeReadRecord) scopeKey() string { return nativeReadScopeKey(r.binding(), r.ReaderBinding) }
func (r nativeReadRecord) valid(now time.Time) bool {
	_, valid := sourceTime(r.ObservedAt, now)
	return valid && validNativePinBinding(r.ReaderBinding) && r.binding().allocation().valid() && r.Association.valid(now) && r.Kind == "turn" && (r.Status == "inProgress" || r.Status == "completed" || r.Status == "interrupted" || r.Status == "failed")
}
func (r nativeReadRecord) activity() PublishedActivity {
	return PublishedActivity{AllocationIdentity: r.binding().allocation(), ActivityTarget: ActivityTarget{Provider: r.Association.Provider, Target: r.Association.Target, ThreadID: r.Association.ThreadID, TurnID: r.Association.TurnID, ReadBindingRef: r.Association.ReadBindingRef}, Kind: r.Kind, Status: r.Status, ObservedAt: r.ObservedAt}
}

type nativeReadUpdate struct {
	Binding          nativeBindingRow  `json:"binding"`
	Sample           *nativeReadRecord `json:"sample,omitempty"`
	InvalidateBefore string            `json:"invalidateBefore,omitempty"`
	StaleSeconds     int               `json:"staleSeconds"`
	ReaderBinding    string            `json:"readerBinding"`
}
type nativeReadInvalidation struct {
	Binding       nativeBindingRow `json:"binding"`
	Before        string           `json:"before"`
	ReaderBinding string           `json:"readerBinding"`
}

func normalizeNativeReads(raw json.RawMessage, now time.Time) (map[string]nativeReadRecord, error) {
	records, err := decodeEntries[nativeReadRecord](raw)
	if err != nil {
		return nil, err
	}
	values := map[string]nativeReadRecord{}
	for _, record := range records {
		if !record.valid(now) {
			continue
		}
		key := record.key()
		previous, exists := values[key]
		at, _ := sourceTime(record.ObservedAt, now)
		before, _ := sourceTime(previous.ObservedAt, now)
		if !exists || at.After(before) {
			values[key] = record
		}
	}
	return values, nil
}

func mergeNativeRead(document map[string]json.RawMessage, update nativeReadUpdate, now time.Time) error {
	if update.ReaderBinding == "" && update.Sample != nil {
		update.ReaderBinding = update.Sample.ReaderBinding
	}
	if !update.Binding.valid(now) || !validNativePinBinding(update.ReaderBinding) || update.StaleSeconds < 1 || update.StaleSeconds > 86400 {
		return fmt.Errorf("invalid native observation scope")
	}
	records, err := normalizeNativeReads(document["nativeActivityObservations"], now)
	if err != nil {
		return err
	}
	bindings, _, err := normalizeNativeBindings(document["nativeActivityBindings"], now)
	if err != nil {
		return err
	}
	for key, record := range records {
		row, exists := bindings[record.binding().allocation().key()]
		if !exists || row.Association != record.Association {
			delete(records, key)
		}
	}
	invalidations, err := decodeEntries[nativeReadInvalidation](document["nativeActivityInvalidations"])
	if err != nil {
		return err
	}
	cutoffs := map[string]nativeReadInvalidation{}
	for _, value := range invalidations {
		if !value.Binding.valid(now) || !validNativePinBinding(value.ReaderBinding) {
			continue
		}
		row, exists := bindings[value.Binding.allocation().key()]
		if !exists || row.Association != value.Binding.Association {
			continue
		}
		at, valid := sourceTime(value.Before, now)
		if !valid {
			continue
		}
		key := nativeReadScopeKey(value.Binding, value.ReaderBinding)
		old, exists := cutoffs[key]
		before, _ := sourceTime(old.Before, now)
		if !exists || at.After(before) {
			cutoffs[key] = value
		}
	}
	key := nativeReadRecord{Station: update.Binding.Station, Slot: update.Binding.Slot, RequestRef: update.Binding.RequestRef, Association: update.Binding.Association}.key()
	scopeKey := nativeReadScopeKey(update.Binding, update.ReaderBinding)
	if update.Sample == nil {
		at, valid := sourceTime(update.InvalidateBefore, now)
		if !valid {
			return fmt.Errorf("native failure cutoff required")
		}
		old, exists := cutoffs[scopeKey]
		before, _ := sourceTime(old.Before, now)
		if !exists || at.After(before) {
			cutoffs[scopeKey] = nativeReadInvalidation{Binding: update.Binding, Before: update.InvalidateBefore, ReaderBinding: update.ReaderBinding}
		}
		sample, exists := records[key]
		observed, _ := sourceTime(sample.ObservedAt, now)
		if exists && sample.ReaderBinding == update.ReaderBinding && !observed.After(at) {
			delete(records, key)
		}
	} else {
		sample := *update.Sample
		if !sample.valid(now) || sample.key() != key || sample.ReaderBinding != update.ReaderBinding {
			return fmt.Errorf("native observation does not match exact association")
		}
		rows, _, err := normalizeNativeBindings(document["nativeActivityBindings"], now)
		if err != nil {
			return err
		}
		active, exists := rows[update.Binding.allocation().key()]
		if !exists || active.State != "bound" || active.Association != sample.Association {
			return fmt.Errorf("native association ended or changed during read")
		}
		raw, _ := json.Marshal(document)
		p, err := parsePublication(raw, now)
		if err != nil {
			return err
		}
		if !p.nativePlacementMatches(active, now) {
			return fmt.Errorf("native placement changed during read")
		}
		times, ok := p.workerTimes(active.allocation().WorkerIdentity, now)
		if !ok || now.Sub(oldestTime(times)) > time.Duration(update.StaleSeconds)*time.Second {
			return fmt.Errorf("native worker verification unavailable or stale")
		}
		at, _ := sourceTime(sample.ObservedAt, now)
		cutoff, _ := sourceTime(cutoffs[scopeKey].Before, now)
		if at.After(cutoff) {
			previous, exists := records[key]
			before, _ := sourceTime(previous.ObservedAt, now)
			if !exists || at.After(before) {
				records[key] = sample
			}
		}
	}
	if len(records) > 512 || len(cutoffs) > 512 {
		return fmt.Errorf("native observation scope exceeds bounds")
	}
	ordered := []nativeReadRecord{}
	for _, key := range sortedKeys(records) {
		ordered = append(ordered, records[key])
	}
	document["nativeActivityObservations"], err = json.Marshal(ordered)
	if err != nil {
		return err
	}
	retained := []nativeReadInvalidation{}
	for _, key := range sortedKeys(cutoffs) {
		retained = append(retained, cutoffs[key])
	}
	document["nativeActivityInvalidations"], err = json.Marshal(retained)
	return err
}

func (p *publication) nativePlacementMatches(row nativeBindingRow, now time.Time) bool {
	identity := row.allocation()
	placement, exists := p.placements[identity.key()]
	if !exists || p.withdrawn[identity.key()] || p.failures["placements"] != "" || p.conflicts[identity.slotKey()] {
		return false
	}
	if placement.ActivityTarget != nil {
		target := *placement.ActivityTarget
		a := row.Association
		if !target.valid() || target.Provider != a.Provider || target.Target != a.Target || target.ThreadID != a.ThreadID || target.ReadBindingRef != a.ReadBindingRef || (target.TurnID != "" && target.TurnID != a.TurnID) {
			return false
		}
	}
	return true
}

func (p *publication) prepareNativeActivities(now time.Time) map[string]PublishedActivity {
	result := map[string]PublishedActivity{}
	p.nativeAutoKeys = map[string]bool{}
	p.nativeCoverage = map[string]bool{}
	p.nativeHistory = map[string][]PublishedActivity{}
	for _, key := range sortedKeys(p.nativeReads) {
		record := p.nativeReads[key]
		row, exists := p.nativeBindings[record.binding().allocation().key()]
		if !exists || !record.valid(now) || row.Association != record.Association || !p.nativePlacementMatches(row, now) {
			continue
		}
		if row.State != "bound" && !(row.State == "ended" && record.Status != "inProgress") {
			continue
		}
		activity := record.activity()
		if _, ok := p.workerTimes(row.allocation().WorkerIdentity, now); !ok {
			continue
		}
		p.nativeCoverage[row.Station] = true
		if p.nativePinKeys[row.allocation().WorkerIdentity] != record.ReaderBinding {
			p.nativeHistory[row.Station] = append(p.nativeHistory[row.Station], activity)
			continue
		}
		id := activity.observationKey()
		result[id] = activity
		p.nativeAutoKeys[id] = true
	}
	return result
}
