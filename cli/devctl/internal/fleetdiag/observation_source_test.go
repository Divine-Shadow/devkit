package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedNativeActivityRequiresThisRefreshCompatiblePin(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux managed file reader fixture")
	}
	for _, mode := range []string{"compatible", "missing", "empty", "workspace", "root", "executable", "unreadable", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			data, initial, pins := nativeRuntimePublication(t)
			pin := pins[0]
			directory := t.TempDir()
			pubPath := filepath.Join(directory, "publication.json")
			pinPath := filepath.Join(directory, "pins.json")
			pin.ReceivingDirectory = filepath.Join(directory, "unexecuted-receiving")
			pin.ReceivingReceipt = filepath.Join(pin.ReceivingDirectory, "RECIPIENT-BINDING.json")
			pin.Context.Path = filepath.Join(pin.ReceivingDirectory, "context")
			var binding nativeBindingRow
			for _, row := range initial.nativeBindings {
				binding = row
				break
			}
			sampled := time.Now().UTC().Format(time.RFC3339Nano)
			sample := nativeReadRecord{Station: binding.Station, Slot: binding.Slot, RequestRef: binding.RequestRef, Association: binding.Association, Kind: "turn", Status: "inProgress", ObservedAt: sampled, ReaderBinding: nativePinBinding(pin)}
			var document map[string]json.RawMessage
			json.Unmarshal(data, &document)
			document["nativeActivityObservations"], _ = json.Marshal([]nativeReadRecord{sample})
			data, _ = json.Marshal(document)
			if err := os.WriteFile(pubPath, data, 0600); err != nil {
				t.Fatal(err)
			}
			configured := pin
			switch mode {
			case "workspace":
				configured.WorkspaceID = "changed-workspace"
			case "root":
				configured.Root = "/workspaces/product/changed"
			case "executable":
				configured.NativeActivityExecutable = "/nix/store/changed-product-worker-codex-server/bin/product-worker-codex-server"
			}
			entries := []currentWorkerBinding{configured}
			if mode == "empty" {
				entries = nil
			}
			payload, _ := json.Marshal(map[string]any{"schemaVersion": "environment/fleet-current-worker-bindings/v1", "bindings": entries})
			switch mode {
			case "missing":
			case "unreadable":
				if err := os.Mkdir(pinPath, 0700); err != nil {
					t.Fatal(err)
				}
			case "blocked":
				mkfifo, err := exec.LookPath("mkfifo")
				if err != nil {
					t.Fatal(err)
				}
				if output, err := exec.Command(mkfifo, pinPath).CombinedOutput(); err != nil {
					t.Fatal(err, string(output))
				}
			default:
				if err := os.WriteFile(pinPath, payload, 0600); err != nil {
					t.Fatal(err)
				}
			}
			var loaded atomic.Bool
			readFile := func(ctx context.Context, path string) ([]byte, error) {
				raw, err := readRegularBytesCommand(ctx, publicationTestCommand(path, "", ""))
				if path == pinPath && err == nil {
					loaded.Store(true)
				}
				return raw, err
			}
			write := func(ctx context.Context, u workerUpdate) (*publication, error) {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				updated, err := mergeWorkerUpdate(data, u, time.Now())
				if err != nil {
					return nil, err
				}
				data = updated
				return parsePublication(data, time.Now())
			}
			deps := observationSourceDependencies{readFile: readFile, readWorker: func(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
				return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), ReceiptRef: "fixture metadata"}, nil
			}, writeWorker: write, readNative: func(context.Context, currentWorkerBinding, nativeBindingRow) (nativeReadRecord, error) {
				return nativeReadRecord{}, errors.New("fixture reader unavailable")
			}, writeNative: func(ctx context.Context, u nativeReadUpdate) (*publication, error) {
				return write(ctx, workerUpdate{NativeRead: &u})
			}}
			source := newObservationSource(Config{PublicationPath: pubPath, CurrentWorkerBindingsPath: pinPath, TimeoutSeconds: 1, StaleSeconds: 60}, []Station{{Name: "fixture-node"}}, deps)
			ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			defer cancel()
			current := false
			history := false
			independentBeforePin := false
			err := collect(ctx, []Station{{Name: "fixture-node"}}, func(context.Context, Station) Row {
				r := emptyRow("fixture-node")
				r.Memory = Reading{State: "current", Source: "fixture telemetry"}
				return r
			}, time.Now, func(view View) error {
				row := view.Stations[0]
				if row.Activity.State == "current" {
					if !loaded.Load() {
						t.Fatal("automatic cache became current before this refresh loaded pins")
					}
					current = true
				}
				if row.Assignments.State == "current" && row.Memory.State == "current" && !loaded.Load() {
					independentBeforePin = true
				}
				if value, ok := row.Activity.Value.(ActivitySet); ok {
					for _, old := range value.StaleObservations {
						if old.ObservedAt == sampled {
							history = true
						}
					}
				}
				return nil
			}, source)
			if err != nil && !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			if mode == "compatible" {
				if !current {
					t.Fatal("compatible current pin did not admit cached source observation")
				}
			} else {
				if current {
					t.Fatal("missing/changed pin admitted cached activity")
				}
				if !history {
					t.Fatal("unverified cache lost its original historical source timestamp")
				}
			}
			if mode == "blocked" && !independentBeforePin {
				t.Fatal("pin I/O blocked independent Scheduler/telemetry values")
			}
		})
	}
}

