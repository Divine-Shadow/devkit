package fleetdiag

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode"
)

const resourceProfileLimit = 128

// These are Scheduler decisions, not process measurements or admission results.
type ResourceProfileScope struct {
	Kind                 string  `json:"kind"`
	Station              string  `json:"station"`
	LinuxPhysicalPoolRef string  `json:"linuxPhysicalPoolRef"`
	PairedWindowsPoolRef string  `json:"pairedWindowsPoolRef"`
	Slot                 *string `json:"slot,omitempty"`
	WorkerUUID           *string `json:"workerUuid,omitempty"`
	WorkerGeneration     *string `json:"workerGeneration,omitempty"`
}
type ResourceProfileBudget struct {
	LinuxTotalBytes          *uint64 `json:"linuxTotalBytes"`
	ExternalIncrementalBytes *uint64 `json:"externalIncrementalBytes"`
}
type ResourceProfileActivity struct {
	Status      string `json:"status"`
	OriginalRef string `json:"originalRef"`
	ObservedAt  string `json:"observedAt"`
	ReceiptRef  string `json:"receiptRef"`
}
type ResourceProfileSource struct {
	ObservedAt        string `json:"observedAt"`
	ReceiptRef        string `json:"receiptRef"`
	ObservedGitCommit string `json:"observedGitCommit,omitempty"`
	ObservedTree      string `json:"observedTree,omitempty"`
	SourceRoot        string `json:"sourceRoot,omitempty"`
	EntryReceiptRef   string `json:"entryReceiptRef,omitempty"`
}
type PublishedResourceProfile struct {
	NamespaceRef       string                   `json:"namespaceRef"`
	PhaseSequence      uint64                   `json:"phaseSequence"`
	ProfileRef         string                   `json:"profileRef"`
	OwnerRef           string                   `json:"ownerRef"`
	RequestRef         string                   `json:"requestRef"`
	PhaseRef           string                   `json:"phaseRef"`
	Scope              ResourceProfileScope     `json:"scope"`
	Budget             ResourceProfileBudget    `json:"budget"`
	State              string                   `json:"state"`
	OriginalRefs       []string                 `json:"originalRefs,omitempty"`
	DecisionAt         string                   `json:"decisionAt"`
	SourceObservedAt   string                   `json:"sourceObservedAt"`
	PublicReceiptRef   string                   `json:"publicReceiptRef"`
	ReceiptSHA256      string                   `json:"receiptSha256,omitempty"`
	LifetimeReceiptRef string                   `json:"lifetimeReceiptRef,omitempty"`
	ObservedActivity   *ResourceProfileActivity `json:"observedActivity,omitempty"`
	Source             *ResourceProfileSource   `json:"source,omitempty"`
}

