package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func publicationTestCommand(path, ready, release string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestPublicationReadHelperProcess$", "--", path)
	cmd.Env = append(os.Environ(), "FLEET_TEST_PUBLICATION_HELPER=1", "FLEET_TEST_PUBLICATION_READY="+ready, "FLEET_TEST_PUBLICATION_RELEASE="+release)
	return cmd
}
func TestPublicationReadHelperProcess(t *testing.T) {
	if os.Getenv("FLEET_TEST_PUBLICATION_HELPER") != "1" {
		return
	}
	if ready := os.Getenv("FLEET_TEST_PUBLICATION_READY"); ready != "" {
		if os.WriteFile(ready, []byte("ready"), 0600) != nil {
			os.Exit(2)
		}
	}
	if release := os.Getenv("FLEET_TEST_PUBLICATION_RELEASE"); release != "" {
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(release); err == nil {
				break
			}
			if time.Now().After(deadline) {
				os.Exit(2)
			}
			time.Sleep(time.Millisecond)
		}
	}
	var code int
	if os.Getenv("FLEET_TEST_NATIVE_PUBLISH") == "1" {
		last := len(os.Args)
		_, code = NativeBindingPublishMain([]string{nativeBindingPublishArgument, os.Args[last-3], os.Args[last-2], os.Args[last-1]}, os.Stdin, os.Stdout)
	} else if os.Getenv("FLEET_TEST_PUBLICATION_UPDATE") == "1" {
		_, code = PublicationUpdateMain([]string{publicationUpdateArgument, os.Args[len(os.Args)-1]}, os.Stdin, os.Stdout)
		if signal := os.Getenv("FLEET_TEST_AFTER_REPLACE"); signal != "" && code == 0 {
			_ = os.WriteFile(signal, []byte("replaced"), 0600)
			time.Sleep(10 * time.Second)
		}
	} else {
		_, code = PublicationReadMain([]string{publicationReadArgument, os.Args[len(os.Args)-1]}, os.Stdout)
	}
	os.Exit(code)
}

func currentPublicationFixturePath(t *testing.T) string {
	t.Helper()
	v := publicationFixture(t)
	stamp := time.Now().UTC().Format(time.RFC3339Nano)
	v["generatedAt"] = stamp
	for _, field := range []string{"currentWorkers", "placements", "activities", "availability"} {
		fixtureEntry(v, field)["observedAt"] = stamp
	}
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "projection.json")
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
func TestPublicationReaderChecksOpenedRegularFile(t *testing.T) {
	path := currentPublicationFixturePath(t)
	p, err := readPublicationCommand(context.Background(), publicationTestCommand(path, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	if row := p.apply(emptyRow("fixture-node"), time.Now(), time.Minute); row.Assignments.State != "current" || row.Activity.State != "current" {
		t.Fatal("actual self-helper lost regular-file projection")
	}
}

func TestPublicationUpdateArrivesWhileTelemetryIsBlocked(t *testing.T) {
	path := currentPublicationFixturePath(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	source := &publicationSource{staleAfter: time.Minute, read: func(ctx context.Context) (*publication, error) {
		return readPublicationCommand(ctx, publicationTestCommand(path, "", ""))
	}}
	frames := make(chan View, 4)
	done := make(chan error, 1)
	fetch := func(ctx context.Context, s Station) Row { <-ctx.Done(); return emptyRow(s.Name) }
	go func() {
		done <- collect(ctx, []Station{{Name: "fixture-node"}}, fetch, time.Now, func(v View) error { frames <- v; return nil }, source)
	}()
	select {
	case initial := <-frames:
		if initial.Complete || initial.Stations[0].Assignments.State != "unknown" {
			t.Fatal("initial frame waited for publication")
		}
	case <-time.After(time.Second):
		t.Fatal("initial frame blocked")
	}
	select {
	case update := <-frames:
		row := update.Stations[0]
		if update.Complete || row.Assignments.State != "current" || row.Activity.State != "current" || row.Memory.State != "unknown" {
			t.Fatal("actual publication update waited for telemetry")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publication source did not update blocked telemetry view")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("actual publication collection did not settle")
	}
}

func TestReplacingPublicationWithFIFOAllowsTelemetryAndCancellation(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux FIFO replacement regression")
	}
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "projection.json")
	ready := filepath.Join(dir, "ready")
	release := filepath.Join(dir, "release")
	if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	command := publicationTestCommand(path, ready, release)
	source := &publicationSource{staleAfter: time.Minute, read: func(ctx context.Context) (*publication, error) { return readPublicationCommand(ctx, command) }}
	frames := make(chan View, 8)
	done := make(chan error, 1)
	fetch := func(_ context.Context, s Station) Row {
		row := emptyRow(s.Name)
		row.Memory.State = "current"
		return row
	}
	go func() {
		done <- collect(ctx, []Station{{Name: "fixture-node"}}, fetch, time.Now, func(v View) error { frames <- v; return nil }, source)
	}()
	select {
	case v := <-frames:
		if v.Complete {
			t.Fatal("unfinished source reported complete")
		}
	case <-time.After(time.Second):
		t.Fatal("file read blocked initial view")
	}
	select {
	case v := <-frames:
		if v.Stations[0].Memory.State != "current" || v.Complete {
			t.Fatal("publication blocked independent telemetry")
		}
	case <-time.After(time.Second):
		t.Fatal("file read blocked telemetry")
	}
	deadline := time.Now().Add(time.Second)
	for {
		if _, err = os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("self-helper did not start")
		}
		time.Sleep(time.Millisecond)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command(mkfifo, path).CombinedOutput(); err != nil {
		t.Fatalf("FIFO fixture: %s %v", output, err)
	}
	if err = os.WriteFile(release, []byte("open replaced FIFO"), 0600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked publication read did not settle")
	}
	if command.ProcessState == nil || time.Since(start) > 2*time.Second {
		t.Fatal("publication helper was not waited after cancellation")
	}
	var final View
	for len(frames) > 0 {
		final = <-frames
	}
	if !final.Complete || final.Stations[0].Memory.State != "current" || final.Stations[0].Assignments.State != "unknown" {
		t.Fatal("cancellation erased telemetry or fabricated projection")
	}
}

func TestPublicationCleanupFailureDoesNotClaimSettledCycle(t *testing.T) {
	var final View
	source := &publicationSource{staleAfter: time.Minute, read: func(context.Context) (*publication, error) { return nil, errPublicationCleanup }}
	fetch := func(_ context.Context, s Station) Row {
		row := emptyRow(s.Name)
		row.Memory.State = "current"
		return row
	}
	err := collect(context.Background(), []Station{{Name: "fixture-node"}}, fetch, time.Now, func(v View) error { final = v; return nil }, source)
	if !errors.Is(err, errPublicationCleanup) || final.Complete || final.Stations[0].Memory.State != "current" {
		t.Fatal("cleanup failure was hidden or erased independent telemetry")
	}
}
