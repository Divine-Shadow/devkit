package fleetdiag

import (
	"context"
	"encoding/json"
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
	var wire fleetmode.StationResult
	d := json.NewDecoder(strings.NewReader(output))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || d.Decode(new(any)) != io.EOF || wire.Mode != "resources" || !strings.EqualFold(wire.Name, station.Name) || !strings.EqualFold(wire.Hostname, station.ExpectedHostname) || wire.Resources == nil || wire.Resources.SchemaVersion != 1 {
		return reading
	}
	if !(code == 0 && wire.Error == "" && !wire.Resources.CleanupFailed) && !(code == 1 && wire.Error != "" && wire.Resources.CleanupFailed) {
		return reading
	}
	value := *wire.Resources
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

func unverifiedWindowsVolume(detail string) fleetmode.BackingVolume {
	unknown := fleetmode.ResourceFact[uint64]{State: "unknown", Source: "unverified optional volume", Detail: detail}
	return fleetmode.BackingVolume{Kind: "unknown", BindingSource: "unverified optional volume", AvailableToCallerBytes: unknown, TotalFreeBytes: unknown, TotalBytesForCaller: unknown}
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
