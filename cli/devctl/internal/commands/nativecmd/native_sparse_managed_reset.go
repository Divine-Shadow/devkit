package nativecmd

import (
	"context"
	"fmt"
	"strings"

	"devkit/cli/devctl/internal/config"
	"devkit/cli/devctl/internal/execx"
	"devkit/cli/devctl/internal/gitauthority"
	"devkit/cli/devctl/internal/runtime/launch"
	nativeplan "devkit/cli/devctl/internal/runtime/plan"
	wtx "devkit/cli/devctl/internal/worktrees"
)

// Count here bounds the selected worktree operation. It is not a declaration of
// a larger prefix: sparse managed reset must never build/write that manifest.
func nativeResetSelectionCapacity(cfg config.OverlayConfig, index int) (int, bool, error) {
	count := cfg.Defaults.Agents
	if count < 1 {
		return 0, false, fmt.Errorf("native reset requires a positive source-declared agent count")
	}
	if index > 0 && index <= count {
		return count, false, nil
	}
	// No sparse declaration preserves the ordinary prefix contract, including
	// its established refusal diagnostic for retained surplus slots.
	if len(cfg.Defaults.SelectedAgents) == 0 && index > count {
		return 0, false, fmt.Errorf("native reset index %d is outside declared capacity 1..%d", index, count)
	}
	seen := map[int]bool{}
	selected := false
	for _, declared := range cfg.Defaults.SelectedAgents {
		if declared <= count || seen[declared] {
			return 0, false, fmt.Errorf("sparse native reset indexes must be unique and outside the declared prefix")
		}
		seen[declared] = true
		selected = selected || declared == index
	}
	if !selected || index < 1 {
		return 0, false, fmt.Errorf("native reset index %d is outside the source-declared prefix and selected allocations", index)
	}
	return index, true, nil
}

func verifyReconstructedManagedWorktree(p nativeplan.Plan, branchPrefix, baseBranch string) (string, error) {
	if err := wtx.VerifyFreshNativeWorktree(p.Agent.HostWorktree,
		fmt.Sprintf("%s%d", branchPrefix, p.Agent.ID.Index), "origin/"+baseBranch, gitauthority.Executable()); err != nil {
		return "", fmt.Errorf("verify reconstructed managed slot Git custody: %w", err)
	}
	out, result := execx.Capture(context.Background(), gitauthority.Executable(), "-C", p.Agent.HostWorktree, "rev-parse", "HEAD")
	if result.Code != 0 {
		return "", fmt.Errorf("read reconstructed managed slot HEAD: exit %d", result.Code)
	}
	return strings.TrimSpace(out), nil
}

// This producer belongs only to the existing reset path AFTER its cold custody,
// selected disposal, Git reconstruction and ordinary Prepare all succeeded under
// the same reset lock. It is not a recovery reader for arbitrary occupied roots.
// Persistent HOME/history are retained, and no auth file is read or seeded here.
func recordReconstructedManagedPreparation(p nativeplan.Plan, opts wtx.NativeOptions) error {
	if !opts.ReconstructSelected || !launch.UsesManagedAuthPreparation(p) {
		return fmt.Errorf("reconstructed receipt requires source-selected managed preparation")
	}
	roots, err := freshPreparationPaths(p, opts)
	if err != nil {
		return err
	}
	claim := &freshSelectedClaim{}
	defer claim.close()
	for _, root := range roots {
		directory, err := openFreshPreparationDirectory(root, false)
		if err != nil {
			return fmt.Errorf("reconstructed managed root: %w", err)
		}
		claim.directories = append(claim.directories, directory)
	}
	claim.retainedHome, err = openFreshPreparationDirectory(p.Agent.HostHome, false)
	if err != nil {
		return err
	}
	// complete uses exclusive no-follow receipt creation, held-root identity
	// checks and the same config/argv digest producer as fresh preparation.
	if err := claim.complete(p); err != nil {
		return err
	}
	receipt, err := launch.ReadManagedAuthPreparation(p)
	if err != nil {
		return err
	}
	if receipt.ManagedAuth.Phase != "awaiting-managed-auth" || receipt.ManagedAuth.Generation == "" {
		return fmt.Errorf("reconstructed managed preparation did not remain pending")
	}
	return nil
}
