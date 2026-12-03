package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func nativePublisherFiles(t *testing.T) (string, string, string, nativeBindingInput) {
	t.Helper()
	document, input, pin := nativePublicationFixture(t)
	directory := t.TempDir()
	pub := filepath.Join(directory, "publication.json")
	pins := filepath.Join(directory, "pins.json")
	inventory := filepath.Join(directory, "inventory.json")
	pin.ReceivingDirectory = filepath.Join(directory, "unexecuted-receiving")
	pin.ReceivingReceipt = filepath.Join(pin.ReceivingDirectory, "RECIPIENT-BINDING.json")
	pin.Context.Path = filepath.Join(pin.ReceivingDirectory, "context")
	values := map[string]any{pub: document, pins: map[string]any{"schemaVersion": "environment/fleet-current-worker-bindings/v1", "bindings": []currentWorkerBinding{pin}}, inventory: map[string]any{"version": 1, "stations": []Station{{Name: input.Station}}}}
	for path, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return pub, pins, inventory, input
}
func nativePublisherTestCommand(pub, pins, inventory string, input nativeBindingInput) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestPublicationReadHelperProcess$", "--", pub, pins, inventory)
	cmd.Env = append(os.Environ(), "FLEET_TEST_PUBLICATION_HELPER=1", "FLEET_TEST_NATIVE_PUBLISH=1")
	data, _ := json.Marshal(input)
	cmd.Stdin = bytes.NewReader(data)
	return cmd
}
func TestNativePublisherSharesAtomicWriterWithScheduler(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("supported Linux publisher")
	}
	pub, pins, inventory, input := nativePublisherFiles(t)
	raw, err := os.ReadFile(pub)
	if err != nil {
		t.Fatal(err)
	}
	var decisions map[string]any
	json.Unmarshal(raw, &decisions)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	decisions["generatedAt"] = stamp
	fixtureEntry(decisions, "placements")["observedAt"] = stamp
	fixtureEntry(decisions, "placements")["ticketIds"] = []any{"bsp-new-fixture"}
	payload, _ := json.Marshal(decisions)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, cmd := range []*exec.Cmd{nativePublisherTestCommand(pub, pins, inventory, input), updateTestCommand(pub, workerUpdate{Decisions: payload})} {
		go func(command *exec.Cmd) {
			<-start
			_, err := readRegularBytesCommand(context.Background(), command)
			results <- err
		}(cmd)
	}
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(pub)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]json.RawMessage
	json.Unmarshal(data, &document)
	rows, _, err := normalizeNativeBindings(document["nativeActivityBindings"], time.Now())
	if err != nil || rows[input.allocation().key()].Association != input.Association {
		t.Fatal("native association lost during Scheduler update", err)
	}
	var clock string
	json.Unmarshal(document["schedulerUpdatedAt"], &clock)
	if clock != stamp {
		t.Fatal("native publisher rewrote Scheduler clock")
	}
	var placements []PublishedPlacement
	json.Unmarshal(document["placements"], &placements)
	if placements[0].TicketIDs[0] != "bsp-new-fixture" {
		t.Fatal("native publisher erased newer decision")
	}
}

func TestNativeTerminalBeforeDelayedBindNeverRevives(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("supported Linux publisher")
	}
	pub, pins, inventory, input := nativePublisherFiles(t)
	ready := filepath.Join(t.TempDir(), "ready")
	release := filepath.Join(t.TempDir(), "release")
	command := nativePublisherTestCommand(pub, pins, inventory, input)
	command.Env = append(command.Env, "FLEET_TEST_PUBLICATION_READY="+ready, "FLEET_TEST_PUBLICATION_RELEASE="+release)
	done := make(chan error, 1)
	go func() { _, err := readRegularBytesCommand(context.Background(), command); done <- err }()
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("delayed native bind did not start")
		}
		time.Sleep(time.Millisecond)
	}
	retired := input
	retired.Operation = "retire"
	retired.Disposition = "ended"
	retired.ObservedAt = "2026-12-03T12:00:03Z"
	if _, err := readRegularBytesCommand(context.Background(), nativePublisherTestCommand(pub, pins, inventory, retired)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(release, []byte("release"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(pub)
	var document map[string]json.RawMessage
	json.Unmarshal(data, &document)
	rows, _, err := normalizeNativeBindings(document["nativeActivityBindings"], time.Now())
	if err != nil || rows[input.allocation().key()].State != "ended" {
		t.Fatal("late bind revived exact terminal", err)
	}
}

func TestRecordedNativeRetirementDoesNotNeedReceivingFiles(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("supported Linux publisher")
	}
	pub, pins, inventory, input := nativePublisherFiles(t)
	if _, err := readRegularBytesCommand(context.Background(), nativePublisherTestCommand(pub, pins, inventory, input)); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(pins); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(inventory); err != nil {
		t.Fatal(err)
	}
	input.Operation = "retire"
	input.Disposition = "unavailable"
	input.ObservedAt = "2026-12-03T12:00:03Z"
	if _, err := readRegularBytesCommand(context.Background(), nativePublisherTestCommand(pub, pins, inventory, input)); err != nil {
		t.Fatal("exact recorded retirement depended on missing receiving data", err)
	}
	data, _ := os.ReadFile(pub)
	var document map[string]json.RawMessage
	json.Unmarshal(data, &document)
	rows, _, err := normalizeNativeBindings(document["nativeActivityBindings"], time.Now())
	if err != nil || rows[input.allocation().key()].State != "unavailable" {
		t.Fatal("exact unavailable disposition lost", err)
	}
}
