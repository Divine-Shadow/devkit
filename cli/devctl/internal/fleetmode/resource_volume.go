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
}

// The pre-open local classification and retained-handle identity are separate
// requirements. Only the retained handle's GUID is allowed to select counters.
func readBoundResourceVolume(path string, ops resourceVolumeOps) (string, uint64, uint64, uint64, bool) {
	expected := volumeGUIDRoot(ops.localVolume(path))
	if expected == "" {
		return "", 0, 0, 0, false
	}
	handle, ok := ops.open(path)
	if !ok {
		return "", 0, 0, 0, false
	}
	defer handle.Close()
	before, ok := handle.Identity()
	if !ok {
		return "", 0, 0, 0, false
	}
	actual := volumeGUIDRoot(handle.VolumeGUID())
	if actual == "" || !strings.EqualFold(actual, expected) {
		return "", 0, 0, 0, false
	}
	available, total, free, ok := ops.counters(actual)
	after, valid := handle.Identity()
	if !ok || !valid || before != after || !strings.EqualFold(volumeGUIDRoot(handle.VolumeGUID()), actual) {
		return "", 0, 0, 0, false
	}
	// A retained handle survives rename/deletion. Reopen the configured name
	// while retaining the first handle, so replacement cannot reuse its file ID.
	if !strings.EqualFold(volumeGUIDRoot(ops.localVolume(path)), actual) {
		return "", 0, 0, 0, false
	}
	current, ok := ops.open(path)
	if !ok {
		return "", 0, 0, 0, false
	}
	defer current.Close()
	identity, valid := current.Identity()
	if !valid || identity != before || !strings.EqualFold(volumeGUIDRoot(current.VolumeGUID()), actual) {
		return "", 0, 0, 0, false
	}
	return actual, available, total, free, true
}
