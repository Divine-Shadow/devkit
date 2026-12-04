package fleetdiag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// Ordering survives worker incarnation replacement; observations do not.
type ResourceProfileOrderScope struct {
	Kind                 string  `json:"kind"`
	Station              string  `json:"station"`
	LinuxPhysicalPoolRef string  `json:"linuxPhysicalPoolRef"`
	PairedWindowsPoolRef string  `json:"pairedWindowsPoolRef"`
	Slot                 *string `json:"slot,omitempty"`
}

func (s ResourceProfileScope) orderScope() ResourceProfileOrderScope {
	return ResourceProfileOrderScope{s.Kind, s.Station, s.LinuxPhysicalPoolRef, s.PairedWindowsPoolRef, s.Slot}
}
func (s ResourceProfileOrderScope) valid() bool {
	if !safeName(s.Station) || !boundedText(s.LinuxPhysicalPoolRef) || !boundedText(s.PairedWindowsPoolRef) {
		return false
	}
	if s.Kind == "host-tools" {
		return s.Slot == nil
	}
	return s.Kind == "worker" && s.Slot != nil && boundedText(*s.Slot)
}

// A Scheduler assertion of complete closure, never a timestamp-derived expiry.
// The stable domain binds one owner and exact scope across recurring phases.
type ResourceProfileRetirement struct {
	NamespaceRef     string                     `json:"namespaceRef"`
	OwnerRef         string                     `json:"ownerRef"`
	Scope            ResourceProfileOrderScope  `json:"scope"`
	ThroughSequence  uint64                     `json:"throughSequence"`
	Outstanding      []ResourceProfileException `json:"outstanding,omitempty"`
	DecisionAt       string                     `json:"decisionAt"`
	SourceObservedAt string                     `json:"sourceObservedAt"`
	PublicReceiptRef string                     `json:"publicReceiptRef"`
}
type ResourceProfileException struct {
	ProfileRef    string               `json:"profileRef"`
	PhaseSequence uint64               `json:"phaseSequence"`
	RequestRef    string               `json:"requestRef"`
	PhaseRef      string               `json:"phaseRef"`
	Scope         ResourceProfileScope `json:"scope"`
}

