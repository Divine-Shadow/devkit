package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
	"devkit/cli/devctl/internal/sshauthority"
)

type windowsResourceReader func(context.Context, fleetmode.Station) Reading

// Optional Windows resource reads are independent of the mode guard. A denied
// CIM query or an old agent without this verb cannot erase verified mode facts
// or become a prerequisite for Linux/guest collection.
func withWindowsResources(base Collector, bindings map[string]fleetmode.Station, read windowsResourceReader, guard *modeGuard) Collector {
	return func(ctx context.Context, station Station) Row {
		binding, ok := bindings[station.Name]
		_, excluded := guard.excluded[station.Name]
		if !ok || excluded {
			return base(ctx, station)
		}
		answer := make(chan Reading, 1)
		go func() { answer <- read(ctx, binding) }()
		row := base(ctx, station)
		row.WindowsResources = <-answer
		if row.WindowsResources.Outcome == "cleanup_failed" {
			guard.resourceCleanup.Store(true)
		}
		return row
	}
}

func windowsResourcesReader(timeout, stale time.Duration) windowsResourceReader {
	timeout = windowsResourceTimeout(timeout)
	return func(parent context.Context, station fleetmode.Station) Reading {
		reading := Unknown("optional Windows resource observation unavailable")
		reading.Source = "fleet-mode Windows resources"
		reading.Endpoint = station.Host
		ctx, stop := context.WithTimeout(parent, timeout)
		defer stop()
		authority, err := sshauthority.Package()
		if err != nil {
			return reading
		}
		args, err := windowsAgentArguments(station, "resources")
		if err != nil {
			return reading
		}
		output, code, outcome := runConfiguredProbe(ctx, authority.Executable(), args...)
		now := time.Now().UTC()
		reading.ObservedAt = &now
		reading.Outcome = outcome
		if (code != 0 && code != 1) || (outcome != "verified_exit" && outcome != "probe_failed") {
			return reading
		}
		return parseWindowsResourceResult(output, code, station, now, stale)
	}
}

func windowsResourceTimeout(timeout time.Duration) time.Duration {
	if timeout < 12*time.Second {
		return 12 * time.Second
	}
	return timeout
}

func sanitizeWindowsFact[T any](fact fleetmode.ResourceFact[T], now time.Time, stale time.Duration) fleetmode.ResourceFact[T] {
	if fact.State != "current" || fact.Value == nil || !boundedText(fact.Source) {
		fact.State = "unknown"
		fact.Value = nil
		return fact
	}
	at, ok := sourceTime(fact.ObservedAt, now)
	if !ok {
		fact.State = "unknown"
		fact.Value = nil
		fact.Detail = "invalid resource source time"
		return fact
	}
	if now.Sub(at) > stale {
		fact.State = "stale"
	}
	return fact
}

func parseWindowsResources(output string, station fleetmode.Station, now time.Time, stale time.Duration) Reading {
	return parseWindowsResourceResult(output, 0, station, now, stale)
}

