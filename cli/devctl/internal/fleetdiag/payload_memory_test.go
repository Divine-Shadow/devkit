package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func payloadFixtureBinding() hostPayloadBinding {
	return hostPayloadBinding{WorkerIdentity: WorkerIdentity{Station: "fixture-node", Slot: "1", UUID: "11111111-1111-4111-8111-111111111111", Generation: "22222222-2222-4222-8222-222222222222"}, ExpectedSource: "/nix/store/fixture-rootfs", ProducerSHA256: strings.Repeat("a", 64), ReceiverSHA256: strings.Repeat("b", 64), StationPolicy: "linux-only", ReaderPath: "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-fixture-fixed-host-receiver/bin/read", ReceivingReceiptRef: "fixture-environment-host-receiving"}
}
func payloadFixtureWire(t *testing.T, b hostPayloadBinding, now time.Time) []byte {
	t.Helper()
	fact := func(value uint64, kind string) map[string]any {
		return map[string]any{"supported": true, "value": value, "kind": kind}
	}
	events := map[string]any{}
	eventValues := map[string]any{}
	for _, name := range []string{"low", "high", "max", "oom", "oom_kill", "oom_group_kill"} {
		events[name] = fact(0, "value")
		eventValues[name] = 0
	}
	pressure := map[string]any{}
	for _, kind := range []string{"some", "full"} {
		pressure[kind] = map[string]any{"supported": true, "kind": "value", "value": map[string]any{"avg10": 0.0, "avg60": 0.0, "avg300": 0.0, "totalMicroseconds": 0}}
	}
	wire := map[string]any{"schemaVersion": payloadMemorySchema, "producer": map[string]any{"name": "fixed-incus-payload-memory-reader", "sha256": b.ProducerSHA256}, "observationStartedAt": now.Format(time.RFC3339Nano), "observedAt": now.Format(time.RFC3339Nano), "readOnly": true, "station": b.Station, "slot": b.Slot, "status": "observed", "binding": map[string]any{"status": "Running", "workerUuid": b.UUID, "workerGeneration": b.Generation, "source": b.ExpectedSource, "resourceClass": map[string]any{"limits.memory": "8GiB", "limits.memory.swap": "true", "limits.cpu": "2"}}, "payloadPath": "/sys/fs/cgroup/lxc.payload.product-workers_product-worker-" + b.Slot, "payloadIdentity": map[string]any{"device": 0, "inode": 123}, "prePostBindingMatched": true, "installedEntry": map[string]any{"supported": false, "value": nil, "kind": "unknown", "reason": "not-observed-by-payload-reader"}, "consistency": "fixture sequential counters", "counters": map[string]any{"currentBytes": fact(0, "value"), "maxBytes": map[string]any{"supported": true, "value": nil, "kind": "unbounded"}, "anonBytes": fact(0, "value"), "fileBytes": fact(0, "value"), "kernelBytes": fact(0, "value"), "swapCurrentBytes": fact(0, "value"), "swapMaxBytes": fact(0, "finite"), "events": map[string]any{"supported": true, "kind": "value", "value": eventValues}, "eventCounters": events, "memoryPressure": pressure, "fieldSupport": map[string]any{"memory.current": map[string]any{"supported": true}, "memory.max": map[string]any{"supported": true}, "memory.stat": map[string]any{"supported": true}, "memory.swap.current": map[string]any{"supported": true}, "memory.swap.max": map[string]any{"supported": true}, "memory.events": map[string]any{"supported": true}, "memory.pressure": map[string]any{"supported": true}}}}
	data, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
func payloadWireChange(t *testing.T, data []byte, change func(map[string]any)) []byte {
	t.Helper()
	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	change(wire)
	out, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func TestPayloadCountersPreserveZeroMaxAndIndependentUnknowns(t *testing.T) {
	b := payloadFixtureBinding()
	now := fixtureNow()
	data := payloadFixtureWire(t, b, now)
	observation, err := decodePayloadMemory(data, b, now, now)
	if err != nil {
		t.Fatal(err)
	}
	c := observation.Counters
	if observation.State != "current" || c == nil || !c.CurrentBytes.Supported || c.CurrentBytes.Value == nil || *c.CurrentBytes.Value != 0 || c.MaxBytes.Kind != "unbounded" || c.MaxBytes.Value != nil || c.SwapMaxBytes.Value == nil || *c.SwapMaxBytes.Value != 0 || !c.MemoryPressure["full"].Supported || observation.InstalledEntry.State != "unknown" {
		t.Fatal("finite zero, unbounded, PSI or source scope conflated")
	}
	data = payloadWireChange(t, data, func(w map[string]any) {
		c := w["counters"].(map[string]any)
		c["kernelBytes"] = map[string]any{"supported": false, "value": 99, "kind": "value", "reason": "raw private diagnostic"}
		c["eventCounters"].(map[string]any)["oom_kill"] = map[string]any{"supported": true, "value": nil, "kind": "value"}
	})
	observation, err = decodePayloadMemory(data, b, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if observation.State != "partial" || observation.Counters.KernelBytes.Value != nil || observation.Counters.KernelBytes.Supported || observation.Counters.EventCounters["oom_kill"].Supported || !observation.Counters.CurrentBytes.Supported || strings.Contains(observation.Counters.KernelBytes.Reason, "private") {
		t.Fatal("one unsupported counter erased independent facts or exposed arbitrary diagnostic")
	}
}
func TestPayloadRejectsWrongScopeProducerClockAndInitScope(t *testing.T) {
	b := payloadFixtureBinding()
	now := fixtureNow()
	original := payloadFixtureWire(t, b, now)
	changes := map[string]func(map[string]any){
		"producer":              func(w map[string]any) { w["producer"].(map[string]any)["sha256"] = strings.Repeat("b", 64) },
		"station":               func(w map[string]any) { w["station"] = "other" },
		"slot":                  func(w map[string]any) { w["slot"] = "2" },
		"generation":            func(w map[string]any) { w["binding"].(map[string]any)["workerGeneration"] = "replacement" },
		"source":                func(w map[string]any) { w["binding"].(map[string]any)["source"] = "other-rootfs" },
		"changed":               func(w map[string]any) { w["prePostBindingMatched"] = false },
		"missing-device":        func(w map[string]any) { delete(w["payloadIdentity"].(map[string]any), "device") },
		"null-device":           func(w map[string]any) { w["payloadIdentity"].(map[string]any)["device"] = nil },
		"missing-inode":         func(w map[string]any) { delete(w["payloadIdentity"].(map[string]any), "inode") },
		"null-inode":            func(w map[string]any) { w["payloadIdentity"].(map[string]any)["inode"] = nil },
		"error-bearing-success": func(w map[string]any) { w["errorCode"] = "incarnation-mismatch" },
		"inode":                 func(w map[string]any) { w["payloadIdentity"].(map[string]any)["inode"] = 0 },
		"init-scope":            func(w map[string]any) { w["payloadPath"] = "/sys/fs/cgroup/init.scope" },
		"future":                func(w map[string]any) { w["observedAt"] = "2099-01-01T00:00:00Z" },
		"replayed": func(w map[string]any) {
			w["observationStartedAt"] = now.Add(-time.Minute).Format(time.RFC3339Nano)
			w["observedAt"] = now.Add(-time.Minute).Format(time.RFC3339Nano)
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			r, err := decodePayloadMemory(payloadWireChange(t, original, change), b, now, now)
			if err == nil || r.State != "unknown" || r.Counters != nil {
				t.Fatal("unverified host payload became current")
			}
		})
	}
	duplicate := bytes.Replace(original, []byte(`"readOnly":true`), []byte(`"readOnly":true,"ReadOnly":false`), 1)
	if _, err := decodePayloadMemory(duplicate, b, now, now); err == nil {
		t.Fatal("duplicate identity metadata accepted")
	}
}
func TestHostBindingIsSeparateFixedCapability(t *testing.T) {
	b := payloadFixtureBinding()
	data, _ := json.Marshal(map[string]any{"schemaVersion": "devkit/fleet-host-payload-bindings/v1", "bindings": []hostPayloadBinding{b}})
	if rows, err := parseHostPayloadBindings(data, []Station{{Name: b.Station}}); err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	injected := bytes.Replace(data, []byte(`"readerPath":`), []byte(`"command":"incus exec arbitrary","readerPath":`), 1)
	if _, err := parseHostPayloadBindings(injected, []Station{{Name: b.Station}}); err == nil {
		t.Fatal("arbitrary command accepted as host binding")
	}
	duplicate := bytes.Replace(data, []byte(`"producerSha256":`), []byte(`"ProducerSha256":"bad","producerSha256":`), 1)
	if _, err := parseHostPayloadBindings(duplicate, []Station{{Name: b.Station}}); err == nil {
		t.Fatal("ambiguous trusted pin accepted")
	}
}
func payloadShell(t *testing.T, body string) string {
	t.Helper()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "fixed-host-receiver")
	if err := os.WriteFile(path, []byte("#!"+shell+"\nset -eu\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}
func payloadTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	return payloadQuote(path)
}
func payloadQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }
func TestFixedHostReceiverHasNoArgvAndReceivesOnlyTuple(t *testing.T) {
	b := payloadFixtureBinding()
	now := time.Now()
	response := filepath.Join(t.TempDir(), "response.json")
	request := filepath.Join(t.TempDir(), "request.json")
	if err := os.WriteFile(response, payloadFixtureWire(t, b, now), 0600); err != nil {
		t.Fatal(err)
	}
	poison := payloadShell(t, payloadTool(t, "touch")+" "+payloadQuote(filepath.Join(t.TempDir(), "must-not-run")))
	t.Setenv("BASH_ENV", poison)
	t.Setenv("PYTHONPATH", "/fixture/poison")
	t.Setenv("INCUS_SOCKET", "/fixture/poison")
	b.ReaderPath = payloadShell(t, "test \"$#\" -eq 0\ntest -z \"${BASH_ENV+x}\"\ntest -z \"${PYTHONPATH+x}\"\ntest -z \"${INCUS_SOCKET+x}\"\n"+payloadTool(t, "cat")+" > "+payloadQuote(request)+"\n"+payloadTool(t, "cat")+" "+payloadQuote(response))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	r, err := readHostPayloadWithQualification(ctx, b, func(context.Context, hostPayloadBinding) (string, error) { return b.ReaderPath, nil })
	if err != nil || r.State != "current" {
		t.Fatal(r, err)
	}
	data, err := os.ReadFile(request)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]string
	if json.Unmarshal(data, &fields) != nil || len(fields) != 5 || fields["workerGeneration"] != b.Generation || fields["expectedSource"] != b.ExpectedSource {
		t.Fatal("fixed request carried commands or lost tuple")
	}
}
func TestQualifiedProviderCleanupBeatsActualCommandCancellation(t *testing.T) {
	b := payloadFixtureBinding()
	ready := filepath.Join(t.TempDir(), "ready")
	failure := map[string]any{"schemaVersion": payloadMemorySchema, "producer": map[string]any{"name": "fixed-incus-payload-memory-reader", "sha256": b.ProducerSHA256}, "readOnly": true, "errorCode": "incus-query-child-not-reaped"}
	data, _ := json.Marshal(failure)
	path := payloadShell(t, "printf '%s\n' "+payloadQuote(string(data))+"\n"+payloadTool(t, "touch")+" "+payloadQuote(ready)+"\n"+payloadTool(t, "sleep")+" 30")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.Command(path)
	done := make(chan error, 1)
	go func() { _, err := readHostPayloadCommand(ctx, b, cmd, time.Now); done <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("fixture did not start")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, errPublicationCleanup) || !errors.Is(err, context.Canceled) || cmd.ProcessState == nil {
			t.Fatal("qualified cleanup outcome lost to cancellation or command not joined", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("owned synthetic process group did not settle")
	}
}

func TestPayloadPresentationKeepsLegacyShapeAndHistoricalValuesHonest(t *testing.T) {
	legacy, err := json.Marshal(emptyRow("fixture-node"))
	if err != nil || bytes.Contains(legacy, []byte(`"payloadMemory"`)) {
		t.Fatal("unconfigured legacy row gained a payload source")
	}
	b := payloadFixtureBinding()
	now := fixtureNow()
	r, err := decodePayloadMemory(payloadFixtureWire(t, b, now), b, now, now)
	if err != nil {
		t.Fatal(err)
	}
	reading := payloadSetReading(map[string]PayloadMemoryObservation{b.Slot: r})
	ram, _, swap, oom, psi := payloadHealthSummaries(reading)
	if !strings.Contains(ram, "0.00GiB/unbounded") || !strings.Contains(swap, "0.00GiB/0.00GiB") || !strings.Contains(oom, "oom=0/kill=0") || !strings.Contains(psi, "some=0.00/full=0.00") {
		t.Fatal("presentation lost zero, max or scoped counts")
	}
	old := agePayloadMemory(reading, now.Add(2*time.Second), time.Second)
	ram, _, _, _, _ = payloadHealthSummaries(old)
	if old.State != "unknown" || strings.Contains(ram, "GiB") || !strings.Contains(ram, "stale") {
		t.Fatal("expired payload counters presented as current")
	}
	future := agePayloadMemory(reading, now.Add(-time.Minute), time.Minute)
	if payloadSingle(t, future).State != "unknown" {
		t.Fatal("clock rollback retained a current future source")
	}
}

func TestPayloadContradictorySupportAndEventMapQuarantineOnlyTheirFacts(t *testing.T) {
	b := payloadFixtureBinding()
	now := fixtureNow()
	data := payloadFixtureWire(t, b, now)
	data = payloadWireChange(t, data, func(w map[string]any) {
		c := w["counters"].(map[string]any)
		c["fieldSupport"].(map[string]any)["memory.current"] = map[string]any{"supported": false}
		c["events"].(map[string]any)["value"].(map[string]any)["oom_kill"] = 9
	})
	r, err := decodePayloadMemory(data, b, now, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "partial" || r.Counters.CurrentBytes.Supported || r.Counters.CurrentBytes.Value != nil || r.Counters.EventCounters["oom_kill"].Supported || !r.Counters.EventCounters["oom"].Supported || !r.Counters.FileBytes.Supported || !r.Counters.MemoryPressure["some"].Supported {
		t.Fatal("contradictory support escaped or erased independent payload facts")
	}
}

func TestPayloadUUIDRepresentationMatchesTheSuppliedProvider(t *testing.T) {
	b := payloadFixtureBinding()
	b.UUID = "ABCDEFAB-1234-4ABC-8ABC-ABCDEFABCDEF"
	b.Generation = "BCDEFABC-1234-4BCD-8BCD-BCDEFABCDEFA"
	now := fixtureNow()
	if !payloadUUID(b.UUID) || !payloadUUID(b.Generation) {
		t.Fatal("producer-supported UUID representation rejected")
	}
	data := payloadPinData(t, b)
	if _, err := parseHostPayloadBindings(data, []Station{{Name: b.Station}}); err != nil {
		t.Fatal(err)
	}
	r, err := decodePayloadMemory(payloadFixtureWire(t, b, now), b, now, now)
	if err != nil || r.State != "current" {
		t.Fatal("exact echoed UUID representation lost", err)
	}
}

func TestPayloadMissingPressureComponentsAndNullEventsAreScopedUnknown(t *testing.T) {
	b := payloadFixtureBinding()
	now := fixtureNow()
	original := payloadFixtureWire(t, b, now)
	for _, field := range []string{"avg10", "avg60", "avg300", "totalMicroseconds"} {
		for _, null := range []bool{false, true} {
			t.Run(field+fmt.Sprint(null), func(t *testing.T) {
				data := payloadWireChange(t, original, func(w map[string]any) {
					value := w["counters"].(map[string]any)["memoryPressure"].(map[string]any)["some"].(map[string]any)["value"].(map[string]any)
					if null {
						value[field] = nil
					} else {
						delete(value, field)
					}
				})
				o, err := decodePayloadMemory(data, b, now, now)
				if err != nil {
					t.Fatal(err)
				}
				if o.Counters.MemoryPressure["some"].Supported || !o.Counters.MemoryPressure["full"].Supported || !o.Counters.CurrentBytes.Supported || !o.Counters.EventCounters["oom"].Supported {
					t.Fatal("missing component became zero or erased independent facts")
				}
			})
		}
	}
	for _, null := range []bool{false, true} {
		t.Run("raw-event"+fmt.Sprint(null), func(t *testing.T) {
			data := payloadWireChange(t, original, func(w map[string]any) {
				events := w["counters"].(map[string]any)["events"].(map[string]any)["value"].(map[string]any)
				if null {
					events["oom"] = nil
				} else {
					delete(events, "oom")
				}
			})
			o, err := decodePayloadMemory(data, b, now, now)
			if err != nil {
				t.Fatal(err)
			}
			if o.Counters.EventCounters["oom"].Supported || !o.Counters.EventCounters["oom_kill"].Supported || !o.Counters.MemoryPressure["some"].Supported || !o.Counters.CurrentBytes.Supported {
				t.Fatal("null event corroborated zero or erased unrelated facts")
			}
		})
	}
	o, err := decodePayloadMemory(original, b, now, now)
	if err != nil || !o.Counters.MemoryPressure["some"].Supported || o.Counters.MemoryPressure["some"].Value.TotalMicroseconds != 0 || !o.Counters.EventCounters["oom"].Supported || *o.Counters.EventCounters["oom"].Value != 0 {
		t.Fatal("explicit measured zeros rejected")
	}
}