func TestNativeCoverageNeverReenablesSchedulerDisabledActivity(t *testing.T) {
	for _, mode := range []string{"pending", "ended", "observed", "manual-allowed"} {
		t.Run(mode, func(t *testing.T) {
			document, input, pin := nativePublicationFixture(t)
			base := publicationFixture(t)
			var placements []PublishedPlacement
			json.Unmarshal(document["placements"], &placements)
			raw, _ := json.Marshal(fixtureEntry(base, "placements"))
			var unrelated PublishedPlacement
			json.Unmarshal(raw, &unrelated)
			unrelated.RequestRef = "unrelated-request"
			placements = append(placements, unrelated)
			document["placements"], _ = json.Marshal(placements)
			var manual PublishedActivity
			raw, _ = json.Marshal(fixtureEntry(base, "activities"))
			json.Unmarshal(raw, &manual)
			manual.RequestRef = "unrelated-request"
			manual.ObservedAt = "2026-12-03T12:00:04Z"
			document["activities"], _ = json.Marshal([]PublishedActivity{manual})
			var coverage []PublicationCoverage
			json.Unmarshal(document["coverage"], &coverage)
			coverage[0].Activity = "none"
			if mode == "manual-allowed" {
				coverage[0].Activity = "partial"
			}
			document["coverage"], _ = json.Marshal(coverage)
			if err := mergeNativeBinding(document, input, &pin, fixtureNow()); err != nil {
				t.Fatal(err)
			}
			if mode == "ended" {
				retire := input
				retire.Operation = "retire"
				retire.Disposition = "ended"
				if err := mergeNativeBinding(document, retire, nil, fixtureNow()); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "observed" {
				rows, _, _ := normalizeNativeBindings(document["nativeActivityBindings"], fixtureNow())
				sample := nativeSampleFixture(input, "inProgress")
				if err := mergeNativeRead(document, nativeReadUpdate{Binding: rows[input.allocation().key()], Sample: &sample, StaleSeconds: 60}, fixtureNow()); err != nil {
					t.Fatal(err)
				}
			}
			data, _ := json.Marshal(document)
			p, err := parsePublication(data, fixtureNow())
			if err != nil {
				t.Fatal(err)
			}
			row := p.withNativePins([]currentWorkerBinding{pin}, fixtureNow()).apply(emptyRow("fixture-node"), fixtureNow(), time.Minute)
			if mode == "manual-allowed" {
				if row.Activity.State != "current" || len(row.Activity.Value.(ActivitySet).Observations) != 1 || row.Activity.Value.(ActivitySet).Observations[0].RequestRef != "unrelated-request" {
					t.Fatal("independently permitted Scheduler source was hidden")
				}
			} else if mode != "observed" {
				if row.Activity.State != "unknown" {
					t.Fatal("binding alone reenabled disabled Scheduler activity")
				}
			} else {
				if row.Activity.State != "current" {
					t.Fatal("actual independent native observation was hidden")
				}
				value := row.Activity.Value.(ActivitySet)
				if len(value.Observations) != 1 || value.Observations[0].TurnID != input.Association.TurnID {
					t.Fatal("unrelated Scheduler-disabled row leaked into native coverage")
				}
			}
		})
	}
}
