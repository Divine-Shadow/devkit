package fleetmode

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestVolumeFirstNativeFailureStopsAndSurvivesHelperExit(t *testing.T) {
	guid := "\\\\?\\Volume{01234567-89ab-cdef-0123-456789abcdef}\\"
	recorder := &volumeDiagnosticRecorder{}
	code := uint32(5)
	calls := 0
	ops := resourceVolumeOps{
		localVolume: func(string) string { return guid },
		open: func(string) (resourceVolumeHandle, bool) {
			recorder.note("file_open", "CreateFileW", &code, nil)
			return nil, false
		},
		counters: func(string) (uint64, uint64, uint64, bool) { calls++; return 0, 0, 0, false },
		failed:   recorder.failed,
	}
	if _, _, _, _, ok := readBoundResourceVolume("C:\\pagefile.sys", ops); ok || calls != 0 {
		t.Fatal("failed open continued or produced counters")
	}
	recorder.note("counter", "GetDiskFreeSpaceExW", nil, nil)
	if recorder.first.Stage != "file_open" || recorder.first.Phase != "open_retained_file" || recorder.first.NativeError == nil || *recorder.first.NativeError != 5 {
		t.Fatal("later stage erased original native failure")
	}
	data, _ := json.Marshal(resourceNativeResponse{Diagnostic: recorder.first})
	exit := 1
	response := decodeNativeResourceResult(resourceProcessResult{data: data, diagnostic: &ResourceDiagnostic{Stage: "helper_exit", HelperOutcome: "exit_failed", HelperExitCode: &exit, CleanupOutcome: "settled"}})
	volume := nativeVolumeObservation(resourceNativeRequest{Kind: "pagefile", Path: "C:\\pagefile.sys", Source: "Win32_PageFileUsage.Name"}, response)
	if volume.TotalFreeBytes.Value != nil || volume.Diagnostic.Stage != "file_open" || volume.Diagnostic.HelperExitCode == nil || *volume.Diagnostic.HelperExitCode != 1 || volume.Diagnostic.CleanupOutcome != "settled" {
		t.Fatal("partial-resource contract lost cause or invented capacity")
	}
}

type diagnosticCountingHandle struct {
	*fixtureVolumeHandle
	identities int
}

func (h *diagnosticCountingHandle) Identity() (string, bool) {
	h.identities++
	return h.fixtureVolumeHandle.Identity()
}
func TestCounterFailureDoesNotCallLaterIdentity(t *testing.T) {
	guid := "\\\\?\\Volume{01234567-89ab-cdef-0123-456789abcdef}\\"
	handle := &diagnosticCountingHandle{fixtureVolumeHandle: &fixtureVolumeHandle{guid: guid, identity: "stable"}}
	recorder := &volumeDiagnosticRecorder{}
	code := uint32(21)
	ops := resourceVolumeOps{
		localVolume: func(string) string { return guid },
		open:        func(string) (resourceVolumeHandle, bool) { return handle, true },
		counters: func(string) (uint64, uint64, uint64, bool) {
			recorder.note("counter", "GetDiskFreeSpaceExW", &code, nil)
			return 0, 0, 0, false
		},
		failed: recorder.failed,
	}
	if _, _, _, _, ok := readBoundResourceVolume("C:\\pagefile.sys", ops); ok {
		t.Fatal("failed counter became current")
	}
	if recorder.first.Stage != "counter" || recorder.first.Phase != "volume_counter" || *recorder.first.NativeError != 21 || !handle.closed || handle.identities != 1 {
		t.Fatal("counter failure/cleanup not preserved or later identity called")
	}
}

func resourceFixtureCommand(mode, dir string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestResourceProcessFixture$")
	cmd.Env = append(os.Environ(), "DEVKIT_RESOURCE_PROCESS_FIXTURE="+mode, "DEVKIT_RESOURCE_PROCESS_DIR="+dir)
	return cmd
}
func TestNativeHelperLaunchExitAndTypedFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	missing := runResourceProcessDetailed(ctx, exec.Command(filepath.Join(t.TempDir(), "missing")), 100*time.Millisecond)
	if missing.diagnostic.HelperOutcome != "launch_failed" || missing.cleanupFailed {
		t.Fatal("launch failure confused with native volume refusal or cleanup")
	}
	for _, mode := range []string{"exit-only", "native-error"} {
		result := runResourceProcessDetailed(ctx, resourceFixtureCommand(mode, t.TempDir()), 100*time.Millisecond)
		response := decodeNativeResourceResult(result)
		if result.cleanupFailed || response.Diagnostic == nil || response.Diagnostic.HelperOutcome != "exit_failed" || response.Diagnostic.CleanupOutcome != "settled" {
			t.Fatalf("settled error lost: %+v", response)
		}
		if mode == "native-error" && (response.Diagnostic.Stage != "file_open" || *response.Diagnostic.NativeError != 5 || *response.Diagnostic.HelperExitCode != 1) {
			t.Fatal("first native failure erased by exit1")
		}
		if mode == "exit-only" && (response.Diagnostic.Stage != "helper_exit" || *response.Diagnostic.HelperExitCode != 7) {
			t.Fatal("helper exit failure collapsed")
		}
	}
}
func TestNativeHelperTimeoutAndPipeFailureRemainIndependent(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	timed := runResourceProcessDetailed(ctx, resourceFixtureCommand("block-only", t.TempDir()), 100*time.Millisecond)
	if timed.diagnostic.HelperOutcome != "timeout" || timed.cleanupFailed || timed.diagnostic.CleanupOutcome != "settled" {
		t.Fatalf("settled timeout lost: %+v", timed)
	}
	dir := t.TempDir()
	defer func() {
		os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
		waitResourceFixture(t, filepath.Join(dir, "holder-done"))
	}()
	held := runResourceProcessDetailed(context.Background(), resourceFixtureCommand("exit", dir), 100*time.Millisecond)
	if !held.cleanupFailed || held.diagnostic.HelperOutcome != "exit_failed" || held.diagnostic.CleanupOutcome != "pipes_unsettled" || *held.diagnostic.HelperExitCode != 7 {
		t.Fatal("inherited pipe failure erased original exit or became settled")
	}
}
func TestMalformedHelperReplyDoesNotInventNativeError(t *testing.T) {
	result := resourceProcessResult{data: []byte("{"), diagnostic: &ResourceDiagnostic{Stage: "helper", HelperOutcome: "verified_exit", CleanupOutcome: "settled"}}
	got := decodeNativeResourceResult(result)
	if got.Diagnostic.Stage != "helper_reply" || got.Diagnostic.HelperOutcome != "invalid_reply" || got.Diagnostic.NativeError != nil || got.Volume != nil {
		t.Fatal("invalid reply invented Win32 cause/capacity")
	}
}
