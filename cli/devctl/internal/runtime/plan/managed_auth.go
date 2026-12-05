package plan

import (
	"crypto/sha256"
	"devkit/cli/devctl/internal/runtime/agent"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strings"
)

const local01ManagedAuthTargetID = "dk4-local01-agent3-product"
const local01SandboxHome = "/workspaces/dev/.devhome-local01-agent3"

// Keep the existing implicit source-projection selection for ordinary prepare.
// Only this exact role gets its fixed, non-colliding home; no caller home option
// or per-index inference can retarget another lane.
func resolveLocal01SandboxHome(opts BuildOptions, project, repo string, index int, paths agent.Paths, workspaceRoot string) (string, error) {
	if project != "dev-all" || repo != "ouroboros-ide" || index != 3 {
		return paths.SandboxHome, nil
	}
	if opts.Local01Agent3ManagedAuthReloadCommandSHA256 != "" && opts.GUITargetID != "" && opts.GUITargetID != local01ManagedAuthTargetID {
		return "", fmt.Errorf("managed auth preparation requires the exact Local01 target")
	}
	explicit := opts.GUITargetID == local01ManagedAuthTargetID || opts.Local01Agent3ManagedAuthReloadCommandSHA256 != ""
	if !explicit && (opts.GUITargetID != "" || !opts.RequireGUIConfig) {
		return paths.SandboxHome, nil
	}
	if explicit {
		return local01SandboxHome, nil
	}
	if workspaceRoot == "" {
		workspaceRoot = filepath.Dir(paths.HostWorktree)
	}
	geometry := guiTargetGeometry{Project: project, Repo: repo, AgentIndex: index, WorkspaceRoot: workspaceRoot, HostWorktree: paths.HostWorktree, HostHome: paths.HostHome, SandboxHome: local01SandboxHome}
	record, err := findUniqueGUITargetConfigProjectionRecord(guiCodexConfigProjectionManifestPath, geometry)
	if err != nil {
		return "", err
	}
	if record.TargetID != local01ManagedAuthTargetID {
		return paths.SandboxHome, nil
	}
	if record.Kind != "local-wsl-devkit-agent" || record.RetainedHistoryManifest != "" {
		return "", fmt.Errorf("Local01 sandbox geometry requires its exact fresh source projection")
	}
	if err := validateGUITargetConfigProjectionRecord(record, geometry, guiCodexConfigProjectionStoreRoot); err != nil {
		return "", err
	}
	return local01SandboxHome, nil
}

func validateManagedAuthPreparationSource(p Plan) error {
	if p.Agent.ID.Project != "dev-all" || p.Agent.ID.Repo != "ouroboros-ide" || p.Agent.ID.Index != 3 || p.GUITargetConfig == nil || p.GUITargetConfig.TargetID != local01ManagedAuthTargetID || p.GUITargetConfig.Kind != "local-wsl-devkit-agent" || p.GUITargetConfig.RetainedHistoryManifest != "" {
		return fmt.Errorf("managed auth preparation requires the exact fresh Local01 agent3 source projection")
	}
	digest := p.Local01Agent3ManagedAuthReloadCommandSHA256
	if raw, err := hex.DecodeString(digest); err != nil || len(raw) != sha256.Size || digest != strings.ToLower(digest) {
		return fmt.Errorf("managed auth reload command digest is invalid")
	}
	return nil
}
