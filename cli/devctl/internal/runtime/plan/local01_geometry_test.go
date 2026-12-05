package plan

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"devkit/cli/devctl/internal/devkitpaths"
)

func local01GeometryFixture(t *testing.T) (BuildOptions, BuildOptions, []guiCodexConfigProjectionRecord) {
	t.Helper()
	old := BuildOptions{Paths: devkitpaths.Paths{Root: "/repo/devkit"}, HostRoot: "/repo/retained", Project: "dev-all", Repo: "ouroboros-ide", Index: 3, WorkspaceRoot: "/repo/retained/agent-worktrees/agent3", IsolationProfile: IsolationProfileWorkspaceEgress, EgressAllowlist: "/repo/devkit/kit/proxy/allowlist.txt"}
	fresh := old
	fresh.HostRoot = "/repo/local01"
	fresh.WorkspaceRoot = "/repo/local01/agent-worktrees/agent3"
	legacy, err := Build(old)
	if err != nil {
		t.Fatal(err)
	}
	ordinary, err := Build(fresh)
	if err != nil {
		t.Fatal(err)
	}
	oldRecord := guiConfigRecordForPlan(legacy, "shadow-throne-local-3", "product-governance", "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-old.toml", strings.Repeat("a", 64))
	oldRecord.Kind = "local-wsl-devkit-agent"
	oldRecord.SandboxHome = legacy.Agent.SandboxHome
	newRecord := guiConfigRecordForPlan(ordinary, local01ManagedAuthTargetID, "product-governance", "/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-new.toml", strings.Repeat("b", 64))
	newRecord.Kind = "local-wsl-devkit-agent"
	newRecord.SandboxHome = local01SandboxHome
	previous := guiCodexConfigProjectionManifestPath
	guiCodexConfigProjectionManifestPath = filepath.Join(t.TempDir(), "projection.json")
	t.Cleanup(func() { guiCodexConfigProjectionManifestPath = previous })
	records := []guiCodexConfigProjectionRecord{oldRecord, newRecord}
	writeGUIConfigManifest(t, guiCodexConfigProjectionManifestPath, records)
	return old, fresh, records
}

func TestLocal01DistinctSandboxUsesExactSourceForPrepareAndExec(t *testing.T) {
	old, fresh, _ := local01GeometryFixture(t)
	fresh.RequireGUIConfig = true
	for _, mode := range []string{"implicit-prepare", "explicit-exec", "managed-prepare"} {
		opts := fresh
		if mode == "explicit-exec" {
			opts.GUITargetID = local01ManagedAuthTargetID
			opts.RequireGUIConfig = false
		}
		if mode == "managed-prepare" {
			opts.Local01Agent3ManagedAuthReloadCommandSHA256 = strings.Repeat("c", 64)
		}
		p, err := Build(opts)
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if p.GUITargetConfig == nil || p.GUITargetConfig.TargetID != local01ManagedAuthTargetID || p.Agent.SandboxHome != local01SandboxHome || p.Env["HOME"] != local01SandboxHome || p.Env["CODEX_HOME"] != local01SandboxHome+"/.codex" {
			t.Fatalf("%s source/runtime geometry drift: %+v", mode, p)
		}
		bound := false
		for _, bind := range p.Binds {
			if bind.Source == p.Agent.HostHome && bind.Target == local01SandboxHome && bind.Mode == "rw" {
				bound = true
			}
		}
		if !bound {
			t.Fatal("selected host home was not bound at the distinct runtime home")
		}
		if mode == "managed-prepare" && p.Local01Agent3ManagedAuthReloadCommandSHA256 != opts.Local01Agent3ManagedAuthReloadCommandSHA256 {
			t.Fatal("managed source binding lost")
		}
		if mode != "managed-prepare" && p.Local01Agent3ManagedAuthReloadCommandSHA256 != "" {
			t.Fatal("ordinary authorized-input path became managed")
		}
	}
	old.RequireGUIConfig = true
	retained, err := Build(old)
	if err != nil {
		t.Fatal(err)
	}
	if retained.GUITargetConfig.TargetID != "shadow-throne-local-3" || retained.Agent.SandboxHome != "/workspaces/dev/.devhome-agent3" {
		t.Fatal("retained Local3 was relocated")
	}
	for _, index := range []int{1, 2} {
		opts := old
		opts.Index = index
		opts.RequireGUIConfig = false
		opts.WorkspaceRoot = filepath.Join("/repo/retained/agent-worktrees", "agent"+strconv.Itoa(index))
		p, err := Build(opts)
		if err != nil {
			t.Fatal(err)
		}
		if p.Agent.SandboxHome == local01SandboxHome || p.GUITargetConfig != nil {
			t.Fatal("ordinary role acquired Local01 geometry")
		}
	}
}

func TestLocal01DistinctSandboxRejectsOldHomeWrongRoleAndAmbiguity(t *testing.T) {
	_, fresh, records := local01GeometryFixture(t)
	fresh.RequireGUIConfig = true
	for _, which := range []string{"old-home", "wrong-kind", "duplicate-host-geometry", "explicit-old-role", "caller-selection-conflict"} {
		t.Run(which, func(t *testing.T) {
			changed := append([]guiCodexConfigProjectionRecord(nil), records...)
			opts := fresh
			switch which {
			case "old-home":
				changed[1].SandboxHome = "/workspaces/dev/.devhome-agent3"
			case "wrong-kind":
				changed[1].Kind = "local-wsl-management"
			case "duplicate-host-geometry":
				other := changed[1]
				other.TargetID = "different-target"
				changed = append(changed, other)
			case "caller-selection-conflict":
				opts.GUITargetID = local01ManagedAuthTargetID
			case "explicit-old-role":
				opts.GUITargetID = "shadow-throne-local-3"
			}
			writeGUIConfigManifest(t, guiCodexConfigProjectionManifestPath, changed)
			if _, err := Build(opts); err == nil {
				t.Fatalf("accepted %s", which)
			}
		})
	}
}
