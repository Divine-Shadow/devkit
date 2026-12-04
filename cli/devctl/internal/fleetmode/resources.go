package fleetmode

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"strings"
	"time"
)

// ResourceFact preserves a measured zero/false separately from an absent value.
// Optional resource errors never change the station's mode/status result.
type ResourceFact[T any] struct {
	State      string `json:"state"`
	Source     string `json:"source"`
	ObservedAt string `json:"observedAt,omitempty"`
	Value      *T     `json:"value,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type PagefileSetting struct {
	Name      string  `json:"name"`
	InitialMB *uint64 `json:"initialMB"`
	MaximumMB *uint64 `json:"maximumMB"`
}
type PagefileUsage struct {
	Name           string  `json:"name"`
	AllocatedMB    *uint64 `json:"allocatedMB"`
	CurrentUsageMB *uint64 `json:"currentUsageMB"`
	PeakUsageMB    *uint64 `json:"peakUsageMB"`
}

type BackingVolume struct {
	IdentityScope          string               `json:"identityScope,omitempty"`
	BindingObservedAt      string               `json:"bindingObservedAt,omitempty"`
	Diagnostic             *ResourceDiagnostic  `json:"diagnostic,omitempty"`
	Kind                   string               `json:"kind"`
	ConfiguredPath         string               `json:"configuredPath,omitempty"`
	BindingSource          string               `json:"bindingSource"`
	VolumePath             string               `json:"volumePath,omitempty"`
	AvailableToCallerBytes ResourceFact[uint64] `json:"availableToCallerBytes"`
	TotalFreeBytes         ResourceFact[uint64] `json:"totalFreeBytes"`
	TotalBytesForCaller    ResourceFact[uint64] `json:"totalBytesForCaller"`
}

type WindowsResources struct {
	SchemaVersion             int                             `json:"schemaVersion"`
	CleanupFailed             bool                            `json:"cleanupFailed,omitempty"`
	PhysicalAvailableBytes    ResourceFact[uint64]            `json:"physicalAvailableBytes"`
	CommitLimitBytes          ResourceFact[uint64]            `json:"commitLimitBytes"`
	CommittedBytes            ResourceFact[uint64]            `json:"committedBytes"`
	CommitHeadroomBytes       ResourceFact[uint64]            `json:"commitHeadroomBytes"`
	AutomaticManagedPagefile  ResourceFact[bool]              `json:"automaticManagedPagefile"`
	PagefileSettings          ResourceFact[[]PagefileSetting] `json:"pagefileSettings"`
	PagefileUsage             ResourceFact[[]PagefileUsage]   `json:"pagefileUsage"`
	BackingVolumes            []BackingVolume                 `json:"backingVolumes"`
	FuturePagefileGrowthBytes ResourceFact[uint64]            `json:"futurePagefileGrowthBytes"`
}

// Resource responses omit mode/WSL booleans entirely: this verb did not observe
// them, so a zero-value false must not masquerade as a negative observation.
type resourceResult struct {
	Name          string            `json:"name"`
	Hostname      string            `json:"hostname"`
	Mode          string            `json:"mode"`
	ElapsedMillis int64             `json:"elapsedMillis"`
	Resources     *WindowsResources `json:"resources,omitempty"`
	Error         string            `json:"error,omitempty"`
}

func resourceWireResult(result StationResult) resourceResult {
	return resourceResult{Name: result.Name, Hostname: result.Hostname, Mode: result.Mode, ElapsedMillis: result.ElapsedMillis, Resources: result.Resources, Error: result.Error}
}

func unknownResource[T any](source, detail string) ResourceFact[T] {
	return ResourceFact[T]{State: "unknown", Source: source, Detail: detail}
}
func currentResource[T any](source, at string, value T) ResourceFact[T] {
	return ResourceFact[T]{State: "current", Source: source, ObservedAt: at, Value: &value}
}
func unknownWindowsResources() WindowsResources {
	return WindowsResources{
		SchemaVersion:             1,
		PhysicalAvailableBytes:    unknownResource[uint64]("GetPerformanceInfo.PhysicalAvailable", "memory observation unavailable"),
		CommitLimitBytes:          unknownResource[uint64]("GetPerformanceInfo.CommitLimit", "memory observation unavailable"),
		CommittedBytes:            unknownResource[uint64]("GetPerformanceInfo.CommitTotal", "memory observation unavailable"),
		CommitHeadroomBytes:       unknownResource[uint64]("GetPerformanceInfo same-sample limit minus total", "commit observation unavailable"),
		AutomaticManagedPagefile:  unknownResource[bool]("Win32_ComputerSystem.AutomaticManagedPagefile", "pagefile policy observation unavailable"),
		PagefileSettings:          unknownResource[[]PagefileSetting]("Win32_PageFileSetting", "configured settings unavailable"),
		PagefileUsage:             unknownResource[[]PagefileUsage]("Win32_PageFileUsage", "runtime pagefile observation unavailable"),
		BackingVolumes:            []BackingVolume{},
		FuturePagefileGrowthBytes: unknownResource[uint64]("not supplied", "policy, configured maxima and volume free are not future commit capacity"),
	}
}

type performancePages struct{ PageSize, PhysicalAvailable, CommitLimit, CommitTotal uint64 }

func applyPerformancePages(out *WindowsResources, value performancePages, at string) {
	convert := func(source string, pages uint64) ResourceFact[uint64] {
		if value.PageSize == 0 || pages > math.MaxUint64/value.PageSize {
			return unknownResource[uint64](source, "invalid page count or page size")
		}
		return currentResource(source, at, pages*value.PageSize)
	}
	out.PhysicalAvailableBytes = convert("GetPerformanceInfo.PhysicalAvailable", value.PhysicalAvailable)
	out.CommitLimitBytes = convert("GetPerformanceInfo.CommitLimit", value.CommitLimit)
	out.CommittedBytes = convert("GetPerformanceInfo.CommitTotal", value.CommitTotal)
	if out.CommitLimitBytes.Value != nil && out.CommittedBytes.Value != nil && *out.CommitLimitBytes.Value >= *out.CommittedBytes.Value {
		out.CommitHeadroomBytes = currentResource("GetPerformanceInfo same-sample limit minus total", at, *out.CommitLimitBytes.Value-*out.CommittedBytes.Value)
	} else {
		out.CommitHeadroomBytes = unknownResource[uint64]("GetPerformanceInfo same-sample limit minus total", "invalid or unavailable same-sample commit counters")
	}
}

func validResourceTime(text string, now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, text)
	return err == nil && !at.After(now.Add(5*time.Minute)) && !at.Before(now.Add(-time.Minute))
}

func decodeResourceJSON(data []byte, out any) bool {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	return d.Decode(out) == nil && d.Decode(new(any)) == io.EOF
}

// The fixed optional CIM reader emits each completed fact as one JSONL record.
// Cancellation can retain earlier complete facts without accepting a torn line.
func applyCIMResourceLines(out *WindowsResources, data []byte, now time.Time) {
	if len(data) > 64<<10 {
		return
	}
	seen := map[string]bool{}
	lines := bytes.Split(data, []byte{'\n'})
	for _, line := range lines[:len(lines)-1] {
		var frame struct {
			SchemaVersion int             `json:"schemaVersion"`
			Field         string          `json:"field"`
			ObservedAt    string          `json:"observedAt"`
			Value         json.RawMessage `json:"value"`
		}
		if len(line) > 32<<10 || !decodeResourceJSON(line, &frame) || frame.SchemaVersion != 1 || !validResourceTime(frame.ObservedAt, now) {
			continue
		}
		if seen[frame.Field] {
			switch frame.Field {
			case "policy":
				out.AutomaticManagedPagefile = unknownResource[bool]("Win32_ComputerSystem.AutomaticManagedPagefile", "conflicting duplicate result")
			case "settings":
				out.PagefileSettings = unknownResource[[]PagefileSetting]("Win32_PageFileSetting", "conflicting duplicate result")
			case "usage":
				out.PagefileUsage = unknownResource[[]PagefileUsage]("Win32_PageFileUsage", "conflicting duplicate result")
			}
			continue
		}
		seen[frame.Field] = true
		switch frame.Field {
		case "policy":
			out.AutomaticManagedPagefile.ObservedAt = frame.ObservedAt
			var value *bool
			if json.Unmarshal(frame.Value, &value) == nil && value != nil {
				out.AutomaticManagedPagefile = currentResource("Win32_ComputerSystem.AutomaticManagedPagefile", frame.ObservedAt, *value)
			}
		case "settings":
			out.PagefileSettings.ObservedAt = frame.ObservedAt
			var value *[]PagefileSetting
			if decodeResourceJSON(frame.Value, &value) && value != nil && len(*value) <= 16 {
				valid := true
				names := map[string]bool{}
				for _, row := range *value {
					if !validResourcePathText(row.Name) || names[strings.ToLower(row.Name)] {
						valid = false
					}
					names[strings.ToLower(row.Name)] = true
				}
				if valid {
					out.PagefileSettings = currentResource("Win32_PageFileSetting (reported MB)", frame.ObservedAt, *value)
				}
			}
		case "usage":
			out.PagefileUsage.ObservedAt = frame.ObservedAt
			var value *[]PagefileUsage
			if decodeResourceJSON(frame.Value, &value) && value != nil && len(*value) <= 16 {
				valid := true
				names := map[string]bool{}
				for _, row := range *value {
					if !validResourcePathText(row.Name) || names[strings.ToLower(row.Name)] {
						valid = false
					}
					names[strings.ToLower(row.Name)] = true
				}
				if valid {
					out.PagefileUsage = currentResource("Win32_PageFileUsage (reported MB)", frame.ObservedAt, *value)
				}
			}
		}
	}
}

func validResourcePathText(path string) bool {
	if path == "" || len(path) > 1024 {
		return false
	}
	for _, c := range path {
		if c < 32 || c == 127 {
			return false
		}
	}
	return true
}

func validLocalWindowsPath(path string) bool {
	return validResourcePathText(path) && len(path) > 3 && ((path[0] >= 'A' && path[0] <= 'Z') || (path[0] >= 'a' && path[0] <= 'z')) && path[1] == ':' && path[2] == '\\' && !strings.Contains(path, `\..\`) && !strings.Contains(path, `\.\`)
}

// Only a canonical volume GUID prefix returned by the local Windows APIs is
// usable for a handle-bound counter. UNC and device paths are not accepted.
func volumeGUIDRoot(path string) string {
	if len(path) < 49 || !strings.EqualFold(path[:11], `\\?\Volume{`) {
		return ""
	}
	if path[47] != '}' || path[48] != '\\' {
		return ""
	}
	for i, c := range path[11:47] {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return ""
			}
			continue
		}
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return ""
		}
	}
	return path[:49]
}

// IsResourceVolumeGUID reports an exact local volume GUID root, with no suffix.
func IsResourceVolumeGUID(path string) bool {
	return path != "" && volumeGUIDRoot(path) == path
}

// IsResourcePagefilePath accepts a qualified local drive path without alternate
// streams, relative components, separators or Win32 name-normalization aliases.
func IsResourcePagefilePath(path string) bool {
	if !validLocalWindowsPath(path) || strings.ContainsAny(path[3:], `:/?*"<>|`) {
		return false
	}
	for _, component := range strings.Split(path[3:], `\`) {
		if component == "" || component == "." || component == ".." || strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
			return false
		}
	}
	return true
}

func validVHDBacking(binding VHDBackingBinding) bool {
	if !validLocalWindowsPath(binding.Path) || (!strings.HasSuffix(strings.ToLower(binding.Path), ".vhdx") && !strings.HasSuffix(strings.ToLower(binding.Path), ".vhd")) || !strings.HasPrefix(binding.ExpectedAccountSID, "S-1-") || len(binding.ExpectedAccountSID) > 256 || !validResourcePathText(binding.SourceRef) {
		return false
	}
	for _, c := range binding.ExpectedAccountSID {
		if !(c >= '0' && c <= '9' || c == '-' || c == 'S') {
			return false
		}
	}
	return true
}

func unknownBackingVolume(kind, path, source, detail string) BackingVolume {
	return BackingVolume{Kind: kind, ConfiguredPath: path, BindingSource: source,
		AvailableToCallerBytes: unknownResource[uint64]("GetDiskFreeSpaceExW caller available", detail),
		TotalFreeBytes:         unknownResource[uint64]("GetDiskFreeSpaceExW volume free", detail),
		TotalBytesForCaller:    unknownResource[uint64]("GetDiskFreeSpaceExW caller total", detail)}
}