func parseWindowsResourceResult(output string, code int, station fleetmode.Station, now time.Time, stale time.Duration) Reading {
	reading := Unknown("invalid or unverified optional Windows resource result")
	reading.Source = "fleet-mode Windows resources"
	reading.Endpoint = station.Host
	reading.ObservedAt = &now
	reading.resourceStaleAfter = stale
	if len(output) > 256<<10 {
		return reading
	}
	var wire windowsStationResourceWire
	d := json.NewDecoder(strings.NewReader(output))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || d.Decode(new(any)) != io.EOF || wire.Mode != "resources" || !strings.EqualFold(wire.Name, station.Name) || !strings.EqualFold(wire.Hostname, station.ExpectedHostname) || wire.Resources == nil || wire.Resources.SchemaVersion != 1 {
		return reading
	}
	if !(code == 0 && wire.Error == "" && !wire.Resources.CleanupFailed) && !(code == 1 && wire.Error != "" && wire.Resources.CleanupFailed) {
		return reading
	}
	value := wire.Resources.WindowsResources
	value.BackingVolumes = make([]fleetmode.BackingVolume, len(wire.Resources.BackingVolumes))
	for i, volume := range wire.Resources.BackingVolumes {
		value.BackingVolumes[i] = volume.BackingVolume
	}
	value.PhysicalAvailableBytes = sanitizeWindowsFact(value.PhysicalAvailableBytes, now, stale)
	value.CommitLimitBytes = sanitizeWindowsFact(value.CommitLimitBytes, now, stale)
	value.CommittedBytes = sanitizeWindowsFact(value.CommittedBytes, now, stale)
	value.CommitHeadroomBytes = sanitizeWindowsFact(value.CommitHeadroomBytes, now, stale)
	if value.CommitHeadroomBytes.Value != nil && (value.CommitLimitBytes.Value == nil || value.CommittedBytes.Value == nil || value.CommitHeadroomBytes.ObservedAt != value.CommitLimitBytes.ObservedAt || value.CommitLimitBytes.ObservedAt != value.CommittedBytes.ObservedAt || *value.CommitLimitBytes.Value < *value.CommittedBytes.Value || *value.CommitHeadroomBytes.Value != *value.CommitLimitBytes.Value-*value.CommittedBytes.Value) {
		value.CommitHeadroomBytes.State = "unknown"
		value.CommitHeadroomBytes.Value = nil
		value.CommitHeadroomBytes.Detail = "commit headroom is not a valid same-sample difference"
	}
	value.AutomaticManagedPagefile = sanitizeWindowsFact(value.AutomaticManagedPagefile, now, stale)
	value.PagefileSettings = sanitizeWindowsFact(value.PagefileSettings, now, stale)
	value.PagefileUsage = sanitizeWindowsFact(value.PagefileUsage, now, stale)
	if value.PagefileSettings.Value != nil {
		if len(*value.PagefileSettings.Value) > 16 {
			value.PagefileSettings.State = "unknown"
			value.PagefileSettings.Value = nil
		} else {
			for _, row := range *value.PagefileSettings.Value {
				if !boundedText(row.Name) {
					value.PagefileSettings.State = "unknown"
					value.PagefileSettings.Value = nil
					break
				}
			}
		}
	}
	if value.PagefileUsage.Value != nil {
		if len(*value.PagefileUsage.Value) > 16 {
			value.PagefileUsage.State = "unknown"
			value.PagefileUsage.Value = nil
		} else {
			for _, row := range *value.PagefileUsage.Value {
				if !boundedText(row.Name) {
					value.PagefileUsage.State = "unknown"
					value.PagefileUsage.Value = nil
					break
				}
			}
		}
	}
	if len(value.BackingVolumes) > 32 {
		value.BackingVolumes = []fleetmode.BackingVolume{unverifiedWindowsVolume("too many optional volume records")}
	}
	for i := range value.BackingVolumes {
		volume := &value.BackingVolumes[i]
		if (volume.Kind != "pagefile" && volume.Kind != "configured_wsl_vhd") || (volume.ConfiguredPath != "" && !boundedText(volume.ConfiguredPath)) || !boundedText(volume.BindingSource) || (volume.VolumePath != "" && !boundedText(volume.VolumePath)) {
			*volume = unverifiedWindowsVolume("invalid optional volume record")
			continue
		}
		volume.AvailableToCallerBytes = sanitizeWindowsFact(volume.AvailableToCallerBytes, now, stale)
		volume.TotalFreeBytes = sanitizeWindowsFact(volume.TotalFreeBytes, now, stale)
		volume.TotalBytesForCaller = sanitizeWindowsFact(volume.TotalBytesForCaller, now, stale)
		volume.Diagnostic = sanitizeWindowsDiagnostic(volume.Diagnostic)
		if volume.Diagnostic != nil {
			volume.AvailableToCallerBytes = failedWindowsVolumeFact(volume.AvailableToCallerBytes)
			volume.TotalFreeBytes = failedWindowsVolumeFact(volume.TotalFreeBytes)
			volume.TotalBytesForCaller = failedWindowsVolumeFact(volume.TotalBytesForCaller)
		}
		validateWindowsVolumeScope(volume, value.PagefileUsage, now, stale)
	}
	// Neither pagefile policy/maxima nor volume free warrants a future growth claim.
	value.FuturePagefileGrowthBytes = fleetmode.ResourceFact[uint64]{State: "unknown", Source: "not supplied", Detail: "policy, configuration and volume free are not future commit capacity"}
	reading.State = "current"
	reading.Outcome = "verified_resource_response"
	reading.Value = value
	if value.CleanupFailed {
		reading.Outcome = "cleanup_failed"
	}
	reading.Detail = "partial Windows resource observation; fields retain independent source times and scopes"
	return reading
}

func failedWindowsVolumeFact(value fleetmode.ResourceFact[uint64]) fleetmode.ResourceFact[uint64] {
	value.State = "unknown"
	value.Value = nil
	value.Detail = "volume rejected: native or helper failure diagnostic"
	return value
}