func (s ResourceProfileScope) worker() (WorkerIdentity, bool) {
	if s.Slot == nil || s.WorkerUUID == nil || s.WorkerGeneration == nil {
		return WorkerIdentity{}, false
	}
	w := WorkerIdentity{Station: s.Station, Slot: *s.Slot, UUID: *s.WorkerUUID, Generation: *s.WorkerGeneration}
	return w, w.valid()
}
func profileHex(value string, lengths ...int) bool {
	ok := false
	for _, n := range lengths {
		ok = ok || len(value) == n
	}
	if !ok {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func profileOriginRef(namespace string, sequence uint64) string {
	return fmt.Sprintf("phase:%x", sha256.Sum256([]byte(fmt.Sprintf("%d:%s:%d", len(namespace), namespace, sequence))))
}
func (r PublishedResourceProfile) key() string { return r.ProfileRef }
func (r PublishedResourceProfile) valid(now time.Time) bool {
	for _, v := range []string{r.NamespaceRef, r.ProfileRef, r.OwnerRef, r.RequestRef, r.PhaseRef, r.PublicReceiptRef, r.Scope.LinuxPhysicalPoolRef, r.Scope.PairedWindowsPoolRef} {
		if !boundedText(v) {
			return false
		}
	}
	if r.ProfileRef != profileOriginRef(r.NamespaceRef, r.PhaseSequence) || r.PhaseSequence == 0 || !safeName(r.Scope.Station) || r.Budget.LinuxTotalBytes == nil || r.Budget.ExternalIncrementalBytes == nil {
		return false
	}
	switch r.Scope.Kind {
	case "host-tools":
		if r.Scope.Slot != nil || r.Scope.WorkerUUID != nil || r.Scope.WorkerGeneration != nil {
			return false
		}
	case "worker":
		if _, ok := r.Scope.worker(); !ok {
			return false
		}
	default:
		return false
	}
	switch r.State {
	case "prepared", "queued", "running", "ended", "unknown":
	default:
		return false
	}
	if _, ok := sourceTime(r.DecisionAt, now); !ok {
		return false
	}
	if _, ok := sourceTime(r.SourceObservedAt, now); !ok {
		return false
	}
	if r.ReceiptSHA256 != "" && !profileHex(r.ReceiptSHA256, 64) {
		return false
	}
	if len(r.OriginalRefs) > 16 {
		return false
	}
	seen := map[string]bool{}
	for _, ref := range r.OriginalRefs {
		if !boundedText(ref) || seen[ref] {
			return false
		}
		seen[ref] = true
	}
	if (r.State == "prepared" || r.State == "queued") && len(r.OriginalRefs) != 0 {
		return false
	}
	if r.State == "running" && len(r.OriginalRefs) == 0 {
		return false
	}
	if len(r.OriginalRefs) > 0 && !boundedText(r.LifetimeReceiptRef) {
		return false
	}
	if a := r.ObservedActivity; a != nil {
		if (a.Status != "executing" && a.Status != "settled") || !seen[a.OriginalRef] || !boundedText(a.ReceiptRef) {
			return false
		}
		if _, ok := sourceTime(a.ObservedAt, now); !ok {
			return false
		}
		if a.Status == "executing" && (r.State == "prepared" || r.State == "queued") {
			return false
		}
	}
	if s := r.Source; s != nil {
		if _, ok := sourceTime(s.ObservedAt, now); !ok {
			return false
		}
		if !boundedText(s.ReceiptRef) || (s.ObservedGitCommit != "" && !profileHex(s.ObservedGitCommit, 40, 64)) || (s.ObservedTree != "" && !profileHex(s.ObservedTree, 40, 64)) {
			return false
		}
		if s.SourceRoot != "" && !boundedText(s.SourceRoot) || s.EntryReceiptRef != "" && !boundedText(s.EntryReceiptRef) {
			return false
		}
	}
	return true
}

// encoding/json matches case-equivalent names. Reject ambiguity throughout a
// new profile before a typed decoder can merge sparse objects or discard keys.
func foldedProfileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		least := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next < least {
				least = next
			}
		}
		b.WriteRune(least)
	}
	return b.String()
}
func profileJSONUnique(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var value func(int) error
	value = func(depth int) error {
		if depth > 24 {
			return fmt.Errorf("profile nesting exceeds bound")
		}
		token, err := d.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return fmt.Errorf("invalid profile member")
				}
				name = foldedProfileName(name)
				if seen[name] {
					return fmt.Errorf("ambiguous profile member")
				}
				seen[name] = true
				if err = value(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err = value(depth + 1); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("invalid profile delimiter")
		}
		_, err = d.Token()
		return err
	}
	if err := value(0); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("trailing profile data")
	}
	return nil
}
func optionalProfileField(data []byte, name string) (json.RawMessage, bool, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, false, fmt.Errorf("invalid profile envelope")
	}
	var raw json.RawMessage
	found := false
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return nil, false, err
		}
		var field json.RawMessage
		if err = d.Decode(&field); err != nil {
			return nil, false, err
		}
		if strings.EqualFold(key.(string), name) {
			if found {
				return nil, false, fmt.Errorf("duplicate profile field")
			}
			found = true
			raw = field
		}
	}
	if _, err = d.Token(); err != nil {
		return nil, false, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, false, fmt.Errorf("trailing profile envelope")
	}
	return raw, found, nil
}

