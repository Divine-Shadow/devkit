package nativecmd

import (
	"reflect"
	"testing"

	"devkit/cli/devctl/internal/cmdregistry"
	"devkit/cli/devctl/internal/config"
	"devkit/cli/devctl/internal/devkitpaths"
	runtimebroker "devkit/cli/devctl/internal/runtime/broker"
)

func TestBrokerNamespaceSelectionDoesNotMoveNativeGeometry(t *testing.T) {
	ctx := &cmdregistry.Context{Project: "dev-all", Paths: devkitpaths.Paths{Root: "/nix/store/fixture-devkit/kit"}}
	cfg := config.OverlayConfig{
		Broker: config.Broker{Socket: ".devkit/native-broker/broker.sock", SocketNamespace: &config.BrokerSocketNamespace{HostRoot: "/srv/station/roles/local01", SandboxRoot: "/workspaces/dev/roles/local01"}},
		Native: config.Native{HostRoot: "/srv/station/roles/local01", WorktreeRoot: "agent-worktrees", StateRoot: ".devkit/native-agents"},
	}
	selected := lifecycleBrokerConfig(ctx, cfg, lifecycleArgs{})
	if _, err := runtimebroker.SelectConfig(selected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(selected.SocketBindAliases, []string{"/workspaces/dev/roles/local01/.devkit/native-broker/broker.sock"}) {
		t.Fatalf("aliases=%v", selected.SocketBindAliases)
	}
	opts := lifecyclePlanOptions(ctx, cfg, lifecycleArgs{}, "ouroboros-ide", selected)
	if opts.HostRoot != "/srv/station/roles/local01" || opts.WorktreeRoot != "/srv/station/roles/local01/agent-worktrees" || opts.StateRoot != "/srv/station/roles/local01/.devkit/native-agents" {
		t.Fatalf("agent geometry moved: %#v", opts)
	}
	// Ordinary exec and prepare use this same overlay-to-broker construction.
	if got := nativePlanBrokerConfig(ctx, cfg, opts); !reflect.DeepEqual(got, selected) {
		t.Fatalf("exec and lifecycle policies differ: %#v vs %#v", got, selected)
	}
	cfg.Broker.SocketNamespace = nil
	legacy := lifecycleBrokerConfig(ctx, cfg, lifecycleArgs{})
	legacyOpts := lifecyclePlanOptions(ctx, cfg, lifecycleArgs{}, "ouroboros-ide", legacy)
	if !reflect.DeepEqual(opts, legacyOpts) {
		t.Fatal("namespace selection changed native plan options")
	}
	if !reflect.DeepEqual(legacy.SocketBindAliases, []string{"/workspaces/dev/local01/.devkit/native-broker/broker.sock"}) {
		t.Fatalf("legacy derivation changed: %v", legacy.SocketBindAliases)
	}
}