func profileException(r PublishedResourceProfile) ResourceProfileException {
	return ResourceProfileException{r.ProfileRef, r.PhaseSequence, r.RequestRef, r.PhaseRef, r.Scope}
}
func validExceptionScope(s ResourceProfileScope) bool {
	if !s.orderScope().valid() {
		return false
	}
	if s.Kind == "host-tools" {
		return s.WorkerUUID == nil && s.WorkerGeneration == nil
	}
	_, ok := s.worker()
	return ok
}
func sameProfileException(a, b ResourceProfileException) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}
func floorException(f ResourceProfileRetirement, r PublishedResourceProfile) bool {
	for _, e := range f.Outstanding {
		if sameProfileException(e, profileException(r)) {
			return true
		}
	}
	return false
}
func sameRetirementDomain(a, b ResourceProfileRetirement) bool {
	x, _ := json.Marshal([]any{a.NamespaceRef, a.OwnerRef, a.Scope})
	y, _ := json.Marshal([]any{b.NamespaceRef, b.OwnerRef, b.Scope})
	return bytes.Equal(x, y)
}
func sameOwnerProfileScope(a, b ResourceProfileRetirement) bool {
	a.NamespaceRef = ""
	b.NamespaceRef = ""
	return sameRetirementDomain(a, b)
}
func checkProfileDomain(r PublishedResourceProfile, floors []ResourceProfileRetirement) error {
	for _, f := range floors {
		domain := ResourceProfileRetirement{NamespaceRef: r.NamespaceRef, OwnerRef: r.OwnerRef, Scope: r.Scope.orderScope()}
		if sameOwnerProfileScope(f, domain) && f.NamespaceRef != r.NamespaceRef {
			return fmt.Errorf("profile namespace cannot implicitly reset")
		}
		if r.NamespaceRef == f.NamespaceRef && !sameRetirementDomain(f, ResourceProfileRetirement{NamespaceRef: r.NamespaceRef, OwnerRef: r.OwnerRef, Scope: r.Scope.orderScope()}) {
			return fmt.Errorf("resource-profile ordering domain retargeted")
		}
	}
	return nil
}
func readProfileRetirements(raw json.RawMessage, now time.Time) ([]ResourceProfileRetirement, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || profileJSONUnique(raw) != nil {
		return nil, fmt.Errorf("invalid profile retirement field")
	}
	var rows []ResourceProfileRetirement
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&rows) != nil || len(rows) > resourceProfileLimit {
		return nil, fmt.Errorf("invalid profile retirement records")
	}
	seen := map[string]bool{}
	for _, r := range rows {
		decision, ok := sourceTime(r.DecisionAt, now)
		observed, valid := sourceTime(r.SourceObservedAt, now)
		if !boundedText(r.NamespaceRef) || !boundedText(r.OwnerRef) || !boundedText(r.PublicReceiptRef) || !r.Scope.valid() || r.ThroughSequence == 0 || !ok || !valid || observed.Before(decision) || seen[r.NamespaceRef] {
			return nil, fmt.Errorf("invalid profile closed-through claim")
		}
		seen[r.NamespaceRef] = true
		if len(r.Outstanding) > resourceProfileLimit {
			return nil, fmt.Errorf("too many outstanding phase exceptions")
		}
		refs := map[string]bool{}
		serials := map[uint64]bool{}
		for _, e := range r.Outstanding {
			if e.ProfileRef != profileOriginRef(r.NamespaceRef, e.PhaseSequence) || !sameRetirementDomain(r, ResourceProfileRetirement{NamespaceRef: r.NamespaceRef, OwnerRef: r.OwnerRef, Scope: e.Scope.orderScope()}) || !validExceptionScope(e.Scope) || !boundedText(e.ProfileRef) || !boundedText(e.RequestRef) || !boundedText(e.PhaseRef) || e.PhaseSequence == 0 || e.PhaseSequence > r.ThroughSequence || refs[e.ProfileRef] || serials[e.PhaseSequence] {
				return nil, fmt.Errorf("invalid exact phase exception")
			}
			refs[e.ProfileRef] = true
			serials[e.PhaseSequence] = true
		}
	}
	return rows, nil
}
func mergeProfileRetirements(old, incoming []ResourceProfileRetirement, now time.Time, allowUpdates bool) ([]ResourceProfileRetirement, error) {
	joined := map[string]ResourceProfileRetirement{}
	for _, r := range old {
		joined[r.NamespaceRef] = r
	}
	for _, r := range incoming {
		for _, known := range joined {
			if sameOwnerProfileScope(known, r) && known.NamespaceRef != r.NamespaceRef {
				return nil, fmt.Errorf("retirement namespace cannot implicitly reset")
			}
		}
		previous, exists := joined[r.NamespaceRef]
		if exists {
			if !sameRetirementDomain(previous, r) {
				return nil, fmt.Errorf("retirement domain cannot be retargeted")
			}
			if r.ThroughSequence < previous.ThroughSequence {
				return nil, fmt.Errorf("retirement floor cannot regress")
			}
			a, _ := json.Marshal(r)
			b, _ := json.Marshal(previous)
			if bytes.Equal(a, b) {
				continue
			}
			for _, e := range r.Outstanding {
				if e.PhaseSequence <= previous.ThroughSequence {
					found := false
					for _, old := range previous.Outstanding {
						if sameProfileException(old, e) {
							found = true
						}
					}
					if !found {
						return nil, fmt.Errorf("retired phase cannot become an exception")
					}
				}
			}
			before, _ := sourceTime(previous.DecisionAt, now)
			after, _ := sourceTime(r.DecisionAt, now)
			observedBefore, _ := sourceTime(previous.SourceObservedAt, now)
			observedAfter, _ := sourceTime(r.SourceObservedAt, now)
			if !after.After(before) || observedAfter.Before(observedBefore) {
				return nil, fmt.Errorf("retirement advance requires ordered owning evidence")
			}
		}
		if !allowUpdates {
			return nil, fmt.Errorf("stale Scheduler export cannot advance retirement")
		}
		joined[r.NamespaceRef] = r
	}
	if len(joined) > resourceProfileLimit {
		return nil, fmt.Errorf("profile ordering domain bound exceeded")
	}
	keys := make([]string, 0, len(joined))
	for k := range joined {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	result := make([]ResourceProfileRetirement, 0, len(keys))
	for _, k := range keys {
		result = append(result, joined[k])
	}
	return result, nil
}
func mergeProfilePublication(oldData, newData []byte, now time.Time, newer bool) (json.RawMessage, json.RawMessage, bool, error) {
	newProfiles, profilesPresent, err := optionalProfileField(newData, "resourceProfiles")
	if err != nil {
		return nil, nil, false, err
	}
	newFloors, floorsPresent, err := optionalProfileField(newData, "resourceProfileRetirements")
	if err != nil {
		return nil, nil, false, err
	}
	if !profilesPresent && !floorsPresent {
		return nil, nil, false, nil
	}
	oldProfiles, _, err := optionalProfileField(oldData, "resourceProfiles")
	if err != nil {
		return nil, nil, false, err
	}
	oldFloorRaw, _, err := optionalProfileField(oldData, "resourceProfileRetirements")
	if err != nil {
		return nil, nil, false, err
	}
	previous, err := readProfileRetirements(oldFloorRaw, now)
	if err != nil {
		return nil, nil, false, err
	}
	incoming, err := readProfileRetirements(newFloors, now)
	if err != nil {
		return nil, nil, false, err
	}
	floors, err := mergeProfileRetirements(previous, incoming, now, newer)
	if err != nil {
		return nil, nil, false, err
	}
	profiles, err := mergeResourceProfilesWithRetirement(oldProfiles, newProfiles, now, newer, previous, floors)
	if err != nil {
		return nil, nil, false, err
	}
	floorRaw, err := json.Marshal(floors)
	return profiles, floorRaw, true, err
}
