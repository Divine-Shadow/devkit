package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const publicationUpdateArgument = "__fleet-diagnostics-update-publication"

type workerUpdate struct {
	Workers          []CurrentWorker   `json:"workers,omitempty"`
	Invalidations    []WorkerIdentity  `json:"invalidations,omitempty"`
	InvalidateBefore string            `json:"invalidateBefore,omitempty"`
	Decisions        json.RawMessage   `json:"decisions,omitempty"`
	NativeRead       *nativeReadUpdate `json:"nativeRead,omitempty"`
}
type workerInvalidation struct {
	WorkerIdentity
	Before string `json:"before"`
}

// PublicationUpdateMain is the bounded self-helper used by both observer merges
// and the explicit Scheduler publisher. It accepts typed data, never commands.
func PublicationUpdateMain(args []string, stdin io.Reader, stdout io.Writer) (bool, int) {
	if len(args) == 0 || args[0] != publicationUpdateArgument {
		return false, 0
	}
	if len(args) != 2 {
		return true, 2
	}
	data, err := io.ReadAll(io.LimitReader(stdin, publicationLimit+1))
	if err != nil || len(data) > publicationLimit {
		return true, 1
	}
	var update workerUpdate
	if json.Unmarshal(data, &update) != nil {
		return true, 1
	}
	return true, updatePublicationFile(args[1], stdout, func(current []byte) ([]byte, error) { return mergeWorkerUpdate(current, update, time.Now()) })
}

func updatePublicationFile(path string, stdout io.Writer, merge func([]byte) ([]byte, error)) int {
	unlock, err := lockPublication(path)
	if err != nil {
		return 1
	}
	defer unlock()
	current, err := readRegularPublicationFile(path)
	if err != nil {
		return 1
	}
	merged, err := merge(current)
	if err != nil {
		return 1
	}
	if err = atomicPublicationFile(path, merged); err != nil {
		return 1
	}
	if _, err = stdout.Write(merged); err != nil {
		return 1
	}
	return 0
}

func readRegularPublicationFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("publication is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, publicationLimit+1))
	if err != nil || len(data) > publicationLimit {
		return nil, fmt.Errorf("publication is oversized")
	}
	return data, nil
}
func atomicPublicationFile(path string, data []byte) error {
	// One reserved sibling is protected by the shared lock. A killed helper can
	// leave at most this one bounded pending file, never an unbounded temp series.
	pending := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".pending")
	if err := os.Remove(pending); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(pending, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(pending)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(pending, path); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}

