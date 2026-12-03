package fleetdiag

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"testing"
	"time"
)

// This local test-binary mode stands in for the guarded context. It never
// launches a worker, SDK or native actor and reads no private registration.
func init() {
	mode := os.Getenv("FLEET_TEST_FIXED_NATIVE_READER")
	if mode == "" {
		return
	}
	if len(os.Args) != 3 || os.Args[1] != os.Getenv("FLEET_TEST_FIXED_NATIVE_EXECUTABLE") || os.Args[2] != "--read-activity" {
		os.Exit(2)
	}
	data, err := io.ReadAll(io.LimitReader(os.Stdin, nativeAssociationLimit+1))
	if err != nil || len(data) > nativeAssociationLimit {
		os.Exit(2)
	}
	var expected, actual nativeAssociation
	if json.Unmarshal([]byte(os.Getenv("FLEET_TEST_FIXED_NATIVE_ASSOCIATION")), &expected) != nil || json.Unmarshal(data, &actual) != nil || expected != actual {
		os.Exit(2)
	}
	if mode == "unavailable" {
		os.Exit(69)
	}
	if mode == "delay" {
		time.Sleep(10 * time.Second)
		os.Exit(2)
	}
	var sample map[string]any
	json.Unmarshal(data, &sample)
	sample["kind"] = "turn"
	sample["status"] = "inProgress"
	sample["observedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	if err = json.NewEncoder(os.Stdout).Encode(sample); err != nil {
		fmt.Fprintln(os.Stderr, "fixture output unavailable")
		os.Exit(2)
	}
	os.Exit(0)
}

func TestFixedNativeReaderUsesOnlyPinnedCommandAndAssociation(t *testing.T) {
	association := nativeAssociationFixture()
	association.AssociatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	row := nativeBindingRow{Station: "fixture-node", Slot: "2", RequestRef: "fixture-request", Association: association, State: "bound", ObservedAt: association.AssociatedAt}
	pin := currentWorkerBinding{WorkerIdentity: row.allocation().WorkerIdentity, Root: association.Root, WorkspaceID: association.WorkspaceID, NativeActivityExecutable: "/nix/store/fixture-product-worker-codex-server/bin/product-worker-codex-server"}
	pin.Context.Path = os.Args[0]
	raw, _ := json.Marshal(association)
	t.Setenv("FLEET_TEST_FIXED_NATIVE_EXECUTABLE", pin.NativeActivityExecutable)
	t.Setenv("FLEET_TEST_FIXED_NATIVE_ASSOCIATION", string(raw))
	for _, mode := range []string{"echo", "unavailable", "delay"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("FLEET_TEST_FIXED_NATIVE_READER", mode)
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			started := time.Now()
			sample, err := readNativeActivity(ctx, pin, row)
			if mode == "echo" {
				if err != nil || sample.Association != association || sample.Status != "inProgress" {
					t.Fatal("fixed command/stdin/echo wiring failed", err)
				}
			} else if err == nil {
				t.Fatal("failed native read became activity")
			}
			if mode == "delay" && time.Since(started) > 2*time.Second {
				t.Fatal("managed native reader did not settle deadline")
			}
		})
	}
}
