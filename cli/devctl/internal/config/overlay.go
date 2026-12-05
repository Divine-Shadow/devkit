package config

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type Hooks struct {
	Warm     string
	Maintain string
}

type Defaults struct {
	// Default number of agents to start (for reset/bootstrap flows)
	Agents int `yaml:"agents"`
	// SelectedAgents admits explicit selected construction without expanding
	// the contiguous prefix owned by reset/up/scale.
	SelectedAgents []int `yaml:"selected_agents"`
	// Default repo name under the dev root (e.g., ouroboros-ide)
	Repo string `yaml:"repo"`
	// Immutable source-declared remote used to bootstrap an absent repository.
	Origin string `yaml:"origin"`
	// Base branch to track from origin (e.g., main)
	BaseBranch string `yaml:"base_branch"`
	// Prefix for per-agent branch names (e.g., agent -> agent1, agent2, ...)
	BranchPrefix string `yaml:"branch_prefix"`
	// Auto-run readiness (ssh+warm+validation) after lifecycle commands.
	AutoReady *bool `yaml:"auto_ready"`
	// Require warm hook for readiness (fail if missing).
	RequireWarm *bool `yaml:"require_warm"`
}

type Runtime struct {
	// Canonical marks this overlay as the one supported repo/container pairing
	// for Defaults.Repo. Alternate overlays can set this false.
	Canonical *bool `yaml:"canonical"`
	// Image is accepted only so validators can report retired metadata clearly.
	Image string `yaml:"image"`
	// Flake is the native Nix runtime surface for this overlay.
	Flake string `yaml:"flake"`
	// FlakeInputOverrides maps flake input names to repo paths or flake refs
	// that devkit must pass explicitly to Nix for native lifecycle commands.
	FlakeInputOverrides map[string]string `yaml:"flake_input_overrides"`
	// CodexVersion is the expected `codex --version` semantic version.
	CodexVersion string `yaml:"codex_version"`
	// CoreCheck documents the command used to prove the mounted repo still builds.
	CoreCheck string `yaml:"core_check"`
	// Notes captures short operator context without overloading image names.
	Notes string `yaml:"notes"`
}

// BrokerSocketNamespace is an optional source-declared projection used only by
// the shared broker's socket alias policy, not by native agent mounts.
type BrokerSocketNamespace struct {
	HostRoot    string `yaml:"host_root"`
	SandboxRoot string `yaml:"sandbox_root"`
}

type Broker struct {
	SocketNamespace *BrokerSocketNamespace `yaml:"socket_namespace"`
	Socket          string                 `yaml:"socket"`
	Upstream        string                 `yaml:"upstream"`
	AllowedImages   []string               `yaml:"allowed_images"`
	AllowPulls      *bool                  `yaml:"allow_pulls"`
	LogLevel        string                 `yaml:"log_level"`
}

type RepoCheck struct {
	Name    string `yaml:"name"`
	Command string `yaml:"command"`
}

type RuntimeCheck struct {
	Name    string `yaml:"name"`
	Command string `yaml:"command"`
}

type Readiness struct {
	DefaultMode   string         `yaml:"default_mode"`
	RuntimeChecks []RuntimeCheck `yaml:"runtime_checks"`
	RepoChecks    []RepoCheck    `yaml:"repo_checks"`
}

const (
	ReadinessModeRuntimeOnly = "runtime-only"
	ReadinessModeRepo        = "repo"
)

func NormalizeReadinessMode(value string) (string, bool) {
	switch strings.TrimSpace(strings.ToLower(value)) {
	case "":
		return ReadinessModeRepo, true
	case "runtime", "runtime-only", "runtime_only":
		return ReadinessModeRuntimeOnly, true
	case "repo", "repo-readiness", "full":
		return ReadinessModeRepo, true
	default:
		return "", false
	}
}