func mergeWorkerUpdate(data []byte, update workerUpdate, now time.Time) ([]byte, error) {
	if len(update.Workers) > 8 || len(update.Invalidations) > 8 {
		return nil, fmt.Errorf("too many worker updates")
	}
	if _, err := parsePublication(data, now); err != nil {
		return nil, err
	}
	var document map[string]json.RawMessage
	if json.Unmarshal(data, &document) != nil {
		return nil, fmt.Errorf("invalid current publication")
	}
	workers, err := decodeEntries[CurrentWorker](document["currentWorkers"])
	if err != nil {
		return nil, err
	}
	invalid := map[WorkerIdentity]bool{}
	retained, err := decodeEntries[workerInvalidation](document["workerInvalidations"])
	if err != nil {
		return nil, err
	}
	cutoffs := map[WorkerIdentity]time.Time{}
	for _, entry := range retained {
		at, ok := sourceTime(entry.Before, now)
		if !ok || !entry.valid() {
			return nil, fmt.Errorf("invalid retained worker cutoff")
		}
		if at.After(cutoffs[entry.WorkerIdentity]) {
			cutoffs[entry.WorkerIdentity] = at
		}
	}
	cutoff, cutoffOK := sourceTime(update.InvalidateBefore, now)
	if len(update.Invalidations) > 0 && !cutoffOK {
		return nil, fmt.Errorf("invalidation source cutoff required")
	}
	for _, w := range update.Invalidations {
		if !w.valid() {
			return nil, fmt.Errorf("invalid worker identity")
		}
		invalid[w] = true
		if cutoff.After(cutoffs[w]) {
			cutoffs[w] = cutoff
		}
	}
	kept := workers[:0]
	for _, w := range workers {
		at, valid := sourceTime(w.ObservedAt, now)
		if !invalid[w.WorkerIdentity] || (valid && at.After(cutoff)) {
			kept = append(kept, w)
		}
	}
	workers = kept
	for _, w := range update.Workers {
		at, ok := sourceTime(w.ObservedAt, now)
		if !ok || !w.WorkerIdentity.valid() || !boundedText(w.ReceiptRef) {
			return nil, fmt.Errorf("invalid worker observation")
		}
		if !at.After(cutoffs[w.WorkerIdentity]) {
			continue
		}
		replaced := false
		for i, old := range workers {
			if old.slotKey() != w.slotKey() {
				continue
			}
			previous, valid := sourceTime(old.ObservedAt, now)
			if valid && previous.After(at) {
				replaced = true
				break
			}
			workers[i] = w
			replaced = true
			break
		}
		if !replaced {
			workers = append(workers, w)
		}
	}
	if len(update.Decisions) > 0 {
		if _, err := parsePublication(update.Decisions, now); err != nil {
			return nil, err
		}
		var incoming map[string]json.RawMessage
		if json.Unmarshal(update.Decisions, &incoming) != nil {
			return nil, fmt.Errorf("invalid Scheduler update")
		}
		// Export order belongs to Scheduler, not worker-merge wall time. Preserve
		// it independently so an ambiguous old retry cannot roll back coverage.
		previousRaw := document["schedulerUpdatedAt"]
		if len(previousRaw) == 0 {
			previousRaw = document["generatedAt"]
		}
		var previousText, nextText string
		json.Unmarshal(previousRaw, &previousText)
		json.Unmarshal(incoming["generatedAt"], &nextText)
		previous, validPrevious := sourceTime(previousText, now)
		next, ok := sourceTime(nextText, now)
		if !ok || !validPrevious {
			return nil, fmt.Errorf("invalid Scheduler source time")
		}
		newer := next.After(previous)
		profiles, retirements, present, err := mergeProfilePublication(data, update.Decisions, now, newer)
		if err != nil {
			return nil, err
		}
		if present {
			for key := range document {
				if strings.EqualFold(key, "resourceProfiles") || strings.EqualFold(key, "resourceProfileRetirements") {
					delete(document, key)
				}
			}
			document["resourceProfiles"] = profiles
			document["resourceProfileRetirements"] = retirements
		}

		if len(document["schedulerUpdatedAt"]) == 0 {
			document["schedulerUpdatedAt"] = previousRaw
		}
		// An explicit update adds/upserts exact allocations and terminal dispositions;
		// absence never erases another current allocation or revives a withdrawal.
		oldPlacements, err := decodeEntries[PublishedPlacement](document["placements"])
		if err != nil {
			return nil, err
		}
		newPlacements, err := decodeEntries[PublishedPlacement](incoming["placements"])
		if err != nil {
			return nil, err
		}
		if !newer {
			newPlacements = nil
		}
		placements := map[string]PublishedPlacement{}
		order := []string{}
		for _, p := range append(oldPlacements, newPlacements...) {
			if !p.valid(now) {
				continue
			}
			key := p.key()
			if _, exists := placements[key]; !exists {
				order = append(order, key)
			}
			old, exists := placements[key]
			oldAt, _ := sourceTime(old.ObservedAt, now)
			newAt, _ := sourceTime(p.ObservedAt, now)
			if !exists || newAt.After(oldAt) {
				placements[key] = p
			}
		}
		joined := []PublishedPlacement{}
		for _, key := range order {
			joined = append(joined, placements[key])
		}
		if len(joined) > 512 {
			return nil, fmt.Errorf("placement scope exceeds limit")
		}
		oldWithdrawals, err := decodeEntries[PublishedWithdrawal](document["withdrawals"])
		if err != nil {
			return nil, err
		}
		newWithdrawals, err := decodeEntries[PublishedWithdrawal](incoming["withdrawals"])
		if err != nil {
			return nil, err
		}
		withdrawals := map[string]PublishedWithdrawal{}
		withdrawOrder := []string{}
		for _, w := range append(oldWithdrawals, newWithdrawals...) {
			key := w.key()
			if _, exists := withdrawals[key]; !exists {
				withdrawOrder = append(withdrawOrder, key)
			}
			old, exists := withdrawals[key]
			oldAt, _ := sourceTime(old.EffectiveAt, now)
			newAt, _ := sourceTime(w.EffectiveAt, now)
			if !exists || newAt.After(oldAt) {
				withdrawals[key] = w
			}
		}
		ended := []PublishedWithdrawal{}
		for _, key := range withdrawOrder {
			ended = append(ended, withdrawals[key])
		}
		if len(ended) > 512 {
			return nil, fmt.Errorf("withdrawal scope exceeds limit")
		}
		document["placements"], _ = json.Marshal(joined)
		document["withdrawals"], _ = json.Marshal(ended)
		if newer {
			if value, exists := incoming["coverage"]; exists {
				document["coverage"] = value
			}
			for _, field := range []string{"activities", "availability"} {
				if value, exists := incoming[field]; exists {
					merged, err := mergeTimedObservations(document[field], value, field, now)
					if err != nil {
						return nil, err
					}
					document[field] = merged
				}
			}
			document["schedulerUpdatedAt"] = incoming["generatedAt"]
		}
	}
	if len(document["schedulerUpdatedAt"]) == 0 {
		document["schedulerUpdatedAt"] = document["generatedAt"]
	}
	if len(cutoffs) > 512 {
		return nil, fmt.Errorf("worker invalidation scope exceeds limit")
	}
	retained = nil
	for identity, at := range cutoffs {
		retained = append(retained, workerInvalidation{identity, at.UTC().Format(time.RFC3339Nano)})
	}
	document["workerInvalidations"], _ = json.Marshal(retained)
	document["currentWorkers"], _ = json.Marshal(workers)
	if update.NativeRead != nil {
		if err := mergeNativeRead(document, *update.NativeRead, now); err != nil {
			return nil, err
		}
	}
	document["generatedAt"], _ = json.Marshal(now.UTC().Format(time.RFC3339Nano))
	result, err := json.Marshal(document)
	if err != nil || len(result) > publicationLimit {
		return nil, fmt.Errorf("updated publication exceeds bounds")
	}
	return result, nil
}

