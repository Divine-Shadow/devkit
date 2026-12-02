package fleetdiag

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSlowStationDoesNotDelayCurrentFrame(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	fast := make(chan View, 4)
	fetch := func(ctx context.Context, s Station) Row {
		row := emptyRow(s.Name)
		if s.Name == "offline" {
			<-ctx.Done()
			return row
		}
		row.Reachability = Reading{State: "current", Value: "reachable"}
		return row
	}
	go func() {
		done <- Collect(ctx, []Station{{Name: "offline"}, {Name: "online"}}, fetch, time.Now, func(v View) error { fast <- v; return nil })
	}()
	select {
	case <-fast: // initial consolidated view
	case <-time.After(time.Second):
		t.Fatal("initial frame blocked")
	}
	select {
	case v := <-fast:
		if v.Complete || len(v.Stations) != 2 || v.Stations[1].Reachability.State != "current" || v.Stations[0].Reachability.State != "unknown" {
			t.Fatalf("bad partial frame: %+v", v)
		}
		if v.Stations[1].Assignments.State != "unknown" || v.Stations[1].Activity.State != "unknown" {
			t.Fatal("invented assignment or activity")
		}
	case <-time.After(time.Second):
		t.Fatal("offline station blocked online reading")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancellation did not return")
	}
}

func TestOutputFailureCancelsCollectors(t *testing.T) {
	want := errors.New("closed output")
	calls := 0
	err := Collect(context.Background(), []Station{{Name: "station"}}, func(ctx context.Context, s Station) Row { return emptyRow(s.Name) }, time.Now, func(View) error { calls++; return want })
	if !errors.Is(err, want) || calls != 1 {
		t.Fatalf("got %v after %d frames", err, calls)
	}
}

func TestInventoryIncludesUnresolvedControllersWithoutTrustingState(t *testing.T) {
	inventory := `{"version":1,"stations":[{"name":"station","state":"active","nix_last_seen":"2020-01-01"}],"controllers":{"unresolved":{"status":"route-unresolved"}}}`
	stations, err := LoadInventory(strings.NewReader(inventory))
	if err != nil {
		t.Fatal(err)
	}
	if len(stations) != 2 || stations[0].Host != "" {
		t.Fatalf("invented live route: %+v", stations)
	}
	for _, bad := range []string{`{"version":2}`, `{"version":1,"stations":[{"name":"a"},{"name":"a"}]}`, inventory + ` {}`} {
		if _, err := LoadInventory(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

const linuxFixture = "HOST\nstation-nix\nTIME\n1700000000\nMEM\nMemTotal: 1000 kB\nMemAvailable: 250 kB\nSwapTotal: 200 kB\nSwapFree: 100 kB\nPSI\nsome avg10=1.25 avg60=0.50 avg300=0.00 total=200\nDISK\nFilesystem 1024-blocks Used Available Capacity Mounted on\n/dev/root 10000 7500 2500 75% /\n"

func TestLinuxSamplePreservesTimeAndIndependentUnknowns(t *testing.T) {
	now := time.Unix(1700000120, 0)
	row := ParseLinux(Station{Name: "station", Hostname: "station-nix"}, linuxFixture, now, time.Minute)
	if row.Reachability.State != "stale" || row.Memory.State != "stale" || row.Disk.State != "stale" {
		t.Fatalf("old sample refreshed: %+v", row)
	}
	if row.Memory.SampledAt.Unix() != 1700000000 {
		t.Fatal("source time overwritten")
	}
	memory := row.Memory.Value.(Memory)
	if memory.TotalBytes != 1024000 || memory.AvailableBytes != 256000 || memory.PressureSomeAvg10 == nil || *memory.PressureSomeAvg10 != 1.25 {
		t.Fatalf("wrong counters: %+v", memory)
	}
	if row.Assignments.State != "unknown" || row.Activity.State != "unknown" || row.Availability.State != "unknown" {
		t.Fatal("telemetry inferred independent state")
	}
	wrong := ParseLinux(Station{Hostname: "foreign"}, linuxFixture, now, time.Minute)
	if wrong.Reachability.State != "unknown" || wrong.Memory.Value != nil {
		t.Fatal("foreign host sample accepted")
	}
	future := ParseLinux(Station{Hostname: "station-nix"}, linuxFixture, time.Unix(1600000000, 0), time.Minute)
	if future.Reachability.State != "unknown" {
		t.Fatal("future sample accepted")
	}
}

func TestMissingPressureAndInvalidMemoryDoNotHideDisk(t *testing.T) {
	sample := strings.ReplaceAll(linuxFixture, "MemAvailable: 250 kB", "MemAvailable: 1001 kB")
	row := ParseLinux(Station{Hostname: "station-nix"}, sample, time.Unix(1700000000, 0), time.Minute)
	if row.Memory.State != "unknown" || row.Disk.State != "current" || row.Reachability.State != "current" {
		t.Fatalf("independent readings lost: %+v", row)
	}
}