type profileClaims struct{ owners, refs map[string]bool }

func claimedProfileHeaders(data []byte) profileClaims {
	result := profileClaims{map[string]bool{}, map[string]bool{}}
	d := json.NewDecoder(bytes.NewReader(data))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return result
	}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return result
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return result
		}
		var text string
		if json.Unmarshal(raw, &text) != nil || !boundedText(text) {
			continue
		}
		if strings.EqualFold(key.(string), "ownerRef") {
			result.owners[text] = true
		}
		if strings.EqualFold(key.(string), "profileRef") {
			result.refs[text] = true
		}
	}
	return result
}
func readResourceProfiles(raw json.RawMessage, now time.Time) ([]PublishedResourceProfile, int, error) {
	if len(raw) == 0 {
		return nil, 0, nil
	}
	var entries []json.RawMessage
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &entries) != nil || len(entries) > resourceProfileLimit {
		return nil, 0, fmt.Errorf("invalid profile array")
	}
	good := map[string]PublishedResourceProfile{}
	counts := map[string]int{}
	blocked := map[string]bool{}
	rejected := 0
	badClaims := []profileClaims{}
	for _, entry := range entries {
		key := ""
		var r PublishedResourceProfile
		d := json.NewDecoder(bytes.NewReader(entry))
		d.DisallowUnknownFields()
		if profileJSONUnique(entry) != nil || d.Decode(&r) != nil || !r.valid(now) {
			rejected++
			badClaims = append(badClaims, claimedProfileHeaders(entry))
			continue
		}
		key = r.key()
		counts[key]++
		if counts[key] > 1 {
			blocked[key] = true
			rejected++
			continue
		}
		good[key] = r
	}
	keys := make([]string, 0, len(good))
	for key := range good {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := []PublishedResourceProfile{}
	for _, key := range keys {
		for _, claim := range badClaims {
			if claim.refs[good[key].ProfileRef] {
				blocked[key] = true
				break
			}
		}
		if !blocked[key] {
			result = append(result, good[key])
		}
	}
	return result, rejected, nil
}

