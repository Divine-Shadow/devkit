package fleetdiag

import (
	"encoding/json"
	"testing"
	"time"
)

const nativeFixtureExecutable = "/nix/store/fixture-product-worker-codex-server/bin/product-worker-codex-server"

func nativeAssociationFixture() nativeAssociation {
	return nativeAssociation{SchemaVersion: 1, Provider: "native", Target: "product-worker-2", WorkerUUID: "fixture-worker", WorkerGeneration: "fixture-generation", WorkspaceID: "fixture-workspace", Root: "/workspaces/product/fixture", ThreadID: "fixture-native-thread", TurnID: "fixture-native-turn", ReadBindingRef: "fixture_read_1", AssociatedAt: "2026-12-03T12:00:00Z"}
}

func TestNativeAssociationIsBoundedMetadataOnly(t *testing.T) {
	expected := nativeAssociationFixture()
	raw, _ := json.Marshal(expected)
	got, err := decodeNativeAssociation(raw, fixtureNow())
	if err != nil || got != expected {
		t.Fatal("public association changed", err)
	}
	var wire map[string]any
	json.Unmarshal(raw, &wire)
	for _, field := range []string{"workerUuid", "workerGeneration", "workspaceId", "root", "threadId", "turnId", "readBindingRef", "associatedAt", "provider", "target"} {
		changed := map[string]any{}
		for key, value := range wire {
			changed[key] = value
		}
		changed[field] = ""
		data, _ := json.Marshal(changed)
		if _, err := decodeNativeAssociation(data, fixtureNow()); err == nil {
			t.Fatalf("accepted missing %s", field)
		}
	}
	wire["socketPath"] = "/private/socket"
	raw, _ = json.Marshal(wire)
	if _, err := decodeNativeAssociation(raw, fixtureNow()); err == nil {
		t.Fatal("association accepted private/unknown input fields")
	}
	expected.AssociatedAt = "2099-01-01T00:00:00Z"
	raw, _ = json.Marshal(expected)
	if _, err := decodeNativeAssociation(raw, fixtureNow()); err == nil {
		t.Fatal("future association accepted")
	}
}

func TestNativeResponseMustEchoAssociationAndActualStatus(t *testing.T) {
	expected := nativeAssociationFixture()
	raw, _ := json.Marshal(expected)
	var wire map[string]any
	json.Unmarshal(raw, &wire)
	wire["kind"] = "turn"
	wire["status"] = "inProgress"
	wire["observedAt"] = fixtureNow().Format(time.RFC3339Nano)
	raw, _ = json.Marshal(wire)
	sample, err := decodeNativeActivity(raw, expected, fixtureNow())
	if err != nil || sample.Status != "inProgress" || sample.ObservedAt != wire["observedAt"] || sample.AllocationIdentity != (AllocationIdentity{}) {
		t.Fatal("response did not preserve independent source/allocation boundaries", err)
	}
	for _, field := range []string{"workerUuid", "workerGeneration", "workspaceId", "root", "target", "threadId", "turnId", "readBindingRef", "associatedAt", "status", "kind", "observedAt"} {
		changed := map[string]any{}
		for key, value := range wire {
			changed[key] = value
		}
		changed[field] = "different"
		data, _ := json.Marshal(changed)
		if _, err := decodeNativeActivity(data, expected, fixtureNow()); err == nil {
			t.Fatalf("accepted changed %s", field)
		}
	}
	wire["observedAt"] = "2099-01-01T00:00:00Z"
	raw, _ = json.Marshal(wire)
	if _, err := decodeNativeActivity(raw, expected, fixtureNow()); err == nil {
		t.Fatal("future native status accepted")
	}
}
