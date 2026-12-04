package fleetmode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestResourceProcessFixture(t *testing.T) {
	mode := os.Getenv("DEVKIT_RESOURCE_PROCESS_FIXTURE")
	if mode == "" {
		return
	}
	dir := os.Getenv("DEVKIT_RESOURCE_PROCESS_DIR")
	if mode == "native-error" {
		fmt.Fprintln(os.Stdout, "{\"diagnostic\":{\"stage\":\"file_open\",\"api\":\"CreateFileW\",\"nativeError\":5}}")
		os.Exit(1)
	}
	if mode == "exit-only" {
		fmt.Fprintln(os.Stdout, "{}")
		os.Exit(7)
	}
	if mode == "block-only" {
		os.WriteFile(filepath.Join(dir, "parent-ready"), nil, 0600)
		for {
			time.Sleep(time.Second)
		}
	}
	if mode == "pipe-holder" {
		os.WriteFile(filepath.Join(dir, "holder-ready"), nil, 0600)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(filepath.Join(dir, "release")); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		os.WriteFile(filepath.Join(dir, "holder-done"), nil, 0600)
		os.Exit(0)
	}
	child := exec.Command(os.Args[0], "-test.run=^TestResourceProcessFixture$")
	child.Env = append(os.Environ(), "DEVKIT_RESOURCE_PROCESS_FIXTURE=pipe-holder")
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	if child.Start() != nil {
		os.Exit(9)
	}
	fmt.Fprintln(os.Stdout, "{\"schemaVersion\":1,\"field\":\"policy\",\"value\":false}")
	for {
		if _, err := os.Stat(filepath.Join(dir, "holder-ready")); err == nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	os.WriteFile(filepath.Join(dir, "parent-ready"), nil, 0600)
	if mode == "exit" {
		os.Exit(7)
	}
	// Stay alive like a blocked native call, until the supervisor kills this child.
	for {
		time.Sleep(time.Second)
	}
}
func waitResourceFixture(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("fixture did not settle: %s", path)
}
func TestResourceProcessDetectsHeldPipesAfterExitAndCancellation(t *testing.T) {
	for _, mode := range []string{"exit", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			defer func() {
				os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
				waitResourceFixture(t, filepath.Join(dir, "holder-done"))
			}()
			cmd := exec.Command(os.Args[0], "-test.run=^TestResourceProcessFixture$")
			cmd.Env = append(os.Environ(), "DEVKIT_RESOURCE_PROCESS_FIXTURE="+mode, "DEVKIT_RESOURCE_PROCESS_DIR="+dir)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			type answer struct {
				data   []byte
				failed bool
			}
			done := make(chan answer, 1)
			go func() {
				data, failed := runResourceProcess(ctx, cmd, 100*time.Millisecond)
				done <- answer{data, failed}
			}()
			waitResourceFixture(t, filepath.Join(dir, "parent-ready"))
			if mode == "cancel" {
				cancel()
			}
			select {
			case result := <-done:
				if !result.failed || len(result.data) == 0 {
					t.Fatalf("lost independent pipe failure or completed facts: %+v", result)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("supervisor did not bound process/pipe settlement")
			}
		})
	}
}
func TestResourceProcessBoundsBlockedNativeChild(t *testing.T) {
	dir := t.TempDir()
	defer func() {
		os.WriteFile(filepath.Join(dir, "release"), nil, 0600)
		waitResourceFixture(t, filepath.Join(dir, "holder-done"))
	}()
	cmd := exec.Command(os.Args[0], "-test.run=^TestResourceProcessFixture$")
	cmd.Env = append(os.Environ(), "DEVKIT_RESOURCE_PROCESS_FIXTURE=cancel", "DEVKIT_RESOURCE_PROCESS_DIR="+dir)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	start := time.Now()
	_, failed := runResourceProcess(ctx, cmd, 100*time.Millisecond)
	if !failed || time.Since(start) > 2*time.Second {
		t.Fatal("blocked child/pipe deadline not enforced")
	}
}
func TestVolumeGUIDRootRejectsNetworkAndMalformedIdentity(t *testing.T) {
	guid := "\\\\?\\Volume{01234567-89ab-cdef-0123-456789abcdef}\\"
	if volumeGUIDRoot(guid+"file.vhdx") != guid {
		t.Fatal("valid handle GUID rejected")
	}
	for _, path := range []string{"\\\\server\\share\\file", "Z:\\file.vhdx", "\\\\?\\Volume{01234567-89ab-cdef-0123-456789abcdeg}\\file"} {
		if volumeGUIDRoot(path) != "" {
			t.Fatalf("unbound volume accepted: %s", path)
		}
	}
}

