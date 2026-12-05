package launch

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	nativeplan "devkit/cli/devctl/internal/runtime/plan"
)

const SelectedPreparationReceiptName = "selected-preparation.json"

// These are custody of one prepared filesystem generation, not an identity or
// permission grant. Ordinary profiles never consult this optional contract.
type SelectedPreparationRoot struct {
	Path   string `json:"path"`
	Device uint64 `json:"device"`
	Inode  uint64 `json:"inode"`
}

type ManagedAuthPreparation struct {
	Generation          string `json:"generation"`
	Phase               string `json:"phase"`
	TargetID            string `json:"targetId"`
	ConfigSHA256        string `json:"configSha256"`
	ReloadCommandSHA256 string `json:"reloadCommandSha256"`
}

type SelectedPreparationReceipt struct {
	Schema      string                    `json:"schema"`
	Project     string                    `json:"project"`
	Repo        string                    `json:"repo"`
	Index       int                       `json:"index"`
	Roots       []SelectedPreparationRoot `json:"roots"`
	ManagedAuth *ManagedAuthPreparation   `json:"managedAuth,omitempty"`
}

func UsesManagedAuthPreparation(p nativeplan.Plan) bool {
	return p.GUITargetConfig != nil && p.Local01Agent3ManagedAuthReloadCommandSHA256 != ""
}

