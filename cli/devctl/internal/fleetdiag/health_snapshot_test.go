package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

func TestSnapshotAndTableAreFiniteSelectedReports(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	configDir := filepath.Join(dir, "devkit")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	inventory := filepath.Join(dir, "inventory.json")
	if err := os.WriteFile(inventory, []byte(`{"version":1,"stations":[{"name":"alpha"},{"name":"beta"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	config, _ := json.Marshal(Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60})
	if err := os.WriteFile(filepath.Join(configDir, "fleet-diagnostics.json"), config, 0600); err != nil {
		t.Fatal(err)
	}
	var output, errors bytes.Buffer
	if code := Main(context.Background(), []string{"--snapshot", "--station", "beta"}, &output, &errors, false); code != 0 {
		t.Fatalf("snapshot exit%d: %s", code, errors.String())
	}
	var view View
	decoder := json.NewDecoder(&output)
	if err := decoder.Decode(&view); err != nil {
		t.Fatal(err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		t.Fatal("snapshot emitted more than one JSON value")
	}
	if !view.Complete || len(view.Stations) != 1 || view.Stations[0].Name != "beta" || view.Stations[0].SourceProcess.State != "unknown" {
		t.Fatalf("incorrect selected scope: %+v", view)
	}
	output.Reset()
	errors.Reset()
	if code := Main(context.Background(), []string{"--table", "--station", "alpha"}, &output, &errors, true); code != 0 {
		t.Fatalf("table exit%d: %s", code, errors.String())
	}
	if !strings.Contains(output.String(), "STATION") || !strings.Contains(output.String(), "alpha") || strings.Contains(output.String(), "beta") || strings.Contains(output.String(), "\x1b") {
		t.Fatal("finite table selection/format lost")
	}
	output.Reset()
	errors.Reset()
	if code := Main(context.Background(), []string{"--once"}, &output, &errors, false); code != 0 {
		t.Fatal(errors.String())
	}
	decoder = json.NewDecoder(&output)
	frames := 0
	for decoder.Decode(&view) == nil {
		frames++
	}
	if frames < 3 || !view.Complete || len(view.Stations) != 2 {
		t.Fatal("legacy JSONL full-roster stream changed")
	}
}

func TestSelectionRejectsUnknownAndAmbiguousModes(t *testing.T) {
	for _, args := range [][]string{{"--station"}, {"--station", "a", "--station", "a"}, {"--snapshot", "--watch"}, {"--table", "--once"}, {"--station", "../unsafe"}} {
		if _, err := parseViewOptions(args, false); err == nil {
			t.Fatalf("accepted invalid options: %v", args)
		}
	}
	if _, err := selectStations([]Station{{Name: "known"}}, []string{"missing"}); err == nil {
		t.Fatal("unknown station accepted")
	}
}

func TestCLIJoinedCleanupFailureStopsFiniteAndWatch(t *testing.T) {
	for _, mode := range []string{"--snapshot", "--watch"} {
		for _, interruption := range []error{context.DeadlineExceeded, context.Canceled} {
			t.Run(mode+"/"+interruption.Error(), func(t *testing.T) {
				dir := t.TempDir()
				t.Setenv("XDG_CONFIG_HOME", dir)
				configDir := filepath.Join(dir, "devkit")
				if err := os.Mkdir(configDir, 0700); err != nil {
					t.Fatal(err)
				}
				inventory := filepath.Join(dir, "inventory.json")
				if err := os.WriteFile(inventory, []byte(`{"version":1,"stations":[{"name":"alpha"},{"name":"beta"}]}`), 0600); err != nil {
					t.Fatal(err)
				}
				config, _ := json.Marshal(Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60})
				if err := os.WriteFile(filepath.Join(configDir, "fleet-diagnostics.json"), config, 0600); err != nil {
					t.Fatal(err)
				}
				parent, stop := context.WithTimeout(context.Background(), 500*time.Millisecond)
				defer stop()
				calls := 0
				var actual error
				collectCycle := func(ctx context.Context, stations []Station, _ Collector, now func() time.Time, emit func(View) error, _ *publicationSource, _ *modeGuard, _ *payloadSource) error {
					calls++
					if calls > 1 {
						return errPublicationCleanup
					}
					var cycle context.Context
					var cancel context.CancelFunc
					if interruption == context.DeadlineExceeded {
						cycle, cancel = context.WithTimeout(ctx, 100*time.Millisecond)
					} else {
						cycle, cancel = context.WithCancel(ctx)
					}
					defer cancel()
					station := statusFixtureStation()
					guard := newModeGuard(map[string]fleetmode.Station{"alpha": station}, func(context.Context, fleetmode.Station) statusObservation {
						t.Error("Windows read after helper cleanup failure")
						return statusObservation{}
					}, "/fixture/mode.json", nil)
					guard.readFile = func(context.Context, string) ([]byte, error) {
						if interruption == context.Canceled {
							time.AfterFunc(20*time.Millisecond, cancel)
						}
						return nil, errPublicationCleanup
					}
					fetch := guard.collector(func(ctx context.Context, s Station) Row {
						if s.Name == "alpha" {
							t.Error("Linux read after helper cleanup failure")
						}
						<-ctx.Done()
						return emptyRow(s.Name)
					})
					actual = collectWithModeGuard(cycle, stations, fetch, now, emit, nil, guard)
					return actual
				}
				var output, stderr bytes.Buffer
				code := mainWithModeCollector(parent, []string{mode}, &output, &stderr, false, collectCycle)
				if code != 2 || calls != 1 || !errors.Is(actual, errPublicationCleanup) || !errors.Is(actual, interruption) {
					t.Fatalf("joined cleanup lost at CLI boundary: code%d calls%d err%v stderr%s", code, calls, actual, stderr.String())
				}
				decoder := json.NewDecoder(&output)
				var final View
				for decoder.Decode(&final) == nil {
				}
				if final.Complete {
					t.Fatal("fatal cleanup was presented as complete")
				}
			})
		}
	}
}