func validateWindowsVolumeScope(volume *fleetmode.BackingVolume, usage fleetmode.ResourceFact[[]fleetmode.PagefileUsage], now time.Time, stale time.Duration) {
	valid := false
	oldBinding := false
	switch volume.IdentityScope {
	case "": // Existing retained-file responses predate the explicit scope field.
		valid = volume.BindingObservedAt == ""
	case "retained_file":
		valid = volume.Kind == "configured_wsl_vhd" && volume.BindingObservedAt == ""
	case "cim_path_os_volume":
		at, ok := sourceTime(volume.BindingObservedAt, now)
		valid = ok && volume.Kind == "pagefile" && volume.BindingSource == "Win32_PageFileUsage.Name" && fleetmode.IsResourcePagefilePath(volume.ConfiguredPath) && fleetmode.IsResourceVolumeGUID(volume.VolumePath)
		valid = valid && (usage.State == "current" || usage.State == "stale") && usage.Value != nil && usage.Source == "Win32_PageFileUsage (reported MB)" && usage.ObservedAt == volume.BindingObservedAt
		if valid {
			matches := 0
			for _, row := range *usage.Value {
				if strings.EqualFold(row.Name, volume.ConfiguredPath) {
					matches++
				}
			}
			valid = matches == 1
		}
		for _, fact := range []fleetmode.ResourceFact[uint64]{volume.AvailableToCallerBytes, volume.TotalFreeBytes, volume.TotalBytesForCaller} {
			if fact.Value != nil {
				counterAt, counterOK := sourceTime(fact.ObservedAt, now)
				valid = valid && counterOK && !at.After(counterAt)
			}
		}
		oldBinding = valid && now.Sub(at) > stale
	}
	for _, fact := range []*fleetmode.ResourceFact[uint64]{&volume.AvailableToCallerBytes, &volume.TotalFreeBytes, &volume.TotalBytesForCaller} {
		if !valid {
			fact.State = "unknown"
			fact.Value = nil
			fact.Detail = "unverified resource volume identity scope"
		} else if oldBinding && fact.State == "current" {
			fact.State = "stale"
		}
	}
}

// Typed ancestors retain encoding/json's field-name matching and strict envelope
// validation. Only the optional volume diagnostic has an independent decoder.
type windowsStationResourceWire struct {
	fleetmode.StationResult
	Resources *windowsResourcesWire `json:"resources"`
}
type windowsResourcesWire struct {
	fleetmode.WindowsResources
	BackingVolumes []windowsVolumeWire `json:"backingVolumes"`
}

type windowsObjectMember struct {
	name string
	data json.RawMessage
}

func windowsObjectMembers(data []byte) ([]windowsObjectMember, error) {
	d := json.NewDecoder(strings.NewReader(string(data)))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return nil, errors.New("invalid resource object")
	}
	var members []windowsObjectMember
	for d.More() {
		token, err = d.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, errors.New("invalid resource member")
		}
		var raw json.RawMessage
		if err = d.Decode(&raw); err != nil {
			return nil, err
		}
		members = append(members, windowsObjectMember{key, raw})
	}
	if _, err = d.Token(); err != nil {
		return nil, err
	}
	if d.Decode(new(any)) != io.EOF {
		return nil, errors.New("trailing resource data")
	}
	return members, nil
}

func ambiguousWindowsPagefileUsage() fleetmode.ResourceFact[[]fleetmode.PagefileUsage] {
	return fleetmode.ResourceFact[[]fleetmode.PagefileUsage]{State: "unknown", Source: "unverified runtime pagefile usage", Detail: "repeated or case-equivalent usage members are ambiguous"}
}

