package fleetdiag

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"devkit/cli/devctl/internal/execx"
)

func TestStationTrustDoesNotUseGitHubGitTrust(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Fatal("fixture needs supplied OpenSSH key lookup:", err)
	}
	github := filepath.Join("..", "..", "..", "..", "nix", "github-ssh-known-hosts")
	github, err = filepath.Abs(github)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(github)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	found, err := hasStationTrust(ctx, keygen, github, "192.0.2.10")
	if err != nil || found {
		t.Fatalf("GitHub-only authority claimed station trust: found=%t err=%v", found, err)
	}
	// A separate, already-enrolled test station record uses a public fixture key.
	// This is test-only data; production never creates or rewrites trust files.
	var record string
	for _, line := range strings.Split(string(before), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && !strings.HasPrefix(fields[0], "#") {
			record = "192.0.2.10 " + strings.Join(fields[1:], " ") + "\n"
			break
		}
	}
	if record == "" {
		t.Fatal("public GitHub fixture has no key record")
	}
	stationFile := filepath.Join(t.TempDir(), "enrolled stations")
	if err := os.WriteFile(stationFile, []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	found, err = hasStationTrust(ctx, keygen, stationFile, "192.0.2.10")
	if err != nil || !found {
		t.Fatalf("enrolled station record not found: %v", err)
	}
	args := strings.Join(stationSSHArguments(Station{Host: "192.0.2.10", User: "operator", Identity: "/fixture/identity"}, stationFile), "\n")
	if !strings.Contains(args, "UserKnownHostsFile="+quoteSSHValue(stationFile)) || strings.Contains(args, github) || !strings.Contains(args, "StrictHostKeyChecking=yes") || !strings.Contains(args, "UpdateHostKeys=no") {
		t.Fatalf("wrong trust binding: %s", args)
	}
	ssh, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	parsed, result := execx.CaptureManaged(ctx, execx.ManagedPolicy{TerminationGrace: time.Second}, 128<<10, ssh, append([]string{"-G"}, stationSSHArguments(Station{Host: "192.0.2.10", User: "operator", Identity: "/fixture/identity"}, stationFile)...)...)
	if result.Code != 0 || result.Err != nil {
		t.Fatalf("local ssh config parsing failed: %+v", result)
	}
	foundPath := false
	for _, line := range strings.Split(parsed, "\n") {
		if line == "userknownhostsfile "+stationFile {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("OpenSSH lost the path-with-spaces binding: %s", parsed)
	}
	for _, bad := range []string{"relative", "/trust/with%h", "/trust/${HOME}", "/trust/line\nbreak"} {
		if validTrustPath(bad) {
			t.Fatalf("expanding/invalid trust path accepted: %q", bad)
		}
	}
	after, err := os.ReadFile(github)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatal("trust lookup modified source authority")
	}
}
