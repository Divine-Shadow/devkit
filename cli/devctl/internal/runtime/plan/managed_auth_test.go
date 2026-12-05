package plan

import (
	"devkit/cli/devctl/internal/devkitpaths"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedAuthProjectionIsOnlyExactFreshLocal01(t *testing.T) {
	p, err := Build(BuildOptions{Paths: devkitpaths.Paths{Root: "/repo/devkit"}, Project: "dev-all", Repo: "ouroboros-ide", Index: 3})
	if err != nil {
		t.Fatal(err)
	}
	p.GUITargetConfig = &GUITargetConfigProjection{TargetID: "dk4-local01-agent3-product", Kind: "local-wsl-devkit-agent"}
	p.Local01Agent3ManagedAuthReloadCommandSHA256 = strings.Repeat("b", 64)
	if err := validateManagedAuthPreparationSource(p); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{"role1", "kind", "digest"} {
		t.Run(wrong, func(t *testing.T) {
			copy := p
			projection := *p.GUITargetConfig
			copy.GUITargetConfig = &projection
			switch wrong {
			case "role1":
				copy.GUITargetConfig.TargetID = "shadow-throne-local-1"
			case "kind":
				copy.GUITargetConfig.Kind = "local-wsl-management"
			case "digest":
				copy.Local01Agent3ManagedAuthReloadCommandSHA256 = "unqualified"
			}
			if err := validateManagedAuthPreparationSource(copy); err == nil {
				t.Fatal("unsupported managed source projection admitted")
			}
		})
	}
}
func TestManagedAuthSourceSelectionDoesNotChangeOtherIndices(t *testing.T) {
	for _, index := range []int{1, 2} {
		p, err := Build(BuildOptions{Paths: devkitpaths.Paths{Root: "/repo/devkit"}, Project: "dev-all", Repo: "ouroboros-ide", Index: index, Local01Agent3ManagedAuthReloadCommandSHA256: strings.Repeat("b", 64)})
		if err != nil || p.Local01Agent3ManagedAuthReloadCommandSHA256 != "" || p.GUITargetConfig != nil {
			t.Fatal("ordinary sibling acquired managed auth state", err)
		}
	}
}

func TestManagedAuthBuildDerivesSourceTargetWithoutCallerIdentity(t *testing.T) {
	opts := BuildOptions{Paths: devkitpaths.Paths{Root: "/repo/devkit"}, Project: "dev-all", Repo: "ouroboros-ide", Index: 3}
	ordinary, err := Build(opts)
	if err != nil {
		t.Fatal(err)
	}
	record := guiConfigRecordForPlan(ordinary, "dk4-local01-agent3-product", "product-governance", "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-config.toml", strings.Repeat("a", 64))
	record.Kind = "local-wsl-devkit-agent"
	record.SandboxHome = local01SandboxHome
	path := filepath.Join(t.TempDir(), "projections.json")
	previous := guiCodexConfigProjectionManifestPath
	guiCodexConfigProjectionManifestPath = path
	t.Cleanup(func() { guiCodexConfigProjectionManifestPath = previous })
	writeGUIConfigManifest(t, path, []guiCodexConfigProjectionRecord{record})
	opts.Local01Agent3ManagedAuthReloadCommandSHA256 = strings.Repeat("b", 64)
	managed, err := Build(opts)
	if err != nil {
		t.Fatal(err)
	}
	if managed.GUITargetConfig == nil || managed.GUITargetConfig.TargetID != record.TargetID || managed.Local01Agent3ManagedAuthReloadCommandSHA256 != opts.Local01Agent3ManagedAuthReloadCommandSHA256 {
		t.Fatal("managed target was not source-derived")
	}
	opts.GUITargetID = "shadow-throne-local-3"
	if _, err := Build(opts); err == nil {
		t.Fatal("caller alias replaced source target")
	}
}
