package fleetdiag

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

func TestVRAndOffSuppressEveryGuestReader(t *testing.T) {
	station := statusFixtureStation()
	for _, status := range []string{
		`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"vr","modeRecorded":true,"restartInhibited":false,"wslOff":false}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","restartInhibited":false,"wslOff":true}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","restartInhibited":true,"wslOff":false}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","wslOff":false}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","modeRecorded":true,"restartInhibited":false,"wslOff":false}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"vr","modeRecorded":false,"restartInhibited":false,"wslOff":false}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"unsupported","modeRecorded":false,"restartInhibited":false,"wslOff":false}`,
		`{"name":"Talos","hostname":"WINDOWS-TALOS","restartInhibited":false,"wslOff":false}`,
		`{"name":"wrong","hostname":"WINDOWS-TALOS","wslOff":false}`,
	} {
		var reads, guest atomic.Int32
		guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
			reads.Add(1)
			return parseWindowsStatus(status, 0, station, time.Now())
		}, "", nil)
		ctx := context.Background()
		row := guard.collector(func(context.Context, Station) Row { guest.Add(1); return emptyRow("drtalos") })(ctx, Station{Name: "drtalos"})
		pin := currentWorkerBinding{WorkerIdentity: WorkerIdentity{Station: "drtalos"}}
		workerErr := observeCurrentWorkersWithPolicy(ctx, []currentWorkerBinding{pin}, time.Second, func(context.Context, currentWorkerBinding) (CurrentWorker, error) {
			guest.Add(1)
			return CurrentWorker{}, nil
		}, guard.beforeRead, func(workerUpdate) error { t.Error("policy skip wrote shared evidence"); return nil })
		if guest.Load() != 0 || reads.Load() != 1 || workerErr != nil || row.ConfiguredSSH.Outcome != "not_probed" {
			t.Fatalf("guest read escaped Windows policy: %+v reads%d guest%d", row, reads.Load(), guest.Load())
		}
	}
}

func TestOneWindowsReadSettlesBeforeConcurrentCollectors(t *testing.T) {
	station := statusFixtureStation()
	started, release := make(chan struct{}), make(chan struct{})
	var reads, guest atomic.Int32
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		reads.Add(1)
		close(started)
		<-release
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","restartInhibited":false,"wslOff":false}`, 0, station, time.Now())
	}, "", nil)
	var group sync.WaitGroup
	for i := 0; i < 3; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if guard.allowed(context.Background(), "drtalos") == nil {
				guest.Add(1)
			}
		}()
	}
	<-started
	view := guard.mask(View{Stations: []Row{{Name: "drtalos", Activity: Reading{State: "current"}}}})
	if guest.Load() != 0 || guard.nativeAllowed("drtalos") || view.Stations[0].Activity.State != "current" {
		t.Fatal("policy erased an independent App reading or admitted an unchecked guest")
	}
	close(release)
	group.Wait()
	if reads.Load() != 1 || guest.Load() != 3 {
		t.Fatal("shared Windows read was not reused")
	}
}

func TestOwnerExclusionNeverInvokesWindowsOrLinux(t *testing.T) {
	guard := newModeGuard(nil, func(context.Context, fleetmode.Station) statusObservation {
		t.Fatal("unexpected Windows read")
		return statusObservation{}
	}, "", map[string]string{"darksteel": "replacement owned elsewhere"})
	row := guard.collector(func(context.Context, Station) Row { t.Fatal("unexpected Linux read"); return Row{} })(context.Background(), Station{Name: "darksteel"})
	if row.ConfiguredSSH.State != "suppressed" || row.CollectionPolicy.Value != "suppressed" {
		t.Fatal("owner exclusion not reported")
	}
}

func TestDurableControllerVRIntentOverridesPresentWSL(t *testing.T) {
	station := statusFixtureStation()
	path := filepath.Join(t.TempDir(), "mode.json")
	if err := os.WriteFile(path, []byte(`{"mode":"vr","stations":["Talos"],"recordedUtc":"2020-01-01T00:00:00Z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","restartInhibited":false,"wslOff":false}`, 0, station, time.Now())
	}, path, nil)
	guard.readFile = func(ctx context.Context, path string) ([]byte, error) {
		return readRegularBytesCommand(ctx, publicationTestCommand(path, "", ""))
	}
	row := guard.collector(func(context.Context, Station) Row { t.Fatal("VR intent allowed a Linux read"); return Row{} })(context.Background(), Station{Name: "drtalos"})
	if row.ModeIntent.Value != "vr" || row.ModeIntent.SampledAt == nil || row.ModeIntent.SampledAt.Year() != 2020 || row.WSLObservation.Value != "present" || row.ConfiguredSSH.Outcome != "not_probed" {
		t.Fatalf("intent and observation conflated: %+v", row)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	guard = newModeGuard(map[string]fleetmode.Station{"drtalos": station}, guard.read, path, nil)
	guard.readFile = func(ctx context.Context, path string) ([]byte, error) {
		return readRegularBytesCommand(ctx, publicationTestCommand(path, "", ""))
	}
	if guard.check(context.Background(), "drtalos").allowed {
		t.Fatal("unreadable configured controller intent allowed guest read")
	}
}

func TestWaitingModeGuardCancellationDoesNotRepeatProbe(t *testing.T) {
	station := statusFixtureStation()
	started, release := make(chan struct{}), make(chan struct{})
	guard := newModeGuard(map[string]fleetmode.Station{"drtalos": station}, func(context.Context, fleetmode.Station) statusObservation {
		close(started)
		<-release
		return unknownStatus("unconfirmed", station)
	}, "", nil)
	done := make(chan struct{})
	go func() { defer close(done); guard.check(context.Background(), "drtalos") }()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if guard.check(ctx, "drtalos").allowed {
		t.Fatal("cancelled wait allowed collection")
	}
	close(release)
	<-done
}
