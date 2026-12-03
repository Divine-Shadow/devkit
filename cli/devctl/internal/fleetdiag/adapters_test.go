package fleetdiag

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"devkit/cli/devctl/internal/fleetmode"
)

func TestExplicitHostKeyAliasUsesSameEnrolledLookupAndSSHBinding(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Fatal(err)
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	github, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "nix", "github-ssh-known-hosts"))
	if err != nil {
		t.Fatal(err)
	}
	var key string
	for _, line := range strings.Split(string(github), "\n") {
		f := strings.Fields(line)
		if len(f) >= 3 && !strings.HasPrefix(f[0], "#") {
			key = strings.Join(f[1:], " ")
			break
		}
	}
	if key == "" {
		t.Fatal("public key fixture unavailable")
	}
	known := filepath.Join(t.TempDir(), "enrolled hosts")
	if err := os.WriteFile(known, []byte("glados "+key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	found, err := hasStationTrust(ctx, keygen, known, "192.0.2.10")
	if err != nil || found {
		t.Fatalf("invented IP enrollment: %t %v", found, err)
	}
	found, err = hasStationTrust(ctx, keygen, known, "glados")
	if err != nil || !found {
		t.Fatalf("enrolled alias not found: %v", err)
	}
	s := Station{Name: "glados", Host: "192.0.2.10", User: "operator", Hostname: "glados", Identity: "/fixture/key", Alias: "worker-unrelated", HostKeyAlias: "glados"}
	output, code, outcome := runConfiguredProbe(ctx, ssh, append([]string{"-G"}, stationSSHArguments(s, known)...)...)
	if code != 0 || outcome != "verified_exit" || !strings.Contains(output, "hostkeyalias glados\n") || !strings.Contains(output, "hostname 192.0.2.10\n") {
		t.Fatalf("endpoint/alias not independently bound: %d %s %s", code, outcome, output)
	}
	for _, bad := range []string{"-other", "bad name", "bad%h", "bad\nname"} {
		if validHostKeyAlias(bad) {
			t.Fatalf("invalid alias accepted: %q", bad)
		}
	}
	parsed, err := LoadInventory(strings.NewReader(`{"version":1,"stations":[{"name":"node","worker_alias":"not-trust","host_key_alias":"glados"}],"controllers":{"controller":{"host_key_alias":"controller-pin"}}}`))
	if err != nil || parsed[0].HostKeyAlias != "controller-pin" || parsed[1].HostKeyAlias != "glados" {
		t.Fatalf("inventory alias lost: %+v %v", parsed, err)
	}
}

func statusFixtureStation() fleetmode.Station {
	return fleetmode.Station{Name: "Talos", Host: "192.0.2.20", User: "codexssh", Port: 22, ExpectedHostname: "WINDOWS-TALOS", IdentityFile: "/fixture/key", KnownHostsFile: "/fixture/known hosts"}
}

func TestStatusBindingsRequireExplicitUniqueMaintainedNames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stations.json")
	cfg := fleetmode.Config{SchemaVersion: 1}
	for i, name := range []string{"Derp", "Talos", "Lich", "Queen"} {
		s := statusFixtureStation()
		s.Name, s.Host, s.ExpectedHostname = name, "192.0.2."+string(rune('1'+i)), "WINDOWS-"+name
		cfg.Stations = append(cfg.Stations, s)
	}
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	inventory := []Station{{Name: "drtalos"}, {Name: "second"}}
	bindings, err := loadStatusBindings(path, map[string]string{"drtalos": "Talos"}, inventory)
	if err != nil || bindings["drtalos"].Name != "Talos" || len(bindings) != 1 {
		t.Fatalf("explicit binding lost: %+v %v", bindings, err)
	}
	bindings, err = loadStatusBindings(path, nil, inventory)
	if err != nil || len(bindings) != 0 {
		t.Fatal("inferred a producer mapping")
	}
	for _, mapping := range []map[string]string{{"missing": "Talos"}, {"drtalos": "unknown"}, {"drtalos": "Talos", "second": "talos"}} {
		if _, err = loadStatusBindings(path, mapping, inventory); err == nil {
			t.Fatalf("invalid binding accepted: %+v", mapping)
		}
	}
	if _, err = loadStatusBindings("", map[string]string{"drtalos": "Talos"}, inventory); err == nil {
		t.Fatal("mapping without producer config accepted")
	}
}

