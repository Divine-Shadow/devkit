package nativecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"devkit/cli/devctl/internal/config"
	"devkit/cli/devctl/internal/runtime/launch"
)

func TestNativeResetSparseSelectionDoesNotExpandPrefix(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		prefix                int
		selected              []int
		index, wantBound      int
		wantSparse, wantError bool
	}{
		{"prefix", 1, []int{3}, 1, 1, false, false},
		{"selected", 1, []int{3}, 3, 3, true, false},
		{"another-selected", 1, []int{3, 5}, 3, 3, true, false},
		{"hole", 1, []int{3}, 2, 0, false, true},
		{"unlisted", 1, []int{3}, 4, 0, false, true},
		{"ordinary-capacity", 1, nil, 3, 0, false, true},
		{"duplicate", 1, []int{3, 3}, 3, 0, false, true},
		{"overlap", 1, []int{1, 3}, 3, 0, false, true},
		{"nonpositive", 1, []int{-1, 3}, 3, 0, false, true},
		{"missing-prefix", 0, []int{3}, 3, 0, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.OverlayConfig{Defaults: config.Defaults{Agents: tc.prefix, SelectedAgents: tc.selected}}
			bound, sparse, err := nativeResetSelectionCapacity(cfg, tc.index)
			if (err != nil) != tc.wantError || bound != tc.wantBound || sparse != tc.wantSparse {
				t.Fatalf("bound=%d sparse=%t err=%v", bound, sparse, err)
			}
			if cfg.Defaults.Agents != tc.prefix {
				t.Fatal("source prefix changed")
			}
		})
	}
}

func TestNativeResetWithoutSparseSelectionPreservesCapacityRefusal(t *testing.T) {
	cfg := config.OverlayConfig{Defaults: config.Defaults{Agents: 3}}
	bound, sparse, err := nativeResetSelectionCapacity(cfg, 4)
	if err == nil || err.Error() != "native reset index 4 is outside declared capacity 1..3" || bound != 0 || sparse {
		t.Fatalf("retained surplus accepted or ordinary diagnostic changed: bound=%d sparse=%t err=%v", bound, sparse, err)
	}
	if cfg.Defaults.Agents != 3 || len(cfg.Defaults.SelectedAgents) != 0 {
		t.Fatal("ordinary source selection changed")
	}
}

// This exercises the completion producer after reconstruction, not a live reset
// or proof of authority over a failed deployed allocation. The handler must first
// complete its existing process/cold-custody/reset/Git/Prepare boundary.
func TestReconstructedManagedSlotProducesOnlyNewPendingGeneration(t *testing.T) {
	p, opts := managedSelectedFixture(t)
	opts.ReconstructSelected = true
	roots, err := freshPreparationPaths(p, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range append(roots, p.Agent.HostWorktree, p.Agent.HostHome, filepath.Join(p.Agent.HostHome, ".codex"), filepath.Join(roots[2], p.Agent.ID.Repo+".git")) {
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	history := filepath.Join(p.Agent.HostHome, ".codex", "history.jsonl")
	auth := filepath.Join(p.Agent.HostHome, ".codex", "auth.json")
	sibling := filepath.Join(opts.WorktreeRoot, "agent1", "sentinel")
	manifest := filepath.Join(p.HostStateRoot, "manifest-sentinel")
	for path, content := range map[string]string{history: "retained test history", auth: "synthetic private fixture", sibling: "healthy sibling", manifest: "unchanged prefix"} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Mere occupied roots remain insufficient for ordinary prepare.
	if claim, err := claimFreshSelectedPreparation(p, opts, false); err == nil {
		claim.close()
		t.Fatal("missing original receipt silently resumed")
	}
	if err := recordReconstructedManagedPreparation(p, opts); err != nil {
		t.Fatal(err)
	}
	before, err := launch.ReadManagedAuthPreparation(p)
	if err != nil {
		t.Fatal(err)
	}
	if before.ManagedAuth.Phase != "awaiting-managed-auth" || before.ManagedAuth.Generation == "" {
		t.Fatal("reset advertised ready or lacked new generation")
	}
	if err := launch.ValidateManagedAuthCommand(p, []string{"go", "test", "./..."}); err == nil || !strings.Contains(err.Error(), "awaiting managed auth") {
		t.Fatalf("pending compiler command admitted: %v", err)
	}
	if err := recordReconstructedManagedPreparation(p, opts); err == nil {
		t.Fatal("existing generation overwritten")
	}
	claim, err := claimFreshSelectedPreparation(p, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	if !claim.resumed {
		claim.close()
		t.Fatal("normal prepare did not resume newly completed generation")
	}
	claim.close()
	after, err := launch.ReadManagedAuthPreparation(p)
	if err != nil || after.ManagedAuth.Generation != before.ManagedAuth.Generation {
		t.Fatal("same-generation retry replaced pending state", err)
	}
	for path, content := range map[string]string{history: "retained test history", auth: "synthetic private fixture", sibling: "healthy sibling", manifest: "unchanged prefix"} {
		if data, err := os.ReadFile(path); err != nil || string(data) != content {
			t.Fatalf("retained path changed: %s err=%v", path, err)
		}
	}
}

func TestReconstructedManagedCompletionRequiresReconstructionAndNoFollowRoots(t *testing.T) {
	for _, tc := range []string{"ordinary-prepare", "ordinary-profile", "replaced-root"} {
		t.Run(tc, func(t *testing.T) {
			p, opts := managedSelectedFixture(t)
			if tc != "ordinary-prepare" {
				opts.ReconstructSelected = true
			}
			if tc == "ordinary-profile" {
				p.Local01Agent3ManagedAuthReloadCommandSHA256 = ""
			}
			if tc == "replaced-root" {
				roots, err := freshPreparationPaths(p, opts)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(filepath.Dir(roots[0]), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), roots[0]); err != nil {
					t.Fatal(err)
				}
			}
			if err := recordReconstructedManagedPreparation(p, opts); err == nil {
				t.Fatal("unqualified completion admitted")
			}
			if _, err := os.Lstat(filepath.Join(p.Agent.StateRoot, selectedPreparationReceiptName)); !os.IsNotExist(err) {
				t.Fatalf("refusal created a receipt: %v", err)
			}
		})
	}
}
