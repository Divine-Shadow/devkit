package fleetdiag

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPayloadReceiverVerificationHelperProcess(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "__payload-receiver-test" {
		return
	}
	// This marker is only understood by the owned test process. Keep the
	// production helper's output and environment contract unchanged.
	if _, err := inspectImmutableReceiver(os.Args[len(os.Args)-1]); err != nil {
		fmt.Fprintf(os.Stderr, "FLEET_FIXTURE_INSPECTION: %v\n", err)
		os.Exit(1)
	}
	_, code := HostReceiverQualificationMain([]string{payloadReceiverQualificationArgument, os.Args[len(os.Args)-1]}, os.Stdout)
	os.Exit(code)
}
func payloadQualificationCommand(t *testing.T, path string) *exec.Cmd {
	t.Helper()
	return exec.Command(os.Args[0], "-test.run=^TestPayloadReceiverVerificationHelperProcess$", "--", "__payload-receiver-test", path)
}
func TestHostReceiverImmutableArtifactIsQualifiedBeforeUse(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Nix/Linux immutable receiver qualification")
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	path, err := filepath.EvalSymlinks(shell)
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b := payloadFixtureBinding()
	b.ReaderPath = path
	b.ReceiverSHA256 = fmt.Sprintf("%x", sha256.Sum256(content))
	// Preserve the first native inspection stage in portable sandbox failures.
	// This does not relax the root-owned immutable receiver contract.
	if _, inspectErr := inspectImmutableReceiver(path); inspectErr != nil {
		t.Fatalf("declared tool inspection failed before helper: %v", inspectErr)
	}
	command := payloadQualificationCommand(t, path)
	got, err := qualifyHostReceiverCommand(context.Background(), b, command)
	if err != nil || got != path {
		stage := "no fixed test-helper inspection report"
		if output, ok := command.Stderr.(*probeOutput); ok {
			for _, line := range strings.Split(string(output.data), "\n") {
				if strings.HasPrefix(line, "FLEET_FIXTURE_INSPECTION: ") && len(line) <= 220 {
					stage = line
					break
				}
			}
		}
		t.Fatalf("declared immutable tool helper did not qualify: result=%q error=%v process=%v stage=%s", got, err, command.ProcessState, stage)
	}
	b.ReceiverSHA256 = strings.Repeat("0", 64)
	if _, err := qualifyHostReceiverCommand(context.Background(), b, payloadQualificationCommand(t, path)); err == nil {
		t.Fatal("receiver executed on self-reported or wrong artifact identity")
	}
	// This verifies metadata only. The shell is never invoked as a host receiver.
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
