package fleetmode

import "strings"

type resourceVolumeHandle interface {
	VolumeGUID() string
	Identity() (string, bool)
	Close()
}
type resourceVolumeOps struct {
	localVolume func(string) string
	open        func(string) (resourceVolumeHandle, bool)
	counters    func(string) (uint64, uint64, uint64, bool)
	failed      func(string)
}

// Identity checks are unchanged. Failure reporting stops at the first failed
// operation, before any later native call can obscure its diagnostic.
func readBoundResourceVolume(path string, ops resourceVolumeOps) (string, uint64, uint64, uint64, bool) {
	fail := func(stage string) (string, uint64, uint64, uint64, bool) {
		if ops.failed != nil {
			ops.failed(stage)
		}
		return "", 0, 0, 0, false
	}
	expected := volumeGUIDRoot(ops.localVolume(path))
	if expected == "" {
		return fail("resolve_volume")
	}
	handle, ok := ops.open(path)
	if !ok {
		return fail("open_retained_file")
	}
	defer handle.Close()
	before, ok := handle.Identity()
	if !ok {
		return fail("retained_identity")
	}
	actual := volumeGUIDRoot(handle.VolumeGUID())
	if actual == "" {
		return fail("retained_volume")
	}
	if !strings.EqualFold(actual, expected) {
		return fail("retained_volume_mismatch")
	}
	available, total, free, ok := ops.counters(actual)
	if !ok {
		return fail("volume_counter")
	}
	after, ok := handle.Identity()
	if !ok {
		return fail("retained_identity_after")
	}
	if before != after {
		return fail("retained_identity_changed")
	}
	checked := volumeGUIDRoot(handle.VolumeGUID())
	if checked == "" {
		return fail("retained_volume_after")
	}
	if !strings.EqualFold(checked, actual) {
		return fail("retained_volume_changed")
	}
	mapped := volumeGUIDRoot(ops.localVolume(path))
	if mapped == "" {
		return fail("path_volume_after")
	}
	if !strings.EqualFold(mapped, actual) {
		return fail("path_volume_changed")
	}
	current, ok := ops.open(path)
	if !ok {
		return fail("reopen_file")
	}
	defer current.Close()
	identity, ok := current.Identity()
	if !ok {
		return fail("reopened_identity")
	}
	if identity != before {
		return fail("configured_file_replaced")
	}
	checked = volumeGUIDRoot(current.VolumeGUID())
	if checked == "" {
		return fail("reopened_volume")
	}
	if !strings.EqualFold(checked, actual) {
		return fail("configured_volume_changed")
	}
	return actual, available, total, free, true
}