func TestMaintainedStatusDistinguishesOffPresenceAndUnconfirmed(t *testing.T) {
	s := statusFixtureStation()
	now := time.Unix(1700000000, 0)
	present := parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"vr","wslOff":false}`, 0, s, now)
	if present.host.State != "current" || present.host.Value != "responding" || present.wsl.State != "current" || present.wsl.Value != "present" {
		t.Fatalf("wrong fresh status: %+v", present)
	}
	off := parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","wslOff":true}`, 0, s, now)
	if off.wsl.Value != "off" {
		t.Fatalf("off proof lost: %+v", off)
	}
	partial := parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","wslOff":false,"error":"private diagnostic"}`, 1, s, now)
	if partial.host.Value != "responding" || partial.wsl.State != "unknown" {
		t.Fatalf("domain error invented WSL state or erased host: %+v", partial)
	}
	wire, _ := json.Marshal([]Reading{partial.host, partial.wsl})
	if strings.Contains(string(wire), "private diagnostic") {
		t.Fatal("raw producer error exposed")
	}
	for _, bad := range []string{`{"name":"Talos","hostname":"WINDOWS-TALOS"}`, `{"name":"Talos","hostname":"foreign","wslOff":false}`, `{"name":"other","hostname":"WINDOWS-TALOS","wslOff":false}`, `{"name":"Talos","hostname":"WINDOWS-TALOS","wslOff":false,"error":"failure"}`} {
		got := parseWindowsStatus(bad, 0, s, now)
		if got.host.State != "unknown" || got.wsl.State != "unknown" {
			t.Fatalf("unverified status accepted: %s", bad)
		}
	}
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, code, outcome := runConfiguredProbe(ctx, shell, "-c", `printf '%s' '{"name":"Talos","hostname":"WINDOWS-TALOS","wslOff":false,"error":"domain failure"}'; exit 1`)
	if code != 1 || outcome != "probe_failed" || parseWindowsStatus(output, code, s, now).host.State != "current" {
		t.Fatal("valid exit1 domain result discarded")
	}
}

func TestWindowsStatusIsReadOnlyAndIndependentOfFailedLinuxRoute(t *testing.T) {
	s := statusFixtureStation()
	args, err := windowsStatusArguments(s)
	if err != nil {
		t.Fatal(err)
	}
	command := args[len(args)-1]
	if !strings.Contains(command, " agent status ") || strings.Contains(command, " agent vr ") {
		t.Fatalf("unexpected remote verb: %s", command)
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	parsed, code, outcome := runConfiguredProbe(ctx, ssh, append([]string{"-G"}, args...)...)
	if code != 0 || outcome != "verified_exit" || !strings.Contains(parsed, "userknownhostsfile /fixture/known hosts\n") {
		t.Fatal("Windows trust path not safely bound")
	}
	linux := func(context.Context, Station) Row {
		return failedSSHProbe(emptyRow("drtalos"), "192.0.2.30", time.Now(), "timeout")
	}
	read := func(context.Context, fleetmode.Station) statusObservation {
		return parseWindowsStatus(`{"name":"Talos","hostname":"WINDOWS-TALOS","mode":"compute","restartInhibited":false,"wslOff":false}`, 0, s, time.Now())
	}
	row := withWindowsStatus(linux, map[string]fleetmode.Station{"drtalos": s}, read)(ctx, Station{Name: "drtalos"})
	if row.ConfiguredSSH.Outcome != "timeout" || row.HostObservation.Value != "responding" || row.WSLObservation.Value != "present" || row.Availability.State != "unknown" {
		t.Fatalf("observations conflated: %+v", row)
	}
}

func TestSlowWindowsStatusDoesNotBlockOtherStations(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	frames := make(chan View, 4)
	done := make(chan error, 1)
	linux := func(_ context.Context, s Station) Row {
		row := emptyRow(s.Name)
		row.ConfiguredSSH.State = "current"
		return row
	}
	read := func(ctx context.Context, s fleetmode.Station) statusObservation {
		<-ctx.Done()
		return unknownStatus("deadline", s)
	}
	fetch := withWindowsStatus(linux, map[string]fleetmode.Station{"slow": statusFixtureStation()}, read)
	go func() {
		done <- Collect(ctx, []Station{{Name: "slow"}, {Name: "fast"}}, fetch, time.Now, func(v View) error { frames <- v; return nil })
	}()
	<-frames
	select {
	case frame := <-frames:
		if frame.Complete || frame.Stations[1].ConfiguredSSH.State != "current" {
			t.Fatal("fast station lost")
		}
	case <-time.After(time.Second):
		t.Fatal("slow Windows blocked another station")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("status collection did not settle")
	}
}