type Native struct {
	// Optional only for the source-declared Local01 agent3 allocation. Other
	// indices and ordinary direct-input profiles keep their existing lifecycle.
	Local01Agent3ManagedAuthReloadCommandSHA256 string `yaml:"local01_agent3_managed_auth_reload_command_sha256"`
	// HostRoot is the source-declared mutable workspace root. Installed
	// runtimes must not derive mutable state from their immutable package path.
	HostRoot              string `yaml:"host_root"`
	WorktreeRoot          string `yaml:"worktree_root"`
	StateRoot             string `yaml:"state_root"`
	WorktreeContainerRoot string `yaml:"worktree_container_root"`
	StateContainerRoot    string `yaml:"state_container_root"`
	// AgentStatePrefix lets a source-owned profile retain an established Codex
	// home/state identity while using a distinct project/profile name. It must
	// be a single path component and is never accepted from lifecycle CLI args.
	AgentStatePrefix string `yaml:"agent_state_prefix"`
	// GeneratedSetupLayerFiles is the exact repo-relative allowlist of tracked
	// setup-layer files whose source-owned projection may differ in an otherwise
	// disposable historical worktree. It never admits untracked files.
	GeneratedSetupLayerFiles []string `yaml:"generated_setup_layer_files"`
	// DisposableGeneratedResidueRoots is the exact repo-relative allowlist of
	// generated directory roots which may contain Git-ignored disposable
	// residue in a historical leased worktree. Ignore provenance alone is not
	// authority: ignored paths outside these source-declared roots are refused.
	DisposableGeneratedResidueRoots []string                    `yaml:"disposable_generated_residue_roots"`
	RequiredIsolationProfile        string                      `yaml:"required_isolation_profile"`
	IsolationProfiles               map[string]IsolationProfile `yaml:"isolation_profiles"`
}

type IsolationProfile struct {
	Filesystem      string `yaml:"filesystem"`
	EgressAllowlist string `yaml:"egress_allowlist"`
	ProxySocket     string `yaml:"proxy_socket"`
	Proxy           string `yaml:"proxy"`
}

type OverlayConfig struct {
	SourceDir string            `yaml:"-"`
	Workspace string            `yaml:"workspace"`
	Env       map[string]string `yaml:"env"`
	EnvFiles  []string          `yaml:"env_files"`
	Hooks     Hooks             `yaml:"hooks"`
	Defaults  Defaults          `yaml:"defaults"`
	Runtime   Runtime           `yaml:"runtime"`
	Broker    Broker            `yaml:"broker"`
	Readiness Readiness         `yaml:"readiness"`
	Native    Native            `yaml:"native"`
	// Default service name for this overlay (e.g., dev-agent, frontend)
	Service string `yaml:"service"`
	// Optional HTTPS ingress configuration for this overlay.
	Ingress *IngressConfig `yaml:"ingress"`
}

// IngressConfig describes an optional HTTPS reverse proxy service attached to an overlay.
type IngressConfig struct {
	Kind   string            `yaml:"kind"`
	Config string            `yaml:"config"`
	Routes []IngressRoute    `yaml:"routes"`
	Certs  []IngressCert     `yaml:"certs"`
	Hosts  []string          `yaml:"hosts"`
	Env    map[string]string `yaml:"env"`
}

// IngressRoute describes a single host → service:port mapping for generated configs.
type IngressRoute struct {
	Host    string `yaml:"host"`
	Path    string `yaml:"path"`
	Service string `yaml:"service"`
	Port    int    `yaml:"port"`
	Cert    string `yaml:"cert"`
	Key     string `yaml:"key"`
}

// IngressCert points at a certificate or key file to mount into the ingress container.
type IngressCert struct {
	Path string `yaml:"path"`
}

// ReadHooks parses overlays/<project>/devkit.yaml and returns warm/maintain hooks.
// It ignores other fields for backwards compatibility with existing callers.
func ReadHooks(overlays []string, project string) (Hooks, error) {
	cfg, _, _ := ReadAll(overlays, project)
	return cfg.Hooks, nil
}

