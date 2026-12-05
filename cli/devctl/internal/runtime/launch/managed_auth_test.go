package launch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	nativeagent "devkit/cli/devctl/internal/runtime/agent"
	nativeplan "devkit/cli/devctl/internal/runtime/plan"
)

func managedAuthFixture(t *testing.T) (nativeplan.Plan, SelectedPreparationReceipt, []string) {
	t.Helper()
	root := t.TempDir()
	state := filepath.Join(root, ".devkit", "native-agents")
	trees := filepath.Join(root, "agent-worktrees")
	reload := []string{"/nix/store/fixture-runtime/bin/product-app-server", "--", "/nix/store/fixture-codex/bin/codex", "app-server", "--listen", "unix:///workspaces/dev/.devhome-agent3/.codex/a3-app.sock"}
	p := nativeplan.Plan{HostStateRoot: state, HostWorktreeRoot: trees, Agent: nativeagent.Spec{ID: nativeagent.ID{Project: "dev-all", Repo: "ouroboros-ide", Index: 3}, HostWorktree: filepath.Join(trees, "agent3", "ouroboros-ide"), HostHome: filepath.Join(state, ".homes", "dev-all-agent3", "ouroboros-ide"), StateRoot: filepath.Join(state, "dev-all-agent3")}, Local01Agent3ManagedAuthReloadCommandSHA256: ManagedAuthReloadDigest(reload), GUITargetConfig: &nativeplan.GUITargetConfigProjection{TargetID: "dk4-local01-agent3-product", SourceSHA256: strings.Repeat("a", 64)}}
	receipt := SelectedPreparationReceipt{Schema: "devkit/selected-preparation/v1", Project: "dev-all", Repo: "ouroboros-ide", Index: 3, ManagedAuth: &ManagedAuthPreparation{Generation: strings.Repeat("12", 16), Phase: "awaiting-managed-auth", TargetID: p.GUITargetConfig.TargetID, ConfigSHA256: p.GUITargetConfig.SourceSHA256, ReloadCommandSHA256: p.Local01Agent3ManagedAuthReloadCommandSHA256}}
	for _, path := range managedPreparationRoots(p) {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		s := info.Sys().(*syscall.Stat_t)
		receipt.Roots = append(receipt.Roots, SelectedPreparationRoot{Path: path, Device: uint64(s.Dev), Inode: s.Ino})
	}
	writeManagedAuthFixture(t, p, receipt)
	return p, receipt, reload
}
func writeManagedAuthFixture(t *testing.T, p nativeplan.Plan, receipt SelectedPreparationReceipt) {
	t.Helper()
	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p.Agent.StateRoot, SelectedPreparationReceiptName), data, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestManagedAuthBlocksTaskUntilExactReloadCompletes(t *testing.T) {
	p, receipt, reload := managedAuthFixture(t)
	for _, cmd := range [][]string{{"sh", "-c", "run-task"}, reload} {
		if err := ValidateManagedAuthCommand(p, cmd); err == nil {
			t.Fatal("pending auth admitted native work")
		}
	}
	receipt.ManagedAuth.Phase = "reloading"
	writeManagedAuthFixture(t, p, receipt)
	if err := ValidateManagedAuthCommand(p, reload); err != nil {
		t.Fatal(err)
	}
	changed := append(append([]string{}, reload...), "--unexpected")
	if err := ValidateManagedAuthCommand(p, changed); err == nil {
		t.Fatal("reload admitted changed argv")
	}
	if err := ValidateManagedAuthCommand(p, []string{"sh"}); err == nil {
		t.Fatal("reloading admitted task work")
	}
	receipt.ManagedAuth.Phase = "ready"
	writeManagedAuthFixture(t, p, receipt)
	if err := ValidateManagedAuthCommand(p, []string{"sh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(p.Agent.HostHome, ".codex", "auth.json")); !os.IsNotExist(err) {
		t.Fatal("lifecycle fixture created or consulted auth")
	}
}
func TestManagedAuthRejectsWrongGenerationRootsAndIncompleteState(t *testing.T) {
	for _, mutate := range []string{"home", "worktree", "missing-device", "null-inode", "duplicate-phase", "duplicate-root", "source"} {
		t.Run(mutate, func(t *testing.T) {
			p, receipt, _ := managedAuthFixture(t)
			path := filepath.Join(p.Agent.StateRoot, SelectedPreparationReceiptName)
			switch mutate {
			case "home", "worktree":
				root := p.Agent.HostHome
				if mutate == "worktree" {
					root = p.Agent.HostWorktree
				}
				if err := os.Rename(root, root+"-retained"); err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(root, 0700); err != nil {
					t.Fatal(err)
				}
			case "source":
				receipt.ManagedAuth.ConfigSHA256 = strings.Repeat("b", 64)
				writeManagedAuthFixture(t, p, receipt)
			case "duplicate-root":
				receipt.Roots[0] = receipt.Roots[1]
				writeManagedAuthFixture(t, p, receipt)
			default:
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				raw := string(data)
				if mutate == "missing-device" {
					var wire map[string]any
					if err := json.Unmarshal(data, &wire); err != nil {
						t.Fatal(err)
					}
					delete(wire["roots"].([]any)[0].(map[string]any), "device")
					data, _ = json.Marshal(wire)
				} else if mutate == "null-inode" {
					var wire map[string]any
					if err := json.Unmarshal(data, &wire); err != nil {
						t.Fatal(err)
					}
					wire["roots"].([]any)[0].(map[string]any)["inode"] = nil
					data, _ = json.Marshal(wire)
				} else {
					data = []byte(strings.Replace(raw, `"phase":"awaiting-managed-auth"`, `"phase":"awaiting-managed-auth","Phase":"ready"`, 1))
				}
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := ReadManagedAuthPreparation(p); err == nil {
				t.Fatal("invalid managed generation accepted")
			}
		})
	}
}
func TestManagedAuthDoesNotReadAmbientInputOrGateOrdinaryProfiles(t *testing.T) {
	p, _, _ := managedAuthFixture(t)
	source := filepath.Join(t.TempDir(), "supplied-auth.json")
	supplied := []byte(`{"fixture":"ordinary-authorized-input"}`)
	if err := os.WriteFile(source, supplied, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_AUTH_JSON", source)
	if err := seedNativePreparationAuth(p, !UsesManagedAuthPreparation(p)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p.Agent.HostHome, ".codex", "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("managed preparation consumed ambient input: %v", err)
	}
	ordinary := p
	ordinary.GUITargetConfig = nil
	if err := ValidateManagedAuthCommand(ordinary, []string{"ordinary-work"}); err != nil {
		t.Fatal(err)
	}
	if err := seedNativePreparationAuth(ordinary, !UsesManagedAuthPreparation(ordinary)); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(ordinary.Agent.HostHome, ".codex", "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(supplied) {
		t.Fatal("ordinary supplied input was not copied unchanged")
	}
}

func TestManagedAuthFinalRendererRefusesPendingBeforeRuntimeLookup(t *testing.T) {
	p, _, _ := managedAuthFixture(t)
	if _, err := BuildBubblewrap(p, []string{"ordinary-work"}); err == nil || !strings.Contains(err.Error(), "awaiting managed auth") {
		t.Fatalf("pending command reached another runtime boundary: %v", err)
	}
}