// Usage is now an association source. Do not let encoding/json merge two
// independent observations, including sparse duplicate objects or fact members.
func (w *windowsResourcesWire) UnmarshalJSON(data []byte) error {
	members, err := windowsObjectMembers(data)
	if err != nil {
		return err
	}
	clean := []byte{'{'}
	var usageRaw json.RawMessage
	usageCount := 0
	for _, member := range members {
		if strings.EqualFold(member.name, "pagefileUsage") {
			usageCount++
			usageRaw = member.data
		} else {
			if len(clean) > 1 {
				clean = append(clean, ',')
			}
			key, _ := json.Marshal(member.name)
			clean = append(clean, key...)
			clean = append(clean, ':')
			clean = append(clean, member.data...)
		}
	}
	clean = append(clean, '}')
	type plain windowsResourcesWire
	var value plain
	d := json.NewDecoder(strings.NewReader(string(clean)))
	d.DisallowUnknownFields()
	if err = d.Decode(&value); err != nil {
		return err
	}
	if usageCount > 1 {
		value.PagefileUsage = ambiguousWindowsPagefileUsage()
	} else if usageCount == 1 && strings.TrimSpace(string(usageRaw)) != "null" {
		parts, err := windowsObjectMembers(usageRaw)
		if err != nil {
			return err
		}
		seen := map[string]bool{}
		ambiguous := false
		var rowsRaw json.RawMessage
		for _, part := range parts {
			if strings.EqualFold(part.name, "value") {
				rowsRaw = part.data
			}
			for _, key := range []string{"state", "source", "observedAt", "value", "detail"} {
				if strings.EqualFold(part.name, key) {
					if seen[key] {
						ambiguous = true
					}
					seen[key] = true
					break
				}
			}
		}
		if !ambiguous && len(rowsRaw) > 0 {
			var rows []json.RawMessage
			if err := json.Unmarshal(rowsRaw, &rows); err != nil {
				return err
			}
			for _, row := range rows {
				if strings.TrimSpace(string(row)) == "null" {
					continue
				}
				columns, err := windowsObjectMembers(row)
				if err != nil {
					return err
				}
				seen := map[string]bool{}
				for _, column := range columns {
					for _, key := range []string{"name", "allocatedMB", "currentUsageMB", "peakUsageMB"} {
						if strings.EqualFold(column.name, key) {
							if seen[key] {
								ambiguous = true
							}
							seen[key] = true
							break
						}
					}
				}
			}
		}
		if ambiguous {
			value.PagefileUsage = ambiguousWindowsPagefileUsage()
		} else {
			d := json.NewDecoder(strings.NewReader(string(usageRaw)))
			d.DisallowUnknownFields()
			if err = d.Decode(&value.PagefileUsage); err != nil {
				return err
			}
		}
	}
	*w = windowsResourcesWire(value)
	return nil
}

type windowsVolumeWire struct{ fleetmode.BackingVolume }

func (v *windowsVolumeWire) UnmarshalJSON(data []byte) error {
	*v = windowsVolumeWire{}
	d := json.NewDecoder(strings.NewReader(string(data)))
	token, err := d.Token()
	if err != nil || token != json.Delim('{') {
		return errors.New("invalid volume object")
	}
	fields := make(map[string]json.RawMessage)
	var diagnostic json.RawMessage
	identityFields := map[string]json.RawMessage{}
	identityCounts := map[string]int{}
	matches := 0
	for d.More() {
		token, err = d.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return errors.New("invalid volume member")
		}
		var raw json.RawMessage
		if err = d.Decode(&raw); err != nil {
			return err
		}
		if strings.EqualFold(key, "diagnostic") {
			matches++
			diagnostic = raw
		} else if strings.EqualFold(key, "identityScope") || strings.EqualFold(key, "bindingObservedAt") {
			folded := "identityscope"
			if strings.EqualFold(key, "bindingObservedAt") {
				folded = "bindingobservedat"
			}
			identityCounts[folded]++
			identityFields[folded] = raw
		} else {
			fields[key] = raw
		}
	}
	if _, err = d.Token(); err != nil {
		return err
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("trailing volume data")
	}
	clean, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	strict := json.NewDecoder(strings.NewReader(string(clean)))
	strict.DisallowUnknownFields()
	if err = strict.Decode(&v.BackingVolume); err != nil {
		return err
	}
	invalidIdentity := false
	for key, raw := range identityFields {
		var text *string
		if identityCounts[key] != 1 || json.Unmarshal(raw, &text) != nil || text == nil {
			invalidIdentity = true
			continue
		}
		if key == "identityscope" {
			if *text != "" && *text != "retained_file" && *text != "cim_path_os_volume" {
				invalidIdentity = true
			} else {
				v.IdentityScope = *text
			}
		} else {
			if *text != "" {
				if _, err := time.Parse(time.RFC3339Nano, *text); err != nil {
					invalidIdentity = true
					continue
				}
			}
			v.BindingObservedAt = *text
		}
	}
	if invalidIdentity {
		v.IdentityScope = "unverified_identity_metadata"
		v.BindingObservedAt = ""
	}
	if matches > 1 {
		v.Diagnostic = &fleetmode.ResourceDiagnostic{Stage: "unverified_diagnostic"}
	} else {
		v.Diagnostic = decodeWindowsDiagnostic(diagnostic)
	}
	return nil
}
func decodeWindowsDiagnostic(data json.RawMessage) *fleetmode.ResourceDiagnostic {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	var value fleetmode.ResourceDiagnostic
	d := json.NewDecoder(strings.NewReader(string(data)))
	d.DisallowUnknownFields()
	if d.Decode(&value) != nil || d.Decode(new(any)) != io.EOF {
		return &fleetmode.ResourceDiagnostic{Stage: "unverified_diagnostic"}
	}
	return sanitizeWindowsDiagnostic(&value)
}

