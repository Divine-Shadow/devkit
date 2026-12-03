package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestLiveHostAndRunningWSLSurviveFailedConfiguredProbe(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, outcome := runSSHProbe(ctx, shell, "-c", "printf 'ssh: connect: No route to host\\n' >&2; exit 255")
	if outcome != "no_route" {
		t.Fatalf("route failure not classified: %s", outcome)
	}
	sampled := time.Unix(1700000000, 0).UTC()
	row := emptyRow("live-host")
	row.HostObservation = Reading{State: "current", Source: "maintained host-reader fixture", SampledAt: &sampled, Value: "responding"}
	row.WSLObservation = Reading{State: "current", Source: "maintained WSL-reader fixture", SampledAt: &sampled, Value: "running"}
	row = failedSSHProbe(row, "192.0.2.10", sampled.Add(time.Second), outcome)
	if row.HostObservation.Value != "responding" || row.WSLObservation.Value != "running" || row.HostObservation.SampledAt != &sampled {
		t.Fatalf("route failure erased independent observations: %+v", row)
	}
	if row.ConfiguredSSH.State != "failed" || row.ConfiguredSSH.Outcome != "no_route" || row.ConfiguredSSH.Endpoint != "192.0.2.10" || row.ConfiguredSSH.ObservedAt == nil {
		t.Fatalf("lost route outcome/provenance: %+v", row.ConfiguredSSH)
	}
	if row.Reachability.State != "unreachable" {
		t.Fatal("legacy configured-SSH JSON state changed")
	}
	var output bytes.Buffer
	if err := renderTerminal(&output, View{Stations: []Row{row}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"host=current", "WSL=current", "configured SSH=failed@", "/no_route", "does not mean host or WSL is off"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("missing %q in %s", want, output.String())
		}
	}
	if strings.Contains(output.String(), "reach=") {
		t.Fatal("terminal still presents ambiguous generic reachability")
	}
	encoded, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	var legacy struct {
		Reachability Reading `json:"reachability"`
		Memory       Reading `json:"memory"`
	}
	if err := json.Unmarshal(encoded, &legacy); err != nil || legacy.Reachability.State != "unreachable" || legacy.Memory.State != "unknown" {
		t.Fatalf("legacy JSON consumer broken: %s, %v", encoded, err)
	}
}

func TestSSHDiagnosticClassificationNeverBecomesHostObservation(t *testing.T) {
	cases := map[string]string{
		"ssh: connect: No route to host":                   "no_route",
		"ssh: connect: Network is unreachable":             "no_route",
		"ssh: connect: Connection timed out":               "timeout",
		"ssh: connect: Connection refused":                 "connection_refused",
		"Host key verification failed.":                    "host_key_failed",
		"WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!": "host_key_failed",
		"Permission denied (publickey).":                   "authentication_failed",
		"arbitrary private diagnostic":                     "probe_failed",
	}
	for diagnostic, want := range cases {
		got := classifySSHFailure(diagnostic)
		if got != want {
			t.Fatalf("%q => %s want %s", diagnostic, got, want)
		}
		row := failedSSHProbe(emptyRow("station"), "192.0.2.10", time.Now(), got)
		if row.HostObservation.State != "unknown" || row.WSLObservation.State != "unknown" || row.Availability.State != "unknown" {
			t.Fatalf("invented host/WSL/availability: %+v", row)
		}
		encoded, _ := json.Marshal(row)
		if strings.Contains(string(encoded), diagnostic) {
			t.Fatal("raw SSH diagnostic leaked into public view")
		}
	}
}

func TestProbeDeadlineAndOutputLimitsRemainBounded(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, outcome := runSSHProbe(ctx, shell, "-c", "sleep 10")
	if outcome != "timeout" {
		t.Fatalf("deadline reported as %s", outcome)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	_, outcome = runSSHProbe(ctx2, shell, "-c", "while :; do printf '01234567890123456789012345678901234567890123456789012345678901234567890123456789' >&2; done")
	if outcome != "output_limit" {
		t.Fatalf("unbounded stderr reported as %s", outcome)
	}
	_, outcome = runSSHProbe(ctx2, shell, "-c", "printf 'Permission denied while reading remote data\\n' >&2; exit 1")
	if outcome != "probe_failed" {
		t.Fatalf("remote command diagnostic became SSH authentication evidence: %s", outcome)
	}
}

func TestVerifiedLinuxSampleDoesNotInferHostOrWSLState(t *testing.T) {
	row := ParseLinux(Station{Name: "station", Host: "192.0.2.10", Hostname: "station-nix"}, linuxFixture, time.Unix(1700000000, 0), time.Minute)
	if row.ConfiguredSSH.State != "current" || row.ConfiguredSSH.Outcome != "verified_sample" || row.ConfiguredSSH.SampledAt.Unix() != 1700000000 {
		t.Fatalf("verified sample lost: %+v", row.ConfiguredSSH)
	}
	if row.HostObservation.State != "unknown" || row.WSLObservation.State != "unknown" {
		t.Fatal("Linux telemetry invented physical host or WSL state")
	}
}
