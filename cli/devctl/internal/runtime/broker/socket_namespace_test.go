package broker

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func namespacePolicyFixture() Config {
	return Config{
		DevkitRoot:      "/srv/station/roles/local01",
		StateRoot:       "/srv/station/roles/local01/.devkit/native-broker",
		Socket:          "/srv/station/roles/local01/.devkit/native-broker/broker.sock",
		SocketNamespace: &SocketNamespace{HostRoot: "/srv/station/roles/local01", SandboxRoot: "/workspaces/dev/roles/local01"},
		Binary:          "/nix/store/fixture-broker/bin/postgres-broker",
		Upstream:        "unix:///var/run/docker.sock",
		AllowedImages:   []string{"postgres:latest", "testcontainers/ryuk:0.7.0"},
		AllowPulls:      true,
		LogLevel:        "info",
	}
}

func namespacePolicyState(c Config) *State {
	return &State{Socket: c.Socket, Binary: c.Binary, Upstream: c.Upstream,
		AllowedImages:     append([]string{}, c.AllowedImages...),
		SocketBindAliases: append([]string{}, c.SocketBindAliases...),
		AllowPulls:        c.AllowPulls, LogLevel: c.LogLevel}
}

func TestSocketNamespaceMatchesRetainedPolicyWithoutMovingHostRoot(t *testing.T) {
	requested := namespacePolicyFixture()
	selected, err := SelectConfig(requested)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/workspaces/dev/roles/local01/.devkit/native-broker/broker.sock"}
	if !reflect.DeepEqual(selected.SocketBindAliases, want) {
		t.Fatalf("aliases=%v want=%v", selected.SocketBindAliases, want)
	}
	if selected.DevkitRoot != requested.DevkitRoot || selected.Socket != requested.Socket || selected.StateRoot != "/srv/station/roles/local01/.devkit/native-broker" {
		t.Fatalf("broker host geometry moved: %#v", selected)
	}
	if again := Normalize(selected); !reflect.DeepEqual(again, selected) {
		t.Fatalf("normalization changed selected policy: %#v", again)
	}
	state := namespacePolicyState(selected)
	if reason := stateBinding(selected, state); reason != "" {
		t.Fatal(reason)
	}
	legacy := requested
	legacy.SocketNamespace = nil
	legacy = Normalize(legacy)
	if reason := stateBinding(legacy, state); reason == "" {
		t.Fatal("different legacy namespace matched retained policy")
	}
	if !reflect.DeepEqual(legacy.SocketBindAliases, []string{"/workspaces/dev/local01/.devkit/native-broker/broker.sock"}) {
		t.Fatalf("legacy aliases changed: %v", legacy.SocketBindAliases)
	}
	if !strings.Contains(strings.Join(Env(selected), "\n"), "BROKER_SOCKET_BIND_ALIASES="+want[0]) {
		t.Fatal("exact selected alias not passed to broker")
	}
}

func TestSocketNamespaceRetainsCompleteStatePolicyGuard(t *testing.T) {
	selected := Normalize(namespacePolicyFixture())
	for _, tc := range []struct {
		name   string
		change func(*State)
	}{
		{"missing-alias", func(s *State) { s.SocketBindAliases = nil }},
		{"extra-alias", func(s *State) { s.SocketBindAliases = append(s.SocketBindAliases, "/workspaces/dev/foreign.sock") }},
		{"binary", func(s *State) { s.Binary = "/nix/store/other/bin/postgres-broker" }},
		{"socket", func(s *State) { s.Socket = "/foreign/broker.sock" }},
		{"upstream", func(s *State) { s.Upstream = "unix:///foreign/docker.sock" }},
		{"images", func(s *State) { s.AllowedImages = []string{"postgres:latest"} }},
		{"pulls", func(s *State) { s.AllowPulls = false }},
		{"logging", func(s *State) { s.LogLevel = "debug" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := namespacePolicyState(selected)
			tc.change(state)
			if reason := stateBinding(selected, state); reason != "broker state differs from source-selected configuration" {
				t.Fatalf("policy mismatch not refused: %q", reason)
			}
		})
	}
}

