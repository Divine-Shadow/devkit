package fleetdiag

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"
)

// The new branch reads the already received PUBLIC result of the existing
// owner-operated transport. It cannot select an executable or invoke the route.
// Legacy fixed contexts and their receipt geometry remain exactly as before.
func validWorkerBindingTransport(b currentWorkerBinding) bool {
	if b.NativeActivityResultPath == "" && b.NativeActivityNotificationPath == "" {
		return filepath.IsAbs(b.ReceivingDirectory) && b.Context.Path == filepath.Join(b.ReceivingDirectory, "context") && b.ReceivingReceipt == filepath.Join(b.ReceivingDirectory, "RECIPIENT-BINDING.json") && len(b.Context.PrefixArgs) == 0
	}
	return canonicalPublicObservationPath(b.NativeActivityResultPath) && canonicalPublicObservationPath(b.NativeActivityNotificationPath) && canonicalPublicObservationPath(b.ReceivingReceipt) && b.NativeActivityResultPath != b.NativeActivityNotificationPath && b.ReceivingDirectory == "" && b.Context.Path == "" && len(b.Context.PrefixArgs) == 0 && boundedText(b.WorkspaceID) && validNativeExecutable(b.NativeActivityExecutable)
}

func canonicalPublicObservationPath(p string) bool {
	return boundedText(p) && filepath.IsAbs(p) && filepath.Clean(p) == p && p != "/"
}

func readNativeTransportResultUsing(ctx context.Context, pin currentWorkerBinding, read func(context.Context, string) ([]byte, error)) (nativeAssociation, []byte, error) {
	notification, err := read(ctx, pin.NativeActivityNotificationPath)
	if err != nil {
		return nativeAssociation{}, nil, fmt.Errorf("public native notification unavailable: %w", err)
	}
	association, _, err := decodeNativeActivityNotification(notification, time.Now())
	if err != nil {
		return nativeAssociation{}, nil, err
	}
	if association.WorkerUUID != pin.UUID || association.WorkerGeneration != pin.Generation || association.Root != pin.Root || association.WorkspaceID != pin.WorkspaceID {
		return nativeAssociation{}, nil, fmt.Errorf("public native notification does not match configured worker")
	}
	result, err := read(ctx, pin.NativeActivityResultPath)
	if err != nil {
		return nativeAssociation{}, nil, fmt.Errorf("public native transport result unavailable: %w", err)
	}
	return association, result, nil
}

func readNativeTransportWorker(ctx context.Context, pin currentWorkerBinding) (CurrentWorker, error) {
	return readNativeTransportWorkerUsing(ctx, pin, readNativePublicBytes)
}

func readNativeTransportWorkerUsing(ctx context.Context, pin currentWorkerBinding, read func(context.Context, string) ([]byte, error)) (CurrentWorker, error) {
	association, result, err := readNativeTransportResultUsing(ctx, pin, read)
	if err != nil {
		return CurrentWorker{}, err
	}
	// Require the full successful native observation as well as the transport's
	// exact worker tuple. Unavailable native results conservatively supply no
	// refreshed worker observation through this branch.
	if _, err = decodeNativeTransportActivity(result, association, time.Now()); err != nil {
		return CurrentWorker{}, err
	}
	var envelope struct {
		NativeLinuxSampleAt string `json:"nativeLinuxSampleAt"`
	}
	if json.Unmarshal(result, &envelope) != nil {
		return CurrentWorker{}, fmt.Errorf("invalid public worker sample")
	}
	if _, ok := sourceTime(envelope.NativeLinuxSampleAt, time.Now()); !ok {
		return CurrentWorker{}, fmt.Errorf("public worker sample has no valid source time")
	}
	return CurrentWorker{WorkerIdentity: pin.WorkerIdentity, ObservedAt: envelope.NativeLinuxSampleAt, ReceiptRef: pin.ReceivingReceipt}, nil
}

func readNativeTransportObservation(ctx context.Context, pin currentWorkerBinding, row nativeBindingRow) (nativeReadRecord, error) {
	return readNativeTransportObservationUsing(ctx, pin, row, readNativePublicBytes)
}

func readNativeTransportObservationUsing(ctx context.Context, pin currentWorkerBinding, row nativeBindingRow, read func(context.Context, string) ([]byte, error)) (nativeReadRecord, error) {
	association, result, err := readNativeTransportResultUsing(ctx, pin, read)
	if err != nil {
		return nativeReadRecord{}, err
	}
	if association != row.Association {
		return nativeReadRecord{}, fmt.Errorf("public notification differs from active native binding")
	}
	sample, err := decodeNativeTransportActivity(result, association, time.Now())
	if err != nil {
		return nativeReadRecord{}, err
	}
	return nativeReadRecord{Station: row.Station, Slot: row.Slot, RequestRef: row.RequestRef, Association: association, Kind: sample.Kind, Status: sample.Status, ObservedAt: sample.ObservedAt, ReaderBinding: nativePinBinding(pin)}, nil
}
