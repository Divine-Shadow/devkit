package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const payloadReceiverQualificationArgument = "__fleet-diagnostics-qualify-host-receiver"
const payloadReceiverMaximumBytes int64 = 64 << 20

type receiverQualification struct {
	Path   string  `json:"path"`
	SHA256 string  `json:"sha256"`
	Device *uint64 `json:"device"`
	Inode  *uint64 `json:"inode"`
	UID    *uint32 `json:"uid"`
	Mode   *uint32 `json:"mode"`
	Size   *int64  `json:"size"`
}

func immutableReceiverPath(path string) bool {
	if filepath.Clean(path) != path || !strings.HasPrefix(path, "/nix/store/") {
		return false
	}
	component := strings.Split(strings.TrimPrefix(path, "/nix/store/"), "/")[0]
	if len(component) < 34 || component[32] != '-' {
		return false
	}
	for _, c := range component[:32] {
		if !strings.ContainsRune("0123456789abcdfghijklmnpqrsvwxyz", c) {
			return false
		}
	}
	return true
}

// HostReceiverQualificationMain only inspects an immutable store object. It
// never executes the receiver, enters a host, or reads arbitrary mutable files.
func HostReceiverQualificationMain(args []string, stdout io.Writer) (bool, int) {
	if len(args) == 0 || args[0] != payloadReceiverQualificationArgument {
		return false, 0
	}
	if len(args) != 2 || !immutableReceiverPath(args[1]) {
		return true, 1
	}
	qualified, err := inspectImmutableReceiver(args[1])
	if err != nil {
		return true, 1
	}
	if json.NewEncoder(stdout).Encode(qualified) != nil {
		return true, 1
	}
	return true, 0
}
func qualifyHostReceiver(parent context.Context, b hostPayloadBinding) (string, error) {
	if !immutableReceiverPath(b.ReaderPath) {
		return "", fmt.Errorf("fixed host receiver is not an immutable store entry")
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	cmd := exec.Command(executable, payloadReceiverQualificationArgument, b.ReaderPath)
	return qualifyHostReceiverCommand(parent, b, cmd)
}
func qualifyHostReceiverCommand(parent context.Context, b hostPayloadBinding, cmd *exec.Cmd) (string, error) {
	ctx, stop := context.WithTimeout(parent, 2*time.Second)
	defer stop()
	run := capturePayloadCommand(ctx, cmd)
	if errors.Is(run.err, errPublicationCleanup) {
		return "", run.err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	output := run.output
	if run.err != nil || run.code != 0 || run.overflow || len(output) > 8<<10 || profileJSONUnique(output) != nil {
		return "", fmt.Errorf("fixed host receiver qualification unavailable")
	}
	var q receiverQualification
	decoder := json.NewDecoder(bytes.NewReader(output))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&q) != nil || !immutableReceiverPath(q.Path) || !strings.EqualFold(q.SHA256, b.ReceiverSHA256) || !profileHex(q.SHA256, 64) || q.Device == nil || q.Inode == nil || *q.Inode == 0 || q.UID == nil || *q.UID != 0 || q.Mode == nil || *q.Mode&0170000 != 0100000 || *q.Mode&0222 != 0 || *q.Mode&0111 == 0 || q.Size == nil || *q.Size < 1 || *q.Size > payloadReceiverMaximumBytes {
		return "", fmt.Errorf("fixed host receiver identity does not match qualified binding")
	}
	return q.Path, nil
}
