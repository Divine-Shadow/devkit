package plan

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

func validateManagedAuthPreparationSource(p Plan) error {
	if p.Agent.ID.Project != "dev-all" || p.Agent.ID.Repo != "ouroboros-ide" || p.Agent.ID.Index != 3 || p.GUITargetConfig == nil || p.GUITargetConfig.TargetID != "dk4-local01-agent3-product" || p.GUITargetConfig.Kind != "local-wsl-devkit-agent" || p.GUITargetConfig.RetainedHistoryManifest != "" {
		return fmt.Errorf("managed auth preparation requires the exact fresh Local01 agent3 source projection")
	}
	digest := p.Local01Agent3ManagedAuthReloadCommandSHA256
	if raw, err := hex.DecodeString(digest); err != nil || len(raw) != sha256.Size || digest != strings.ToLower(digest) {
		return fmt.Errorf("managed auth reload command digest is invalid")
	}
	return nil
}
