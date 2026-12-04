package fleetmode

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPerformanceCountersKeepPhysicalCommitAndUnknownSeparate(t *testing.T) {
	at := time.Now().UTC().Format(time.RFC3339Nano)
	out := unknownWindowsResources()
	applyPerformancePages(&out, performancePages{PageSize: 4096, PhysicalAvailable: 0, CommitLimit: 100, CommitTotal: 25}, at)
	if out.PhysicalAvailableBytes.Value == nil || *out.PhysicalAvailableBytes.Value != 0 || out.CommitHeadroomBytes.Value == nil || *out.CommitHeadroomBytes.Value != 75*4096 || out.CommitHeadroomBytes.ObservedAt != at {
		t.Fatalf("incorrect physical/commit conversion: %+v", out)
	}
	applyPerformancePages(&out, performancePages{PageSize: 4096, PhysicalAvailable: math.MaxUint64, CommitLimit: 1, CommitTotal: 2}, at)
	if out.PhysicalAvailableBytes.State != "unknown" || out.PhysicalAvailableBytes.Value != nil || out.CommitHeadroomBytes.Value != nil || out.CommittedBytes.Value == nil {
		t.Fatal("overflow/invalid difference invented a measurement or erased independent counter")
	}
	if out.FuturePagefileGrowthBytes.Value != nil {
		t.Fatal("future growth inferred from counters")
	}
}

func TestCIMPartialRecordsPreserveEarlierFalseAndEmptyMeasurements(t *testing.T) {
	now := time.Now().UTC()
	at := now.Format(time.RFC3339Nano)
	out := unknownWindowsResources()
	applyPerformancePages(&out, performancePages{PageSize: 4096, PhysicalAvailable: 7, CommitLimit: 100, CommitTotal: 25}, at)
	var data bytes.Buffer
	encode := json.NewEncoder(&data)
	encode.Encode(map[string]any{"schemaVersion": 1, "field": "policy", "observedAt": at, "value": false})
	encode.Encode(map[string]any{"schemaVersion": 1, "field": "settings", "observedAt": at, "value": []PagefileSetting{}})
	data.WriteString(`{"schemaVersion":1,"field":"usage"`)
	applyCIMResourceLines(&out, data.Bytes(), now)
	if out.AutomaticManagedPagefile.Value == nil || *out.AutomaticManagedPagefile.Value || out.PagefileSettings.Value == nil || len(*out.PagefileSettings.Value) != 0 || out.PagefileUsage.Value != nil || out.PhysicalAvailableBytes.Value == nil || *out.PhysicalAvailableBytes.Value != 7*4096 {
		t.Fatalf("partial facts lost or fabricated: %+v", out)
	}
	var duplicate bytes.Buffer
	json.NewEncoder(&duplicate).Encode(map[string]any{"schemaVersion": 1, "field": "policy", "observedAt": at, "value": false})
	json.NewEncoder(&duplicate).Encode(map[string]any{"schemaVersion": 1, "field": "policy", "observedAt": at, "value": true})
	applyCIMResourceLines(&out, duplicate.Bytes(), now)
	if out.AutomaticManagedPagefile.Value != nil || out.PhysicalAvailableBytes.Value == nil {
		t.Fatal("conflicting policy was accepted or erased memory")
	}
}

type resourceFakeOps struct {
	*fakeAgentOps
	calls int
	value WindowsResources
}

func (o *resourceFakeOps) ObserveResources(context.Context) WindowsResources {
	o.calls++
	return o.value
}

func TestResourceVerbNeverCallsModeOrWSLOperations(t *testing.T) {
	cfg := agentFixture(t)
	ops := &resourceFakeOps{fakeAgentOps: &fakeAgentOps{host: cfg.ExpectedHostname}, value: unknownWindowsResources()}
	result := runAgentWithOps(context.Background(), "resources", cfg, ops)
	if result.Error != "" || result.Resources == nil || result.Mode != "resources" || agentResultExit("resources", result) != 0 || ops.calls != 1 || ops.records.Load() != 0 || ops.stops.Load() != 0 || ops.forces.Load() != 0 || ops.observations.Load() != 0 || ops.keeperObservations.Load() != 0 {
		t.Fatalf("resource verb entered mode/lifecycle path: %+v", result)
	}
	status := runAgentWithOps(context.Background(), "status", cfg, ops)
	if status.Error != "" || status.Resources != nil || ops.calls != 1 || !status.WSLOff || !status.RestartInhibited {
		t.Fatal("unknown optional resources erased or gated verified mode facts")
	}
	data, _ := json.Marshal(resourceWireResult(result))
	var wire map[string]json.RawMessage
	json.Unmarshal(data, &wire)
	for _, key := range []string{"wslOff", "restartInhibited", "modeRecorded", "stages"} {
		if _, exists := wire[key]; exists {
			t.Fatal("resource verb manufactured a mode observation", key)
		}
	}
	ops.value.CleanupFailed = true
	failed := runAgentWithOps(context.Background(), "resources", cfg, ops)
	if failed.Resources == nil || !failed.Resources.CleanupFailed || failed.Error == "" || agentResultExit("resources", failed) != 1 {
		t.Fatal("unconfirmed resource helper cleanup was swallowed")
	}
}

func TestOptionalUnqualifiedVHDDoesNotInvalidateBaseConfiguration(t *testing.T) {
	cfg := agentFixture(t)
	cfg.VHDBacking = &VHDBackingBinding{Path: "unqualified"}
	data, _ := json.Marshal(cfg)
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadAgentConfig(path); err != nil {
		t.Fatal("optional backing input blocked base mode configuration", err)
	}
	if validVHDBacking(*cfg.VHDBacking) {
		t.Fatal("unqualified backing was accepted")
	}
	if validLocalWindowsPath(`\\server\share\ext4.vhdx`) || validLocalWindowsPath(`C:\one\..\two\ext4.vhdx`) {
		t.Fatal("nonlocal/relative backing route accepted")
	}
}

func TestResourceSSHVerbIsFixedAndDataCannotChooseCommand(t *testing.T) {
	station := Station{Name: "Derp", Host: "192.0.2.1", User: "fixture", Port: 22, ExpectedHostname: "DERP-PC", IdentityFile: "/fixture/id", KnownHostsFile: "/fixture/known"}
	args, err := SSHArguments(station, "resources")
	if err != nil || !strings.Contains(args[len(args)-1], "agent resources --config") {
		t.Fatal("fixed resources verb missing", err)
	}
	if _, err := SSHArguments(station, "resources; whoami"); err == nil {
		t.Fatal("arbitrary remote command accepted")
	}
}
