package fleetdiag

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPayloadReceiverVerificationHelperProcess(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "__payload-receiver-test" {
		return
	}
	// The owned test descriptor is independent of managed stdout/stderr pipes.
	diagnostic := os.NewFile(3, "fixture-inspection-stage")
	if diagnostic == nil {
		os.Exit(2)
	}
	if _, err := inspectImmutableReceiver(os.Args[len(os.Args)-1]); err != nil {
		message := fmt.Sprintf("FLEET_FIXTURE_INSPECTION: %v", err)
		if len(message) > 220 {
			message = "FLEET_FIXTURE_INSPECTION: invalid inspection diagnostic"
		}
		if _, err := io.WriteString(diagnostic, message); err != nil {
			os.Exit(2)
		}
	}
	if err := diagnostic.Close(); err != nil {
		os.Exit(2)
	}
	// The real production main below owns the exit, including refusal.
	_, code := HostReceiverQualificationMain([]string{payloadReceiverQualificationArgument, os.Args[len(os.Args)-1]}, os.Stdout)
	os.Exit(code)
}
func payloadQualificationCommand(t *testing.T, path string) *exec.Cmd {
	t.Helper()
	diagnostic, err := os.CreateTemp(t.TempDir(), "fixture-inspection-stage-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = diagnostic.Close() })
	command := exec.Command(os.Args[0], "-test.run=^TestPayloadReceiverVerificationHelperProcess$", "--", "__payload-receiver-test", path)
	command.ExtraFiles = []*os.File{diagnostic}
	return command
}
func TestMutableAndReplacedReceiverRefuseBeforeSpawn(t *testing.T) {
	sentinel := filepath.Join(t.TempDir(), "effect")
	script := payloadShell(t, payloadTool(t, "touch")+" "+payloadQuote(sentinel))
	alias := filepath.Join(t.TempDir(), "replaced-reader")
	if err := os.Symlink(script, alias); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{script, alias} {
		b := payloadFixtureBinding()
		b.ReaderPath = path
		observation, err := readHostPayload(context.Background(), b)
		if err == nil || observation.State != "unknown" {
			t.Fatal("mutable host route qualified")
		}
		if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
			t.Fatal("unqualified receiver ran before validation")
		}
	}
}
func TestReceiverQualificationSettlesBeforeAnyEndpointCall(t *testing.T) {
	b := payloadFixtureBinding()
	ready := filepath.Join(t.TempDir(), "ready")
	path := payloadShell(t, payloadTool(t, "touch")+" "+payloadQuote(ready)+"\n"+payloadTool(t, "sleep")+" 30")
	cmd := exec.Command(path)
	_, err := readHostPayloadWithQualification(context.Background(), b, func(ctx context.Context, pin hostPayloadBinding) (string, error) {
		return qualifyHostReceiverCommand(ctx, pin, cmd)
	})
	if err == nil || cmd.ProcessState == nil {
		t.Fatal("timed-out qualification did not refuse/join before endpoint", err)
	}
}
func TestCancelledReceiverNeverStarts(t *testing.T) {
	b := payloadFixtureBinding()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	_, err := readHostPayloadWithQualification(ctx, b, func(context.Context, hostPayloadBinding) (string, error) { called = true; return "", nil })
	if err == nil || called {
		t.Fatal("already cancelled host read began qualification or spawn")
	}
}
func TestImmutableReceiverPathRejectsTraversalAndMutableAliases(t *testing.T) {
	for _, path := range []string{"/tmp/receiver", "/nix/store/not-a-store-object/bin/read", "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-fixed/../../tmp/read", "/home/user/.nix-profile/bin/read"} {
		if immutableReceiverPath(path) {
			t.Fatal("mutable or traversing path accepted", path)
		}
	}
}

// This is a deterministic wire fixture for the parent verifier, not a claim
// that the sandbox supplies a root-owned native receiving executable.
func TestPayloadReceiverQualifiedWireFixtureProcess(t *testing.T) {
	if len(os.Args) < 2 || os.Args[len(os.Args)-1] != "__payload-qualified-wire-fixture" {
		return
	}
	b := payloadFixtureBinding()
	device, inode, uid, mode, size := uint64(0), uint64(1), uint32(0), uint32(0100555), int64(1)
	if err := json.NewEncoder(os.Stdout).Encode(receiverQualification{Path: b.ReaderPath, SHA256: b.ReceiverSHA256, Device: &device, Inode: &inode, UID: &uid, Mode: &mode, Size: &size}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
func TestHostReceiverQualifiedMetadataAndWrongDigest(t *testing.T) {
	b := payloadFixtureBinding()
	command := func() *exec.Cmd {
		return exec.Command(os.Args[0], "-test.run=^TestPayloadReceiverQualifiedWireFixtureProcess$", "--", "__payload-qualified-wire-fixture")
	}
	got, err := qualifyHostReceiverCommand(context.Background(), b, command())
	if err != nil || got != b.ReaderPath {
		t.Fatal("fixed qualified metadata did not verify", got, err)
	}
	b.ReceiverSHA256 = strings.Repeat("0", 64)
	mismatch := command()
	if _, err := qualifyHostReceiverCommand(context.Background(), b, mismatch); err == nil || err.Error() != "fixed host receiver identity does not match qualified binding" || mismatch.ProcessState == nil || !mismatch.ProcessState.Success() {
		t.Fatal("wrong digest did not reach exact parent verification after successful helper", err, mismatch.ProcessState)
	}
}

func payloadTestInspectionStage(command *exec.Cmd) string {
	if len(command.ExtraFiles) != 1 {
		return ""
	}
	diagnostic := command.ExtraFiles[0]
	if _, err := diagnostic.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(diagnostic, 221))
	if err != nil || len(data) > 220 {
		return ""
	}
	stage := string(data)
	if strings.HasPrefix(stage, "FLEET_FIXTURE_INSPECTION: ") {
		return stage
	}
	return ""
}