type fixtureVolumeHandle struct {
	guid     string
	identity string
	closed   bool
}

func (h *fixtureVolumeHandle) VolumeGUID() string       { return h.guid }
func (h *fixtureVolumeHandle) Identity() (string, bool) { return h.identity, true }
func (h *fixtureVolumeHandle) Close()                   { h.closed = true }
func TestResourceVolumeRejectsUnboundAndChangedHandles(t *testing.T) {
	guid := "\\\\?\\Volume{01234567-89ab-cdef-0123-456789abcdef}\\"
	other := "\\\\?\\Volume{aaaaaaaa-89ab-cdef-0123-456789abcdef}\\"
	for _, scenario := range []string{"network", "mismatch", "changed", "valid"} {
		t.Run(scenario, func(t *testing.T) {
			opened, counter := false, false
			handle := &fixtureVolumeHandle{guid: guid, identity: "file-id-1"}
			ops := resourceVolumeOps{
				localVolume: func(string) string {
					if scenario == "network" {
						return ""
					}
					return guid
				},
				open: func(string) (resourceVolumeHandle, bool) {
					opened = true
					if scenario == "mismatch" {
						handle.guid = other
					}
					return handle, true
				},
				counters: func(actual string) (uint64, uint64, uint64, bool) {
					counter = true
					if actual != guid {
						t.Fatal("counter retargeted away from held volume")
					}
					if scenario == "changed" {
						handle.identity = "file-id-2"
					}
					return 10, 100, 20, true
				},
			}
			got, available, total, free, ok := readBoundResourceVolume("Z:\\configured.vhdx", ops)
			if scenario == "network" && opened {
				t.Fatal("network classified path was opened")
			}
			if scenario == "mismatch" && counter {
				t.Fatal("mismatched handle selected counters")
			}
			if opened && !handle.closed {
				t.Fatal("retained handle not closed")
			}
			if scenario == "valid" {
				if !ok || got != guid || available != 10 || total != 100 || free != 20 {
					t.Fatal("bound counters lost")
				}
			} else if ok {
				t.Fatal("unbound or changed identity accepted")
			}
		})
	}
}

func TestResourceVolumeReopensNameAfterSample(t *testing.T) {
	guid := "\\\\?\\Volume{01234567-89ab-cdef-0123-456789abcdef}\\"
	other := "\\\\?\\Volume{aaaaaaaa-89ab-cdef-0123-456789abcdef}\\"
	for _, change := range []string{"deleted", "replaced", "different-volume", "unchanged"} {
		t.Run(change, func(t *testing.T) {
			held := &fixtureVolumeHandle{guid: guid, identity: "original"}
			named := held
			opened := 0
			ops := resourceVolumeOps{
				localVolume: func(string) string { return guid },
				open: func(string) (resourceVolumeHandle, bool) {
					opened++
					if named == nil {
						return nil, false
					}
					return named, true
				},
				counters: func(string) (uint64, uint64, uint64, bool) {
					switch change {
					case "deleted":
						named = nil
					case "replaced":
						named = &fixtureVolumeHandle{guid: guid, identity: "successor"}
					case "different-volume":
						named = &fixtureVolumeHandle{guid: other, identity: "original"}
					}
					return 10, 100, 20, true
				},
			}
			_, _, _, _, ok := readBoundResourceVolume("C:\\configured.vhdx", ops)
			if held.identity != "original" || held.guid != guid {
				t.Fatal("fixture changed retained handle instead of pathname")
			}
			if opened != 2 || !held.closed {
				t.Fatal("did not retain original and reopen configured name")
			}
			if ok != (change == "unchanged") {
				t.Fatalf("pathname change accepted: %s", change)
			}
			if named != nil && !named.closed {
				t.Fatal("successor metadata handle leaked")
			}
		})
	}
}