// ManagedAuthReloadDigest binds the existing source-built reload command, not
// caller-selected argv. The immutable projection contains only this digest.
// The canonical representation is encoding/json's compact string-array form.
func ManagedAuthReloadDigest(command []string) string {
	data, _ := json.Marshal(command)
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

func managedPreparationRoots(p nativeplan.Plan) []string {
	git := filepath.Join(p.HostWorktreeRoot, ".devkit", "git", fmt.Sprintf("agent%d", p.Agent.ID.Index))
	return []string{filepath.Dir(p.Agent.HostWorktree), p.Agent.StateRoot, git,
		p.Agent.HostWorktree, p.Agent.HostHome, filepath.Join(git, p.Agent.ID.Repo+".git"), filepath.Join(p.Agent.HostHome, ".codex")}
}

// ReadManagedAuthPreparation reads only non-secret lifecycle state beneath the
// exact held source-selected state directory. It never opens an auth file.
func ReadManagedAuthPreparation(p nativeplan.Plan) (SelectedPreparationReceipt, error) {
	var receipt SelectedPreparationReceipt
	if !UsesManagedAuthPreparation(p) {
		return receipt, fmt.Errorf("profile does not select managed auth preparation")
	}
	directory, err := openCanonicalDirectoryNoFollow(p.Agent.StateRoot)
	if err != nil {
		return receipt, fmt.Errorf("managed auth preparation is unavailable: %w", err)
	}
	defer directory.Close()
	if err := requireOwnedDirectory(directory, p.Agent.StateRoot, os.Getuid(), 0700); err != nil {
		return receipt, err
	}
	fd, err := syscall.Openat(int(directory.Fd()), SelectedPreparationReceiptName, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return receipt, fmt.Errorf("managed auth preparation is unavailable: %w", err)
	}
	file := os.NewFile(uintptr(fd), SelectedPreparationReceiptName)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return receipt, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || stat.Uid != uint32(os.Getuid()) || stat.Nlink != 1 {
		return receipt, fmt.Errorf("managed auth preparation custody is invalid")
	}
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(data) > 65536 {
		return receipt, errors.New("managed auth preparation exceeds its read bound")
	}
	if err := rejectManagedPreparationDuplicates(data); err != nil {
		return receipt, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&receipt); err != nil {
		return receipt, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return receipt, errors.New("managed auth preparation has trailing data")
	}
	if receipt.Schema != "devkit/selected-preparation/v1" || receipt.Project != p.Agent.ID.Project || receipt.Repo != p.Agent.ID.Repo || receipt.Index != p.Agent.ID.Index || receipt.ManagedAuth == nil {
		return receipt, errors.New("managed auth preparation belongs to another allocation")
	}
	m := receipt.ManagedAuth
	generation, err := hex.DecodeString(m.Generation)
	if err != nil || len(generation) != 16 || hex.EncodeToString(generation) != m.Generation || m.TargetID != p.GUITargetConfig.TargetID || m.ConfigSHA256 != p.GUITargetConfig.SourceSHA256 || m.ReloadCommandSHA256 != p.Local01Agent3ManagedAuthReloadCommandSHA256 {
		return receipt, errors.New("managed auth preparation generation or source binding differs")
	}
	if m.Phase != "awaiting-managed-auth" && m.Phase != "reloading" && m.Phase != "ready" {
		return receipt, errors.New("managed auth preparation phase is unknown")
	}
	expected := map[string]bool{}
	for _, path := range managedPreparationRoots(p) {
		expected[path] = true
	}
	if len(receipt.Roots) != len(expected) {
		return receipt, errors.New("managed auth preparation has incomplete root custody")
	}
	for _, root := range receipt.Roots {
		if !expected[root.Path] || root.Inode == 0 {
			return receipt, errors.New("managed auth preparation root binding differs")
		}
		delete(expected, root.Path)
		held, err := openCanonicalDirectoryNoFollow(root.Path)
		if err != nil {
			return receipt, err
		}
		info, err := held.Stat()
		held.Close()
		if err != nil {
			return receipt, err
		}
		s, ok := info.Sys().(*syscall.Stat_t)
		if !ok || s.Uid != uint32(os.Getuid()) || uint64(s.Dev) != root.Device || s.Ino != root.Inode {
			return receipt, errors.New("managed auth preparation root generation changed")
		}
	}
	// Reopen the directory pathname after all reads. A retained old handle must
	// not authorize another allocation installed at the same name.
	current, err := openCanonicalDirectoryNoFollow(p.Agent.StateRoot)
	if err != nil {
		return receipt, err
	}
	defer current.Close()
	before, err := directory.Stat()
	if err != nil {
		return receipt, err
	}
	after, err := current.Stat()
	if err != nil || !os.SameFile(before, after) {
		return receipt, errors.New("managed auth preparation namespace changed")
	}
	currentFD, err := syscall.Openat(int(directory.Fd()), SelectedPreparationReceiptName, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return receipt, err
	}
	currentFile := os.NewFile(uintptr(currentFD), SelectedPreparationReceiptName)
	defer currentFile.Close()
	currentInfo, err := currentFile.Stat()
	if err != nil || !os.SameFile(info, currentInfo) {
		return receipt, errors.New("managed preparation file changed during read")
	}
	currentData, err := io.ReadAll(io.LimitReader(currentFile, 65537))
	if err != nil || !bytes.Equal(data, currentData) {
		return receipt, errors.New("managed preparation content changed during read")
	}
	return receipt, nil
}

func ValidateManagedAuthCommand(p nativeplan.Plan, command []string) error {
	if !UsesManagedAuthPreparation(p) {
		return nil
	}
	receipt, err := ReadManagedAuthPreparation(p)
	if err != nil {
		return err
	}
	if receipt.ManagedAuth.Phase == "ready" {
		return nil
	}
	// Only after the existing protected producer wrote auth may its exact fixed
	// reload command start. All other commands, including ordinary task work,
	// remain unavailable until that producer accepts the exact reload receipt.
	if receipt.ManagedAuth.Phase == "reloading" && len(command) > 0 && ManagedAuthReloadDigest(command) == receipt.ManagedAuth.ReloadCommandSHA256 {
		return nil
	}
	return errors.New("selected preparation is awaiting managed auth and exact reload")
}

// Token order is retained so duplicate and case-folded fields cannot merge two
// different lifecycle bindings into one apparently complete generation.
func rejectManagedPreparationDuplicates(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var value func() error
	value = func() error {
		token, err := d.Token()
		if err != nil {
			return err
		}
		delim, compound := token.(json.Delim)
		if !compound {
			return nil
		}
		switch delim {
		case '{':
			seen := []string{}
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return errors.New("managed preparation has invalid members")
				}
				for _, prior := range seen {
					if strings.EqualFold(prior, name) {
						return errors.New("managed preparation has ambiguous members")
					}
				}
				seen = append(seen, name)
				if err := value(); err != nil {
					return err
				}
			}
		case '[':
			for d.More() {
				if err := value(); err != nil {
					return err
				}
			}
		default:
			return errors.New("invalid managed preparation JSON")
		}
		_, err = d.Token()
		return err
	}
	if err := value(); err != nil {
		return err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return errors.New("managed preparation has trailing data")
	}
	var presence struct {
		Roots []struct {
			Device *uint64 `json:"device"`
			Inode  *uint64 `json:"inode"`
		} `json:"roots"`
	}
	if err := json.Unmarshal(data, &presence); err != nil {
		return err
	}
	for _, root := range presence.Roots {
		if root.Device == nil || root.Inode == nil {
			return errors.New("managed preparation lacks explicit root identity")
		}
	}
	return nil
}

func seedNativePreparationAuth(p nativeplan.Plan, seed bool) error {
	if !seed {
		return nil
	}
	return SeedCodexAuth(p.Agent.HostHome, false)
}
