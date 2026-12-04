package fleetdiag

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// The Nix sandbox does not warrant root ownership of an arbitrary declared tool.
// Read its real ownership independently: unqualified ownership must be refused,
// while a root-owned immutable artifact still exercises the actual success path.
func TestHostReceiverImmutableArtifactIsQualifiedBeforeUse(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	path, err := filepath.EvalSymlinks(shell)
	if err != nil {
		t.Fatal(err)
	}
	if !immutableReceiverPath(path) {
		t.Fatal("declared native fixture is outside the immutable store")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ownerMismatch := false
	for current := path; current != "/nix/store"; current = filepath.Dir(current) {
		var stat syscall.Stat_t
		if err := syscall.Stat(current, &stat); err != nil {
			t.Fatal(err)
		}
		ownerMismatch = ownerMismatch || stat.Uid != 0
	}
	b := payloadFixtureBinding()
	b.ReaderPath = path
	b.ReceiverSHA256 = fmt.Sprintf("%x", sha256.Sum256(content))
	_, inspectionErr := inspectImmutableReceiver(path)
	command := payloadQualificationCommand(t, path)
	got, err := qualifyHostReceiverCommand(context.Background(), b, command)
	if ownerMismatch {
		stage := payloadTestInspectionStage(command)
		if inspectionErr == nil || !strings.Contains(inspectionErr.Error(), "owner") || err == nil || err.Error() != "fixed host receiver qualification unavailable" || got != "" || command.ProcessState == nil || command.ProcessState.ExitCode() != 1 || !strings.Contains(stage, "owner") {
			t.Fatal("native non-root ownership was not refused by real production helper with expected exit and stage", inspectionErr, got, err, command.ProcessState, stage)
		}
		return
	}
	if inspectionErr != nil {
		t.Fatalf("declared root-owned tool inspection failed before helper: %v", inspectionErr)
	}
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
		t.Fatalf("declared root-owned tool helper did not qualify: result=%q error=%v process=%v stage=%s", got, err, command.ProcessState, stage)
	}
	// The fixture verifies metadata only; it never executes a host receiver.
}
