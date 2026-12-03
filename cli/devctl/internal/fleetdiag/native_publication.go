package fleetdiag

import (
	"encoding/json"
	"fmt"
	"time"
)

type nativeBindingInput struct {
	SchemaVersion int               `json:"schemaVersion"`
	Operation     string            `json:"operation"`
	Station       string            `json:"station"`
	Slot          string            `json:"slot"`
	RequestRef    string            `json:"requestRef"`
	Association   nativeAssociation `json:"association"`
	Disposition   string            `json:"disposition,omitempty"`
	ObservedAt    string            `json:"observedAt"`
}
type nativeBindingRow struct {
	Station     string            `json:"station"`
	Slot        string            `json:"slot"`
	RequestRef  string            `json:"requestRef"`
	Association nativeAssociation `json:"association"`
	State       string            `json:"state"`
	ObservedAt  string            `json:"observedAt"`
}

func nativeAllocation(station, slot, request string, a nativeAssociation) AllocationIdentity {
	return AllocationIdentity{WorkerIdentity: WorkerIdentity{Station: station, Slot: slot, UUID: a.WorkerUUID, Generation: a.WorkerGeneration}, RequestRef: request}
}
func (r nativeBindingRow) allocation() AllocationIdentity {
	return nativeAllocation(r.Station, r.Slot, r.RequestRef, r.Association)
}
func (i nativeBindingInput) allocation() AllocationIdentity {
	return nativeAllocation(i.Station, i.Slot, i.RequestRef, i.Association)
}
func (i nativeBindingInput) valid(now time.Time) bool {
	if i.SchemaVersion != 1 || !i.allocation().valid() || !i.Association.valid(now) {
		return false
	}
	if _, ok := sourceTime(i.ObservedAt, now); !ok {
		return false
	}
	return i.Operation == "bind" && i.Disposition == "" || i.Operation == "retire" && (i.Disposition == "ended" || i.Disposition == "unavailable")
}
func (r nativeBindingRow) valid(now time.Time) bool {
	if !r.allocation().valid() || !r.Association.valid(now) {
		return false
	}
	if _, ok := sourceTime(r.ObservedAt, now); !ok {
		return false
	}
	return r.State == "bound" || r.State == "ended" || r.State == "unavailable" || r.State == "conflict"
}

// normalizeNativeBindings uses the same typed identity for reading and writing.
// One latest row/tombstone per allocation rejects delayed earlier associations.
func normalizeNativeBindings(raw json.RawMessage, now time.Time) (map[string]nativeBindingRow, []string, error) {
	entries, err := decodeEntries[nativeBindingRow](raw)
	if err != nil {
		return nil, nil, err
	}
	rows := map[string]nativeBindingRow{}
	order := []string{}
	for _, row := range entries {
		if !row.valid(now) {
			continue
		}
		key := row.allocation().key()
		old, exists := rows[key]
		if !exists {
			order = append(order, key)
			rows[key] = row
			continue
		}
		at, _ := sourceTime(row.Association.AssociatedAt, now)
		previous, _ := sourceTime(old.Association.AssociatedAt, now)
		if at.Before(previous) {
			continue
		}
		if at.After(previous) {
			rows[key] = row
			continue
		}
		if old.Association != row.Association {
			old.State = "conflict"
			rows[key] = old
			continue
		}
		if old.State == "bound" && row.State != "bound" {
			rows[key] = row
		}
	}
	return rows, order, nil
}

func mergeNativeBinding(document map[string]json.RawMessage, input nativeBindingInput, pin *currentWorkerBinding, now time.Time) error {
	if !input.valid(now) {
		return fmt.Errorf("invalid native lifecycle input")
	}
	rows, order, err := normalizeNativeBindings(document["nativeActivityBindings"], now)
	if err != nil {
		return err
	}
	allocation := input.allocation()
	key := allocation.key()
	existing, exists := rows[key]
	requirePin := input.Operation == "bind"
	if input.Operation == "retire" && (!exists || existing.Association != input.Association) {
		at, _ := sourceTime(input.Association.AssociatedAt, now)
		previous, _ := sourceTime(existing.Association.AssociatedAt, now)
		requirePin = !exists || at.After(previous)
	}
	if requirePin && (pin == nil || pin.WorkerIdentity != allocation.WorkerIdentity || pin.Root != input.Association.Root || pin.WorkspaceID != input.Association.WorkspaceID) {
		return fmt.Errorf("native association does not match trusted receiving context")
	}
	if input.Operation == "bind" {
		raw, _ := json.Marshal(document)
		publication, err := parsePublication(raw, now)
		if err != nil {
			return err
		}
		if _, ok := publication.placements[key]; !ok || publication.withdrawn[key] || publication.failures["placements"] != "" {
			return fmt.Errorf("native association has no active exact Scheduler placement")
		}
		if !publication.nativePlacementMatches(nativeBindingRow{Station: input.Station, Slot: input.Slot, RequestRef: input.RequestRef, Association: input.Association}, now) {
			return fmt.Errorf("native association differs from supplied placement actor")
		}
		if publication.conflicts[allocation.slotKey()] {
			return fmt.Errorf("native worker incarnation is ambiguous")
		}
		if worker, ok := publication.workers[allocation.slotKey()]; ok && worker.WorkerIdentity != allocation.WorkerIdentity {
			return fmt.Errorf("native worker incarnation conflicts with current receiving")
		}
		// Absence of a fresh worker sample leaves this row inert until the ordinary
		// independent refresh verifies it. It never becomes an activity observation.
	}
	incoming := nativeBindingRow{Station: input.Station, Slot: input.Slot, RequestRef: input.RequestRef, Association: input.Association, State: "bound", ObservedAt: input.ObservedAt}
	if input.Operation == "retire" {
		incoming.State = input.Disposition
	}
	if exists {
		at, _ := sourceTime(input.Association.AssociatedAt, now)
		before, _ := sourceTime(existing.Association.AssociatedAt, now)
		if at.Before(before) {
			return nil
		}
		if at.Equal(before) {
			if existing.Association != input.Association {
				if input.Operation == "retire" {
					return nil
				}
				incoming = existing
				incoming.State = "conflict"
			} else if existing.State != "bound" || input.Operation == "bind" {
				return nil
			}
		} else if input.Operation == "retire" {
			// An out-of-order terminal for a never-published newer association is still
			// its exact tombstone. It cannot remove a different later successor.
		}
	} else {
		order = append(order, key)
	}
	rows[key] = incoming
	if len(order) > 512 {
		return fmt.Errorf("native binding scope exceeds bounds")
	}
	values := make([]nativeBindingRow, 0, len(order))
	for _, id := range order {
		values = append(values, rows[id])
	}
	document["nativeActivityBindings"], err = json.Marshal(values)
	return err
}
