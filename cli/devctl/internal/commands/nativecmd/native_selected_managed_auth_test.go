package nativecmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	nativeagent "devkit/cli/devctl/internal/runtime/agent"
	"devkit/cli/devctl/internal/runtime/launch"
	nativeplan "devkit/cli/devctl/internal/runtime/plan"
	wtx "devkit/cli/devctl/internal/worktrees"
)

func managedSelectedFixture(t *testing.T) (nativeplan.Plan, wtx.NativeOptions) {
	t.Helper()
	root := t.TempDir()
	trees := filepath.Join(root, "agent-worktrees")
	state := filepath.Join(root, ".devkit", "native-agents")
	p := nativeplan.Plan{HostStateRoot: state, HostWorktreeRoot: trees, Agent: nativeagent.Spec{ID: nativeagent.ID{Project: "dev-all", Repo: "ouroboros-ide", Index: 3}, HostWorktree: filepath.Join(trees, "agent3", "ouroboros-ide"), HostHome: filepath.Join(state, ".homes", "dev-all-agent3", "ouroboros-ide"), SandboxHome: "/workspaces/dev/.devhome-local01-agent3", StateRoot: filepath.Join(state, "dev-all-agent3")}, Local01Agent3ManagedAuthReloadCommandSHA256: strings.Repeat("b", 64), GUITargetConfig: &nativeplan.GUITargetConfigProjection{TargetID: "dk4-local01-agent3-product", SourceSHA256: strings.Repeat("a", 64)}}
	return p, wtx.NativeOptions{DevkitRoot: filepath.Join(root, "devkit"), Repo: "ouroboros-ide", Index: 3, Count: 3, WorktreeRoot: trees}
}
func TestManagedSelectedPreparationRetriesSamePendingGeneration(t *testing.T) {
	p, opts := managedSelectedFixture(t)
	sibling := filepath.Join(opts.WorktreeRoot, "agent1", "sentinel")
	if err := os.MkdirAll(filepath.Dir(sibling), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibling, []byte("healthy sibling"), 0600); err != nil {
		t.Fatal(err)
	}
	claim, err := claimFreshSelectedPreparation(p, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{p.Agent.HostWorktree, filepath.Join(p.Agent.HostHome, ".codex"), filepath.Join(claim.directories[2].Name(), "ouroboros-ide.git")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			claim.close()
			t.Fatal(err)
		}
	}
	if err := claim.complete(p); err != nil {
		claim.close()
		t.Fatal(err)
	}
	claim.close()
	before, err := launch.ReadManagedAuthPreparation(p)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := claimFreshSelectedPreparation(p, opts, false)
	if err != nil {
		t.Fatal(err)
	}
	defer retry.close()
	if !retry.resumed {
		t.Fatal("pending generation was reconstructed")
	}
	if err := retry.complete(p); err != nil {
		t.Fatal(err)
	}
	after, err := launch.ReadManagedAuthPreparation(p)
	if err != nil || after.ManagedAuth.Generation != before.ManagedAuth.Generation || after.ManagedAuth.Phase != "awaiting-managed-auth" {
		t.Fatal("retry replaced or completed managed generation", err)
	}
	if data, err := os.ReadFile(sibling); err != nil || string(data) != "healthy sibling" {
		t.Fatal("sibling changed")
	}
	if _, err := os.Lstat(filepath.Join(p.Agent.HostHome, ".codex", "auth.json")); !os.IsNotExist(err) {
		t.Fatal("pending constructor supplied auth")
	}
}
func TestManagedSelectedPreparationRefusesOccupiedUnboundHome(t *testing.T) {
	p, opts := managedSelectedFixture(t)
	if err := os.MkdirAll(p.Agent.HostHome, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(p.Agent.HostHome, "retained-data")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if claim, err := claimFreshSelectedPreparation(p, opts, false); err == nil {
		claim.close()
		t.Fatal("unbound same-index home accepted")
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" {
		t.Fatal("retained home changed")
	}
	if _, err := os.Lstat(filepath.Dir(p.Agent.HostWorktree)); !os.IsNotExist(err) {
		t.Fatal("foreign refusal created another root")
	}
}
