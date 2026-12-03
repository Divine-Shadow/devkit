package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestZeroArgumentViewUsesConfiguredInventoryAndExplicitUnknowns(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	inventory := filepath.Join(dir, "inventory.json")
	if err := os.WriteFile(inventory, []byte(`{"version":1,"controllers":{"unresolved":{"status":"configured"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfgDir := filepath.Join(dir, "devkit")
	if err := os.Mkdir(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60})
	if err := os.WriteFile(filepath.Join(cfgDir, "fleet-diagnostics.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	var output, diagnostics bytes.Buffer
	if code := Main(context.Background(), nil, &output, &diagnostics, false); code != 0 {
		t.Fatalf("exit%d: %s", code, diagnostics.String())
	}
	decoder := json.NewDecoder(&output)
	frames := 0
	for {
		var v View
		err := decoder.Decode(&v)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		frames++
		if len(v.Stations) != 1 || v.Stations[0].Name != "unresolved" || v.Stations[0].Reachability.State != "unknown" {
			t.Fatalf("invented state: %+v", v)
		}
		if frames == 2 && !v.Complete {
			t.Fatal("finite view not settled")
		}
		if v.Stations[0].HostObservation.State != "unknown" || v.Stations[0].WSLObservation.State != "unknown" {
			t.Fatal("invented host or WSL observation")
		}
		if frames == 2 && v.Stations[0].ConfiguredSSH.Outcome != "not_configured" {
			t.Fatal("missing explicit unsupported configured route")
		}
	}
	if frames != 2 {
		t.Fatalf("got%d frames", frames)
	}
}

func TestConfigurationRejectsUnboundedCollection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	for _, input := range []string{`{"inventoryPath":"relative"}`, `{"inventoryPath":"/inventory","timeoutSeconds":999}`, `{"inventoryPath":"/inventory","command":"secret"}`} {
		if err := os.WriteFile(path, []byte(input), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Fatalf("accepted %s", input)
		}
	}
}

func TestWatchStopsOnCancellationWithoutAnotherRefresh(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	inventory := filepath.Join(dir, "inventory.json")
	os.WriteFile(inventory, []byte(`{"version":1,"stations":[{"name":"unresolved"}]}`), 0600)
	os.Mkdir(filepath.Join(dir, "devkit"), 0700)
	cfg, _ := json.Marshal(Config{InventoryPath: inventory, RefreshSeconds: 1, TimeoutSeconds: 1, StaleSeconds: 60})
	os.WriteFile(filepath.Join(dir, "devkit", "fleet-diagnostics.json"), cfg, 0600)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	writer := &cancelWriter{cancel: cancel}
	var diagnostics bytes.Buffer
	if code := Main(ctx, []string{"--watch"}, writer, &diagnostics, false); code != 0 {
		t.Fatalf("exit%d: %s", code, diagnostics.String())
	}
	if strings.Count(writer.String(), `"complete":true`) != 1 {
		t.Fatal("refresh continued after cancellation")
	}
}

type cancelWriter struct {
	bytes.Buffer
	cancel context.CancelFunc
}

func (w *cancelWriter) Write(p []byte) (int, error) {
	n, e := w.Buffer.Write(p)
	if bytes.Contains(p, []byte(`"complete":true`)) {
		w.cancel()
	}
	return n, e
}