func unverifiedWindowsVolume(detail string) fleetmode.BackingVolume {
	unknown := fleetmode.ResourceFact[uint64]{State: "unknown", Source: "unverified optional volume", Detail: detail}
	return fleetmode.BackingVolume{Kind: "unknown", BindingSource: "unverified optional volume", AvailableToCallerBytes: unknown, TotalFreeBytes: unknown, TotalBytesForCaller: unknown}
}

func sanitizeWindowsDiagnostic(value *fleetmode.ResourceDiagnostic) *fleetmode.ResourceDiagnostic {
	if value == nil {
		return nil
	}
	valid := func(text string, required bool) bool {
		if len(text) > 80 || (required && text == "") {
			return false
		}
		for _, c := range text {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
				return false
			}
		}
		return true
	}
	if !valid(value.Stage, true) || !valid(value.Phase, false) || !valid(value.API, false) || !valid(value.HelperOutcome, false) || !valid(value.CleanupOutcome, false) {
		return &fleetmode.ResourceDiagnostic{Stage: "unverified_diagnostic"}
	}
	copy := *value
	return &copy
}

func ageWindowsFact[T any](fact fleetmode.ResourceFact[T], now time.Time, stale time.Duration) fleetmode.ResourceFact[T] {
	if (fact.State != "current" && fact.State != "stale") || fact.Value == nil {
		return fact
	}
	at, ok := sourceTime(fact.ObservedAt, now)
	if !ok {
		fact.State = "unknown"
		fact.Value = nil
		return fact
	}
	fact.State = "current"
	if now.Sub(at) > stale {
		fact.State = "stale"
	}
	return fact
}

func ageWindowsResourceReading(reading Reading, now time.Time) Reading {
	value, ok := reading.Value.(fleetmode.WindowsResources)
	if !ok {
		return reading
	}
	stale := reading.resourceStaleAfter
	if stale <= 0 {
		stale = time.Minute
	}
	value.PhysicalAvailableBytes = ageWindowsFact(value.PhysicalAvailableBytes, now, stale)
	value.CommitLimitBytes = ageWindowsFact(value.CommitLimitBytes, now, stale)
	value.CommittedBytes = ageWindowsFact(value.CommittedBytes, now, stale)
	value.CommitHeadroomBytes = ageWindowsFact(value.CommitHeadroomBytes, now, stale)
	value.AutomaticManagedPagefile = ageWindowsFact(value.AutomaticManagedPagefile, now, stale)
	value.PagefileSettings = ageWindowsFact(value.PagefileSettings, now, stale)
	value.PagefileUsage = ageWindowsFact(value.PagefileUsage, now, stale)
	value.BackingVolumes = append([]fleetmode.BackingVolume(nil), value.BackingVolumes...)
	states := []string{value.PhysicalAvailableBytes.State, value.CommitLimitBytes.State, value.CommittedBytes.State, value.CommitHeadroomBytes.State, value.AutomaticManagedPagefile.State, value.PagefileSettings.State, value.PagefileUsage.State}
	for i := range value.BackingVolumes {
		v := &value.BackingVolumes[i]
		v.AvailableToCallerBytes = ageWindowsFact(v.AvailableToCallerBytes, now, stale)
		v.TotalFreeBytes = ageWindowsFact(v.TotalFreeBytes, now, stale)
		v.TotalBytesForCaller = ageWindowsFact(v.TotalBytesForCaller, now, stale)
		validateWindowsVolumeScope(v, value.PagefileUsage, now, stale)
		states = append(states, v.AvailableToCallerBytes.State, v.TotalFreeBytes.State, v.TotalBytesForCaller.State)
	}
	reading.State = "unknown"
	for _, state := range states {
		if state == "current" {
			reading.State = "current"
			break
		}
		if state == "stale" {
			reading.State = "stale"
		}
	}
	reading.Value = value
	return reading
}