func TestSocketNamespaceRejectsInvalidGeometryBeforeBrokerLifecycle(t *testing.T) {
	for _, tc := range []struct{ name, root, socket string }{
		{"relative-root", "srv/station", ""},
		{"missing-host-root", "", ""},
		{"unclean-root", "/srv/station/../station", ""},
		{"trailing-slash", "/srv/station/", ""},
		{"whitespace", " /srv/station", ""},
		{"outside", "/srv/station2", ""},
		{"equal", "/srv/station", "/srv/station"},
		{"relative-socket", "/srv/station", "roles/local01/broker.sock"},
		{"comma", "/srv/station", "/srv/station/roles/alias,foreign.sock"},
		{"newline", "/srv/station", "/srv/station/roles/alias\nforeign.sock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := namespacePolicyFixture()
			c.SocketNamespace.HostRoot = tc.root
			if tc.socket != "" {
				c.Socket = tc.socket
			}
			if _, err := SelectConfig(c); err == nil {
				t.Fatal("invalid namespace accepted")
			}
			// These paths are synthetic: refusal must precede any state lock, binary
			// lookup, process or socket effect, including dry-run lifecycle entry.
			if _, err := Start(context.Background(), c, true); err == nil || !strings.Contains(err.Error(), "socket_namespace") && !strings.Contains(err.Error(), "namespace paths") {
				t.Fatalf("start did not refuse namespace: %v", err)
			}
			if _, err := Stop(c, true); err == nil {
				t.Fatal("stop accepted invalid namespace")
			}
			if _, err := Inspect(c); err == nil {
				t.Fatal("inspection accepted invalid namespace")
			}
		})
	}
}

func TestSocketNamespaceStillRequiresExactStationOwnerPolicy(t *testing.T) {
	c := namespacePolicyFixture()
	normalized := Normalize(c)
	owner := StationOwner{SchemaVersion: "devkit-native-broker-owner/v1", Service: StationOwnerService,
		Systemctl: "/nix/store/fixture-systemd/bin/systemctl", SystemdRun: "/nix/store/fixture-systemd/bin/systemd-run",
		ObservationExecutable: "/nix/store/fixture-observer/bin/station-broker-observe",
		HostRoot:              "/srv/station/owner", StateRoot: normalized.StateRoot, Socket: normalized.Socket, Binary: normalized.Binary,
		Upstream: normalized.Upstream, AllowedImages: normalized.AllowedImages, SocketAliases: normalized.SocketBindAliases,
		AllowPulls: true, LogLevel: "info"}
	selected, err := bindStationOwner(c, owner)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Owner == nil || !reflect.DeepEqual(Normalize(selected).SocketBindAliases, normalized.SocketBindAliases) {
		t.Fatalf("owner projection changed aliases: %#v", selected)
	}
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"different-namespace", func(c *Config) { c.SocketNamespace.SandboxRoot = "/workspaces/dev/other" }},
		{"absent-selection", func(c *Config) { c.SocketNamespace = nil }},
		{"extra-alias", func(c *Config) { c.SocketBindAliases = []string{"/foreign/broker.sock"} }},
		{"invalid-root", func(c *Config) { c.SocketNamespace.HostRoot = "relative" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := c
			namespace := *c.SocketNamespace
			candidate.SocketNamespace = &namespace
			tc.change(&candidate)
			if _, err := bindStationOwner(candidate, owner); err == nil {
				t.Fatal("owner accepted different namespace policy")
			}
		})
	}
}

func TestSocketNamespaceRejectsInvalidSandboxRoot(t *testing.T) {
	for _, root := range []string{"", "relative", "/workspaces/dev/../other", "/workspaces/developer", "/other", "/workspaces/dev/alias,other"} {
		t.Run(root, func(t *testing.T) {
			c := namespacePolicyFixture()
			c.SocketNamespace.SandboxRoot = root
			if _, err := SelectConfig(c); err == nil {
				t.Fatal("invalid sandbox namespace accepted")
			}
		})
	}
}
