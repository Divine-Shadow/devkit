package fleetdiag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const nativeAssociationLimit = 4096

// nativeAssociation contains only the public owning-invocation event. It is
// metadata about a read binding, never an observed status or an executable path.
type nativeAssociation struct {
	SchemaVersion    int    `json:"schemaVersion"`
	Provider         string `json:"provider"`
	Target           string `json:"target"`
	WorkerUUID       string `json:"workerUuid"`
	WorkerGeneration string `json:"workerGeneration"`
	WorkspaceID      string `json:"workspaceId"`
	Root             string `json:"root"`
	ThreadID         string `json:"threadId"`
	TurnID           string `json:"turnId"`
	ReadBindingRef   string `json:"readBindingRef"`
	AssociatedAt     string `json:"associatedAt"`
}

func (a nativeAssociation) valid(now time.Time) bool {
	if a.SchemaVersion != 1 || a.Provider != "native" || !strings.HasPrefix(a.Target, "product-worker-") {
		return false
	}
	suffix := strings.TrimPrefix(a.Target, "product-worker-")
	slot, err := strconv.Atoi(suffix)
	if err != nil || slot < 1 || strconv.Itoa(slot) != suffix {
		return false
	}
	for _, value := range []string{a.WorkerUUID, a.WorkerGeneration, a.WorkspaceID, a.Root, a.ThreadID, a.TurnID, a.ReadBindingRef} {
		if !boundedText(value) {
			return false
		}
	}
	if len(a.WorkspaceID) > 256 || !filepath.IsAbs(a.Root) || len(a.ReadBindingRef) > 32 {
		return false
	}
	for _, c := range a.ReadBindingRef {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	encoded, err := json.Marshal(a)
	if err != nil || len(encoded)+1 > nativeAssociationLimit {
		return false
	}
	_, valid := sourceTime(a.AssociatedAt, now)
	return valid
}

func decodeNativeJSON(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return fmt.Errorf("native observation requires one JSON object")
	}
	return nil
}

func decodeNativeAssociation(data []byte, now time.Time) (nativeAssociation, error) {
	var association nativeAssociation
	if len(data) > nativeAssociationLimit || decodeNativeJSON(data, &association) != nil || !association.valid(now) {
		return association, fmt.Errorf("invalid public native association")
	}
	return association, nil
}

func decodeNativeActivity(data []byte, expected nativeAssociation, now time.Time) (PublishedActivity, error) {
	var sample struct {
		nativeAssociation
		Kind       string `json:"kind"`
		Status     string `json:"status"`
		ObservedAt string `json:"observedAt"`
	}
	if len(data) > 64<<10 || decodeNativeJSON(data, &sample) != nil || sample.nativeAssociation != expected || !expected.valid(now) {
		return PublishedActivity{}, fmt.Errorf("native activity response does not match public association")
	}
	if sample.Kind != "turn" || (sample.Status != "inProgress" && sample.Status != "completed" && sample.Status != "interrupted" && sample.Status != "failed") {
		return PublishedActivity{}, fmt.Errorf("unsupported native activity status")
	}
	if _, ok := sourceTime(sample.ObservedAt, now); !ok {
		return PublishedActivity{}, fmt.Errorf("invalid native activity source time")
	}
	return PublishedActivity{ActivityTarget: ActivityTarget{Provider: expected.Provider, Target: expected.Target, ThreadID: expected.ThreadID, TurnID: expected.TurnID, ReadBindingRef: expected.ReadBindingRef}, Kind: sample.Kind, Status: sample.Status, ObservedAt: sample.ObservedAt}, nil
}