// ReadAll parses overlays/<project>/devkit.yaml and returns the full overlay config.
func ReadAll(overlays []string, project string) (OverlayConfig, string, error) {
	var out OverlayConfig
	if strings.TrimSpace(project) == "" {
		return out, "", nil
	}
	for _, root := range overlays {
		candidate := filepath.Join(root, project, "devkit.yaml")
		data, err := os.ReadFile(candidate)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return out, "", err
		}
		if err := yaml.Unmarshal(data, &out); err != nil {
			return out, filepath.Dir(candidate), err
		}
		out.SourceDir = filepath.Dir(candidate)
		if out.Env == nil {
			out.Env = map[string]string{}
		}
		return out, filepath.Dir(candidate), nil
	}
	return out, "", nil
}

// HasRuntimeFlake reports whether an overlay declares a native Nix runtime.
func HasRuntimeFlake(cfg OverlayConfig) bool {
	return strings.TrimSpace(cfg.Runtime.Flake) != ""
}

// ResolveWorkspace returns the absolute workspace path for an overlay configuration.
// If no workspace is configured, it returns an empty string.
func ResolveWorkspace(cfg OverlayConfig, overlayDir string, root string) string {
	ws := strings.TrimSpace(cfg.Workspace)
	if ws == "" {
		return ""
	}
	resolved := ws
	if !filepath.IsAbs(ws) {
		base := strings.TrimSpace(overlayDir)
		if base == "" {
			base = root
		}
		resolved = filepath.Clean(filepath.Join(base, ws))
	}
	return resolved
}

// ResolveRuntimeFlakeInputOverrides normalizes runtime flake input overrides
// declared in devkit.yaml. Relative filesystem values are resolved from the
// devkit root and passed to Nix as path: refs; non-path flake refs are preserved.
func ResolveRuntimeFlakeInputOverrides(devkitRoot string, overrides map[string]string) map[string]string {
	if len(overrides) == 0 {
		return nil
	}
	out := map[string]string{}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		cleanName := strings.TrimSpace(name)
		value := normalizeRuntimeFlakeInputOverride(devkitRoot, overrides[name])
		if cleanName == "" || value == "" {
			continue
		}
		out[cleanName] = value
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// RuntimeFlakeInputOverrideRoot returns the logical mutable Devkit checkout
// root used by source-declared sibling input overrides. Source checkouts keep
// their actual root, so "../repo" selects their real sibling. Package-owned
// overlays live under /nix/store, where an absolute native host root
// deliberately keeps consumer state outside that immutable package. Only in
// that installed shape, "../repo" means the sibling of <hostRoot>/devkit.
func RuntimeFlakeInputOverrideRoot(devkitRoot, nativeHostRoot string) string {
	devkitRoot = filepath.Clean(strings.TrimSpace(devkitRoot))
	nativeHostRoot = strings.TrimSpace(nativeHostRoot)
	if nativeHostRoot == "" || !filepath.IsAbs(nativeHostRoot) ||
		(devkitRoot != "/nix/store" && !strings.HasPrefix(devkitRoot, "/nix/store/")) {
		return devkitRoot
	}
	return filepath.Join(filepath.Clean(nativeHostRoot), "devkit")
}

func normalizeRuntimeFlakeInputOverride(devkitRoot string, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "path:") {
		pathValue := strings.TrimSpace(strings.TrimPrefix(value, "path:"))
		if pathValue == "" {
			return ""
		}
		if !filepath.IsAbs(pathValue) {
			pathValue = filepath.Join(devkitRoot, pathValue)
		}
		return "path:" + filepath.Clean(pathValue)
	}
	if strings.Contains(value, ":") {
		return value
	}
	if filepath.IsAbs(value) {
		return "path:" + filepath.Clean(value)
	}
	return "path:" + filepath.Clean(filepath.Join(devkitRoot, value))
}