// Actor and fit observations are ordered at their exact source identity. A new
// export with an old row does not renew it or overwrite a newer provider read.
func mergeTimedObservations(oldRaw, newRaw json.RawMessage, field string, now time.Time) (json.RawMessage, error) {
	if field == "activities" {
		return mergeTypedObservations[PublishedActivity](oldRaw, newRaw, func(a PublishedActivity) (string, time.Time, bool) {
			at, ok := sourceTime(a.ObservedAt, now)
			return a.observationKey(), at, ok && a.valid(now)
		})
	}
	return mergeTypedObservations[PublishedFit](oldRaw, newRaw, func(f PublishedFit) (string, time.Time, bool) {
		at, ok := sourceTime(f.ObservedAt, now)
		return f.observationKey(), at, ok && f.valid(now)
	})
}
func mergeTypedObservations[T any](oldRaw, newRaw json.RawMessage, identity func(T) (string, time.Time, bool)) (json.RawMessage, error) {
	old, err := decodeEntries[T](oldRaw)
	if err != nil {
		return nil, err
	}
	next, err := decodeEntries[T](newRaw)
	if err != nil {
		return nil, err
	}
	rows := map[string]T{}
	stamps := map[string]time.Time{}
	order := []string{}
	for _, row := range append(old, next...) {
		key, at, valid := identity(row)
		if !valid {
			continue
		}
		if _, exists := rows[key]; !exists {
			order = append(order, key)
		}
		if previous, exists := stamps[key]; !exists || at.After(previous) {
			rows[key] = row
			stamps[key] = at
		}
	}
	if len(order) > 512 {
		return nil, fmt.Errorf("observation scope exceeds bounds")
	}
	result := []T{}
	for _, key := range order {
		result = append(result, rows[key])
	}
	return json.Marshal(result)
}

func updatePublication(ctx context.Context, path string, update workerUpdate) (*publication, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(update)
	if err != nil {
		return nil, err
	}
	command := exec.Command(executable, publicationUpdateArgument, path)
	command.Stdin = bytes.NewReader(data)
	result, err := readRegularBytesCommand(ctx, command)
	if err != nil {
		return nil, err
	}
	return parsePublication(result, time.Now())
}

// PublishMain is an explicit Scheduler update through the same lock/merge as the
// automatic worker observer, preventing a late metadata result losing a terminal.
func PublishMain(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 || args[0] != "publish" || !filepath.IsAbs(args[1]) {
		return cliError(stderr, "usage: devkit fleet-observations publish ABSOLUTE_JSON_INPUT")
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return cliError(stderr, "configuration unavailable")
	}
	cfg, err := LoadConfig(filepath.Join(configDir, "devkit", "fleet-diagnostics.json"))
	if err != nil || cfg.PublicationPath == "" {
		return cliError(stderr, "configured publicationPath required")
	}
	data, err := readRegularBytes(ctx, args[1])
	if err != nil {
		return cliError(stderr, "Scheduler input unavailable")
	}
	_, err = updatePublication(ctx, cfg.PublicationPath, workerUpdate{Decisions: data})
	if err != nil {
		return cliError(stderr, "Scheduler publication update failed")
	}
	fmt.Fprintln(stdout, "Scheduler publication updated; original source times retained")
	return 0
}
