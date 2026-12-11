package fleetdiag

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Cache provenance only; this value authorizes no operation.
func nativePinBinding(pin currentWorkerBinding) string {
	values := []any{pin.WorkerIdentity, pin.Root, pin.WorkspaceID, pin.NativeActivityExecutable}
	if pin.NativeActivityResultPath != "" {
		values = append(values, pin.NativeActivityResultPath, pin.NativeActivityNotificationPath, pin.ReceivingReceipt)
	}
	data, _ := json.Marshal(values)
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}
func validNativePinBinding(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func validNativeExecutable(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && strings.HasPrefix(path, "/nix/store/") && strings.HasSuffix(path, "/bin/product-worker-codex-server") && boundedText(path)
}

type nativeActivityReader func(context.Context, currentWorkerBinding, nativeBindingRow) (nativeReadRecord, error)

func readNativeActivity(ctx context.Context, pin currentWorkerBinding, row nativeBindingRow) (nativeReadRecord, error) {
	a := row.Association
	if !a.valid(time.Now()) || pin.WorkerIdentity != row.allocation().WorkerIdentity || pin.Root != a.Root || pin.WorkspaceID != a.WorkspaceID || !validNativeExecutable(pin.NativeActivityExecutable) {
		return nativeReadRecord{}, fmt.Errorf("native activity has no compatible installed reader pin")
	}
	if pin.NativeActivityResultPath != "" {
		return readNativeTransportObservation(ctx, pin, row)
	}
	payload, err := json.Marshal(a)
	if err != nil || len(payload)+1 > nativeAssociationLimit {
		return nativeReadRecord{}, fmt.Errorf("native association exceeds reader input bound")
	}
	command := exec.Command(pin.Context.Path, pin.NativeActivityExecutable, "--read-activity")
	command.Stdin = bytes.NewReader(append(payload, '\n'))
	output, _, outcome := runConfiguredCommand(ctx, command)
	if outcome == "cleanup_failed" {
		return nativeReadRecord{}, errPublicationCleanup
	}
	if outcome != "verified_exit" {
		return nativeReadRecord{}, fmt.Errorf("bound native activity read unavailable")
	}
	sample, err := decodeNativeActivity([]byte(output), a, time.Now())
	if err != nil {
		return nativeReadRecord{}, err
	}
	return nativeReadRecord{Station: row.Station, Slot: row.Slot, RequestRef: row.RequestRef, Association: a, Kind: sample.Kind, Status: sample.Status, ObservedAt: sample.ObservedAt, ReaderBinding: nativePinBinding(pin)}, nil
}

func (p *publication) withNativePins(pins []currentWorkerBinding, now time.Time) *publication {
	copy := *p
	copy.nativePinKeys = map[WorkerIdentity]string{}
	for _, pin := range pins {
		if validNativeExecutable(pin.NativeActivityExecutable) {
			copy.nativePinKeys[pin.WorkerIdentity] = nativePinBinding(pin)
		}
	}
	copy.prepareIndex(now)
	return &copy
}

func nativeReaderTimeout(timeout time.Duration) time.Duration {
	if timeout < 10*time.Second {
		return 10 * time.Second
	}
	return timeout
}

func eligibleNativeReads(p *publication, pins []currentWorkerBinding, now time.Time, stale time.Duration) []struct {
	pin currentWorkerBinding
	row nativeBindingRow
} {
	result := []struct {
		pin currentWorkerBinding
		row nativeBindingRow
	}{}
	for _, key := range sortedKeys(p.nativeBindings) {
		row := p.nativeBindings[key]
		if row.State != "bound" || !p.nativePlacementMatches(row, now) {
			continue
		}
		times, ok := p.workerTimes(row.allocation().WorkerIdentity, now)
		if !ok || now.Sub(oldestTime(times)) > stale {
			continue
		}
		for _, pin := range pins {
			if pin.WorkerIdentity == row.allocation().WorkerIdentity && pin.Root == row.Association.Root && pin.WorkspaceID == row.Association.WorkspaceID && validNativeExecutable(pin.NativeActivityExecutable) {
				result = append(result, struct {
					pin currentWorkerBinding
					row nativeBindingRow
				}{pin, row})
				break
			}
		}
	}
	return result
}