func sameProfileScope(a, b PublishedResourceProfile) bool {
	x, _ := json.Marshal([]any{a.NamespaceRef, a.PhaseSequence, a.OwnerRef, a.RequestRef, a.PhaseRef, a.Scope})
	y, _ := json.Marshal([]any{b.NamespaceRef, b.PhaseSequence, b.OwnerRef, b.RequestRef, b.PhaseRef, b.Scope})
	return bytes.Equal(x, y)
}
func sameProfileLifecycle(a, b PublishedResourceProfile) bool {
	x, _ := json.Marshal([]any{a.Budget, a.State, a.OriginalRefs, a.DecisionAt, a.SourceObservedAt, a.PublicReceiptRef, a.ReceiptSHA256, a.LifetimeReceiptRef})
	y, _ := json.Marshal([]any{b.Budget, b.State, b.OriginalRefs, b.DecisionAt, b.SourceObservedAt, b.PublicReceiptRef, b.ReceiptSHA256, b.LifetimeReceiptRef})
	return bytes.Equal(x, y)
}
func profileActivityAt(r PublishedResourceProfile, now time.Time) time.Time {
	if r.ObservedActivity == nil {
		return time.Time{}
	}
	at, _ := sourceTime(r.ObservedActivity.ObservedAt, now)
	return at
}
func profileSourceAt(r PublishedResourceProfile, now time.Time) time.Time {
	if r.Source == nil {
		return time.Time{}
	}
	at, _ := sourceTime(r.Source.ObservedAt, now)
	return at
}
func mergeResourceProfiles(oldRaw, newRaw json.RawMessage, now time.Time, allowUpdates bool) (json.RawMessage, error) {
	return mergeResourceProfilesWithRetirement(oldRaw, newRaw, now, allowUpdates, nil, nil)
}
func mergeResourceProfilesWithRetirement(oldRaw, newRaw json.RawMessage, now time.Time, allowUpdates bool, previousFloors, floors []ResourceProfileRetirement) (json.RawMessage, error) {
	old, rejected, err := readResourceProfiles(oldRaw, now)
	if err != nil || rejected != 0 {
		return nil, fmt.Errorf("invalid retained resource profiles")
	}
	incoming, rejected, err := readResourceProfiles(newRaw, now)
	if err != nil || rejected != 0 {
		return nil, fmt.Errorf("invalid incoming resource profiles")
	}
	joined := map[string]PublishedResourceProfile{}
	for _, r := range old {
		joined[r.key()] = r
	}
	for _, r := range incoming {
		if err := checkProfileDomain(r, floors); err != nil {
			return nil, err
		}
		retired := false
		for _, f := range previousFloors {
			if r.NamespaceRef == f.NamespaceRef && r.PhaseSequence <= f.ThroughSequence && !floorException(f, r) {
				retired = true
				break
			}
		}
		if retired {
			if r.State == "ended" {
				continue
			}
			return nil, fmt.Errorf("retired resource profile cannot return")
		}
		key := r.key()
		previous, exists := joined[key]
		if !allowUpdates && r.State != "ended" {
			continue
		}
		if !exists {
			joined[key] = r
			continue
		}
		if !sameProfileScope(previous, r) {
			return nil, fmt.Errorf("profile scope cannot be retargeted")
		}
		if previous.State == "ended" && r.State != "ended" {
			continue
		}
		before, _ := sourceTime(previous.DecisionAt, now)
		after, _ := sourceTime(r.DecisionAt, now)
		oldObserved, _ := sourceTime(previous.SourceObservedAt, now)
		newObserved, _ := sourceTime(r.SourceObservedAt, now)
		newer := after.After(before) || after.Equal(before) && newObserved.After(oldObserved)
		metadataNewer := sameProfileLifecycle(previous, r) && (profileActivityAt(r, now).After(profileActivityAt(previous, now)) || profileSourceAt(r, now).After(profileSourceAt(previous, now)))
		newer = newer || metadataNewer
		if r.State != "ended" && !newer {
			continue
		}
		if previous.State == "ended" && !newer {
			continue
		}
		budgetChanged := *r.Budget.LinuxTotalBytes != *previous.Budget.LinuxTotalBytes || *r.Budget.ExternalIncrementalBytes != *previous.Budget.ExternalIncrementalBytes
		if budgetChanged && !after.After(before) {
			return nil, fmt.Errorf("budget repricing requires a new Scheduler decision time")
		}
		if len(previous.OriginalRefs) > 0 && (r.State == "prepared" || r.State == "queued") {
			return nil, fmt.Errorf("issued phase cannot return to demand-only state")
		}
		if len(r.OriginalRefs) < len(previous.OriginalRefs) {
			return nil, fmt.Errorf("profile lifetime originals cannot disappear")
		}
		for i, ref := range previous.OriginalRefs {
			if r.OriginalRefs[i] != ref {
				return nil, fmt.Errorf("profile lifetime originals cannot be replaced")
			}
		}
		active := ""
		if len(r.OriginalRefs) > 0 {
			active = r.OriginalRefs[len(r.OriginalRefs)-1]
		}
		if previous.ObservedActivity != nil {
			keep := r.ObservedActivity == nil
			if !keep {
				oldActive := previous.ObservedActivity.OriginalRef == active
				newActive := r.ObservedActivity.OriginalRef == active
				keep = oldActive && !newActive || (oldActive == newActive && profileActivityAt(previous, now).After(profileActivityAt(r, now)))
			}
			if keep {
				r.ObservedActivity = previous.ObservedActivity
			}
		}
		if previous.Source != nil && (r.Source == nil || profileSourceAt(previous, now).After(profileSourceAt(r, now))) {
			r.Source = previous.Source
		}
		if !r.valid(now) {
			return nil, fmt.Errorf("merged resource profile is invalid")
		}
		joined[key] = r
	}

	positions := map[string]map[uint64]string{}
	domains := map[string]ResourceProfileRetirement{}
	for key, r := range joined {
		domain := ResourceProfileRetirement{NamespaceRef: r.NamespaceRef, OwnerRef: r.OwnerRef, Scope: r.Scope.orderScope()}
		if old, exists := domains[r.NamespaceRef]; exists && !sameRetirementDomain(old, domain) {
			return nil, fmt.Errorf("phase ordering domain has conflicting scope")
		}
		for _, known := range domains {
			if sameOwnerProfileScope(known, domain) && known.NamespaceRef != domain.NamespaceRef {
				return nil, fmt.Errorf("owner scope already has a stable phase namespace")
			}
		}
		domains[r.NamespaceRef] = domain
		if err := checkProfileDomain(r, floors); err != nil {
			return nil, err
		}
		if positions[r.NamespaceRef] == nil {
			positions[r.NamespaceRef] = map[uint64]string{}
		}
		if other, exists := positions[r.NamespaceRef][r.PhaseSequence]; exists && other != key {
			return nil, fmt.Errorf("phase serial reused")
		}
		positions[r.NamespaceRef][r.PhaseSequence] = key
		for _, f := range floors {
			if r.NamespaceRef == f.NamespaceRef && r.PhaseSequence <= f.ThroughSequence {
				if r.State != "ended" {
					if !floorException(f, r) {
						return nil, fmt.Errorf("unresolved phase requires exact retirement exception")
					}
				} else {
					delete(joined, key)
				}
			}
		}
	}
	for i, f := range floors {
		kept := make([]ResourceProfileException, 0, len(f.Outstanding))
		for _, e := range f.Outstanding {
			r, exists := joined[e.ProfileRef]
			if exists && r.NamespaceRef == f.NamespaceRef && sameProfileException(profileException(r), e) {
				kept = append(kept, e)
				continue
			}
			// Ended entries were compacted above. Verify their accepted terminal from the
			// validated old/incoming records, never infer closure from mere absence.
			ended := false
			for _, rows := range [][]PublishedResourceProfile{old, incoming} {
				for _, r := range rows {
					if r.NamespaceRef == f.NamespaceRef && sameProfileException(profileException(r), e) && r.State == "ended" {
						ended = true
					}
				}
			}
			if !ended {
				return nil, fmt.Errorf("retirement exception has no retained outstanding phase or accepted end")
			}
		}
		floors[i].Outstanding = kept
	}
	if len(joined) > resourceProfileLimit {
		return nil, fmt.Errorf("profile scope exceeds bound")
	}
	keys := make([]string, 0, len(joined))
	for key := range joined {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := []PublishedResourceProfile{}
	for _, key := range keys {
		result = append(result, joined[key])
	}
	return json.Marshal(result)
}

type ResourceProfileView struct {
	Decision            PublishedResourceProfile `json:"decision"`
	ScopeState          string                   `json:"scopeState"`
	ObservedActivity    Reading                  `json:"observedActivity"`
	SourceObservation   Reading                  `json:"sourceObservation"`
	NeedsReconciliation bool                     `json:"needsReconciliation"`
}
type ResourceProfileSet struct {
	Coverage        string                `json:"coverage"`
	Profiles        []ResourceProfileView `json:"profiles"`
	RejectedRecords int                   `json:"rejectedRecords,omitempty"`
}

func (p *publication) indexResourceProfiles(data []byte, now time.Time) {
	p.profileRows = map[string][]PublishedResourceProfile{}
	raw, present, err := optionalProfileField(data, "resourceProfiles")
	p.profilePresent = present || err != nil
	if err != nil {
		p.profileFailure = "ambiguous resource-profile publication"
		return
	}
	records, rejected, err := readResourceProfiles(raw, now)
	p.profileRejected = rejected
	if err != nil {
		p.profileFailure = "invalid resource-profile publication"
		return
	}
	floorRaw, _, floorErr := optionalProfileField(data, "resourceProfileRetirements")
	floors, err := readProfileRetirements(floorRaw, now)
	if floorErr != nil || err != nil {
		p.profileFailure = "invalid resource-profile retirement source"
		return
	}
	blockedOrigins := map[string]bool{}
	for i, a := range records {
		for _, b := range records[i+1:] {
			x := ResourceProfileRetirement{NamespaceRef: a.NamespaceRef, OwnerRef: a.OwnerRef, Scope: a.Scope.orderScope()}
			y := ResourceProfileRetirement{NamespaceRef: b.NamespaceRef, OwnerRef: b.OwnerRef, Scope: b.Scope.orderScope()}
			if a.NamespaceRef == b.NamespaceRef && (!sameRetirementDomain(x, y) || a.PhaseSequence == b.PhaseSequence) || sameOwnerProfileScope(x, y) && a.NamespaceRef != b.NamespaceRef {
				blockedOrigins[a.ProfileRef] = true
				blockedOrigins[b.ProfileRef] = true
			}
		}
	}
	for _, r := range records {
		if blockedOrigins[r.ProfileRef] {
			p.profileRejected++
			continue
		}
		if checkProfileDomain(r, floors) != nil {
			p.profileRejected++
			continue
		}
		retired := false
		for _, f := range floors {
			if r.NamespaceRef == f.NamespaceRef && r.PhaseSequence <= f.ThroughSequence && !floorException(f, r) {
				retired = true
				break
			}
		}
		if retired {
			p.profileRejected++
			continue
		}
		p.profileRows[r.Scope.Station] = append(p.profileRows[r.Scope.Station], r)
	}
}
func profileObservation(source, at string, value any, now time.Time, stale time.Duration) Reading {
	stamp, ok := sourceTime(at, now)
	if !ok {
		return Unknown("resource-profile observation time invalid")
	}
	state := "current"
	if now.Sub(stamp) > stale {
		state = "stale"
	}
	return Reading{State: state, Source: source, SampledAt: &stamp, Value: value}
}
func (p *publication) resourceProfileReading(station string, now time.Time, stale time.Duration, workerObservationAllowed bool) Reading {
	unknown := func(detail string) Reading {
		r := Unknown(detail)
		if p.profilePresent {
			r.Source = "Scheduler resource-profile decisions"
		}
		return r
	}
	if p.profileFailure != "" {
		return unknown(p.profileFailure)
	}
	rows := p.profileRows[station]
	if len(rows) == 0 {
		return unknown("no validated resource profile in partial Scheduler coverage")
	}
	set := ResourceProfileSet{Coverage: "partial", RejectedRecords: p.profileRejected}
	for _, r := range rows {
		v := ResourceProfileView{Decision: r, ScopeState: "declared_host_tools", ObservedActivity: Unknown("no supported phase activity observation supplied"), SourceObservation: Unknown("no source or entry observation supplied")}
		scopeCurrent := true
		if r.Scope.Kind == "worker" {
			v.ScopeState = "unknown"
			scopeCurrent = false
			worker, _ := r.Scope.worker()
			_, times, ok := p.placementTimes(AllocationIdentity{WorkerIdentity: worker, RequestRef: r.RequestRef}, now)
			if workerObservationAllowed && ok && len(times) > 0 && now.Sub(oldestTime(times)) <= stale {
				v.ScopeState = "current"
				scopeCurrent = true
			}
		}
		if a := r.ObservedActivity; a != nil {
			v.ObservedActivity = profileObservation("Scheduler supported phase observation", a.ObservedAt, *a, now, stale)
			if v.ObservedActivity.State != "current" || !scopeCurrent {
				v.ObservedActivity.State = "unknown"
				v.ObservedActivity.Detail = "observation expired or current scope unmatched; no capacity release inferred"
			}
			if len(r.OriginalRefs) > 0 && a.OriginalRef != r.OriginalRefs[len(r.OriginalRefs)-1] {
				v.ObservedActivity.State = "historical"
				v.ObservedActivity.Detail = "observation belongs to an earlier serial original"
			}
			if r.State == "ended" {
				v.ObservedActivity.State = "historical"
				v.ObservedActivity.Detail = "phase ended by owning lifecycle decision"
			}
		}
		if r.Source != nil {
			v.SourceObservation = profileObservation("reported source/entry observation; no approval inference", r.Source.ObservedAt, *r.Source, now, stale)
			if !scopeCurrent {
				v.SourceObservation.State = "unknown"
				v.SourceObservation.Detail = "current worker scope unmatched or policy suppressed; reported history retained"
			}
			if r.State == "ended" {
				v.SourceObservation.State = "historical"
				v.SourceObservation.Detail = "phase ended; source and entry observation retained as history"
			}
		}
		v.NeedsReconciliation = r.State != "ended" && (r.State == "unknown" || !scopeCurrent || r.State == "running" && (v.ObservedActivity.State != "current" || r.ObservedActivity == nil || r.ObservedActivity.Status != "executing"))
		set.Profiles = append(set.Profiles, v)
	}
	return Reading{State: "current", Source: "Scheduler resource-profile decisions", Value: set, Detail: "partial retained phase decisions; activity ages independently; budgets are not measured usage, free capacity, or an admission result"}
}

func resourceProfileSummary(reading Reading) string {
	set, ok := reading.Value.(ResourceProfileSet)
	if !ok || len(set.Profiles) == 0 {
		if reading.State == "" {
			return "unknown"
		}
		return reading.State
	}
	parts := []string{}
	for i, v := range set.Profiles {
		if i == 2 {
			break
		}
		r := v.Decision
		if r.Budget.LinuxTotalBytes == nil || r.Budget.ExternalIncrementalBytes == nil {
			parts = append(parts, "unknown budget")
			continue
		}
		text := r.State + " planned " + healthBytes(*r.Budget.LinuxTotalBytes) + "/ext" + healthBytes(*r.Budget.ExternalIncrementalBytes)
		if v.ScopeState == "unknown" {
			text += " scope-unknown"
		}
		text += " activity=" + v.ObservedActivity.State
		if v.NeedsReconciliation {
			text += " reconcile"
		}
		parts = append(parts, text)
	}
	if len(set.Profiles) > 2 {
		parts = append(parts, fmt.Sprintf("+%d profiles", len(set.Profiles)-2))
	}
	return strings.Join(parts, "; ")
}
func resourceProfileSourceSummary(reading Reading) string {
	set, ok := reading.Value.(ResourceProfileSet)
	if !ok {
		return "unknown"
	}
	for _, v := range set.Profiles {
		if v.Decision.Source != nil {
			return "reported/" + v.SourceObservation.State
		}
	}
	return "unknown"
}
func resourceProfilePoolsSummary(reading Reading) string {
	set, ok := reading.Value.(ResourceProfileSet)
	if !ok || len(set.Profiles) == 0 {
		return "unknown"
	}
	parts := []string{}
	for i, v := range set.Profiles {
		if i == 2 {
			break
		}
		parts = append(parts, "linux="+v.Decision.Scope.LinuxPhysicalPoolRef+" / windows="+v.Decision.Scope.PairedWindowsPoolRef)
	}
	return strings.Join(parts, "; ")
}
