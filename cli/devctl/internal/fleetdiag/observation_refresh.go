package fleetdiag

import (
	"context"
	"errors"
	"sync"
	"time"
)

type observationProjection struct {
	value   *publication
	workers map[WorkerIdentity]bool
	native  map[string]bool
	pins    []currentWorkerBinding
}

func (s *observationProjection) replace(value *publication) *publication {
	if value == nil {
		value = s.value
	}
	value = value.withNativePins(s.pins, time.Now())
	if len(s.workers) == 0 && len(s.native) == 0 {
		s.value = value
		return value
	}
	copy := *value
	copy.workers = map[string]CurrentWorker{}
	for key, worker := range value.workers {
		if !s.workers[worker.WorkerIdentity] {
			copy.workers[key] = worker
		}
	}
	copy.nativeReads = map[string]nativeReadRecord{}
	for key, sample := range value.nativeReads {
		if !s.native[sample.scopeKey()] {
			copy.nativeReads[key] = sample
		}
	}
	copy.prepareIndex(time.Now())
	s.value = &copy
	return s.value
}

// One source coordinator owns immutable projections and serial file merges.
// Metadata and native readers settle independently; neither runs on telemetry's
// event loop. Each class has at most four managed subprocess groups.
func refreshObservations(parent context.Context, initial *publication, bindings []currentWorkerBinding, timeout, stale time.Duration, readWorker currentWorkerReader, writeWorker func(context.Context, workerUpdate) (*publication, error), readNative nativeActivityReader, writeNative func(context.Context, nativeReadUpdate) (*publication, error), emit func(*publication, error)) error {
	return refreshObservationsWithPolicy(parent, initial, bindings, timeout, stale, readWorker, writeWorker, readNative, writeNative, nil, emit)
}

func refreshObservationsWithPolicy(parent context.Context, initial *publication, bindings []currentWorkerBinding, timeout, stale time.Duration, readWorker currentWorkerReader, writeWorker func(context.Context, workerUpdate) (*publication, error), readNative nativeActivityReader, writeNative func(context.Context, nativeReadUpdate) (*publication, error), beforeRead func(context.Context, currentWorkerBinding) error, emit func(*publication, error)) error {
	ctx, cancel := context.WithCancel(parent)
	var group sync.WaitGroup
	defer func() { cancel(); group.Wait() }()
	type event struct {
		worker  *workerUpdate
		native  *nativeReadUpdate
		done    bool
		err     error
		skipped bool
	}
	events := make(chan event, 18)
	nativeSlots := make(chan struct{}, 4)
	group.Add(1)
	go func() {
		defer group.Done()
		err := observeCurrentWorkersWithPolicy(ctx, bindings, timeout, readWorker, beforeRead, func(update workerUpdate) error { events <- event{worker: &update}; return nil })
		events <- event{done: true, err: err}
	}()
	state := observationProjection{value: initial.withNativePins(bindings, time.Now()), workers: map[WorkerIdentity]bool{}, native: map[string]bool{}, pins: bindings}
	seen := map[string]bool{}
	nativePending := 0
	nativeTotal := 0
	startNative := func() {
		if readNative == nil || writeNative == nil || ctx.Err() != nil {
			return
		}
		for _, candidate := range eligibleNativeReads(state.value, bindings, time.Now(), stale) {
			row, pin := candidate.row, candidate.pin
			key := nativeReadRecord{Station: row.Station, Slot: row.Slot, RequestRef: row.RequestRef, Association: row.Association}.key()
			if seen[key] || nativeTotal >= 8 {
				continue
			}
			seen[key] = true
			nativeTotal++
			nativePending++
			group.Add(1)
			go func() {
				defer group.Done()
				if beforeRead != nil {
					if err := beforeRead(ctx, pin); err != nil {
						events <- event{native: &nativeReadUpdate{Binding: row}, skipped: true, err: err}
						return
					}
				}
				started := time.Now().UTC().Format(time.RFC3339Nano)
				var sample nativeReadRecord
				var err error
				select {
				case nativeSlots <- struct{}{}:
					started = time.Now().UTC().Format(time.RFC3339Nano)
					bounded, stop := context.WithTimeout(ctx, nativeReaderTimeout(timeout))
					sample, err = readNative(bounded, pin, row)
					stop()
					<-nativeSlots
				case <-ctx.Done():
					err = ctx.Err()
				}
				update := nativeReadUpdate{Binding: row, StaleSeconds: int(stale / time.Second), ReaderBinding: nativePinBinding(pin)}
				if err != nil {
					update.InvalidateBefore = started
				} else {
					update.Sample = &sample
				}
				events <- event{native: &update, err: err}
			}()
		}
	}
	startNative()
	workersPending := true
	var failure error
	for workersPending || nativePending > 0 {
		result := <-events
		if result.done {
			workersPending = false
			if result.err != nil {
				failure = errors.Join(failure, result.err)
			}
			continue
		}
		if result.skipped {
			if result.native != nil {
				nativePending--
			}
			if errors.Is(result.err, errPublicationCleanup) {
				failure = errors.Join(failure, result.err)
				emit(state.replace(nil), result.err)
			}
			continue
		}
		var value *publication
		var err error
		if result.worker != nil {
			update := *result.worker
			value, err = writeWorker(ctx, update)
			for _, identity := range update.Invalidations {
				state.workers[identity] = true
			}
			for _, sample := range update.Workers {
				if err == nil {
					delete(state.workers, sample.WorkerIdentity)
				} else {
					state.workers[sample.WorkerIdentity] = true
				}
			}
		} else {
			nativePending--
			update := *result.native
			value, err = writeNative(ctx, update)
			key := nativeReadScopeKey(update.Binding, update.ReaderBinding)
			if update.Sample == nil || err != nil {
				state.native[key] = true
			} else {
				delete(state.native, key)
			}
		}
		if err != nil {
			failure = errors.Join(failure, err)
		}
		if errors.Is(result.err, errPublicationCleanup) {
			failure = errors.Join(failure, result.err)
		}
		value = state.replace(value)
		emit(value, errors.Join(err, result.err))
		startNative()
	}
	return failure
}
