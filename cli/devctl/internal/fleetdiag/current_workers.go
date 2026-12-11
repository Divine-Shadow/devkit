package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"
)

// This program is fixed by Devkit, never selected by publication data. Only the
// four nonsecret fields are returned from the root-owned guest manifest.
const currentWorkerGuestRead = `import os,json,stat,datetime
p='/etc/product-worker-auth-pool.json'
fd=os.open(p,os.O_RDONLY|os.O_NOFOLLOW)
with os.fdopen(fd) as f:
 s=os.fstat(f.fileno())
 if not stat.S_ISREG(s.st_mode) or s.st_uid!=0 or s.st_mode & 0o022: raise RuntimeError('unsafe manifest')
 d=json.load(f)
 print(json.dumps({'uuid':d['uuid'],'generation':d['generation'],'cwd':os.getcwd(),'observedAt':datetime.datetime.now(datetime.timezone.utc).isoformat()}))
`

type currentWorkerBinding struct {
	WorkerIdentity
	Root                           string `json:"root"`
	WorkspaceID                    string `json:"workspaceId"`
	NativeActivityExecutable       string `json:"nativeActivityExecutable,omitempty"`
	NativeActivityResultPath       string `json:"nativeActivityResultPath,omitempty"`
	NativeActivityNotificationPath string `json:"nativeActivityNotificationPath,omitempty"`
	ReceivingDirectory             string `json:"receivingDirectory"`
	ReceivingReceipt               string `json:"receivingReceipt"`
	Context                        struct {
		Path       string   `json:"path"`
		PrefixArgs []string `json:"prefixArgs"`
	} `json:"context"`
}

func parseCurrentWorkerBindings(data []byte, stations []Station) ([]currentWorkerBinding, error) {
	if len(data) > 64<<10 {
		return nil, fmt.Errorf("worker bindings exceed bounds")
	}
	var document struct {
		Schema   string                 `json:"schemaVersion"`
		Bindings []currentWorkerBinding `json:"bindings"`
	}
	if json.Unmarshal(data, &document) != nil || document.Schema != "environment/fleet-current-worker-bindings/v1" || len(document.Bindings) > 8 {
		return nil, fmt.Errorf("unsupported worker bindings")
	}
	known := map[string]bool{}
	for _, s := range stations {
		known[s.Name] = true
	}
	seen := map[string]bool{}
	for _, b := range document.Bindings {
		if !b.valid() || !known[b.Station] || !filepath.IsAbs(b.Root) || !validWorkerBindingTransport(b) || seen[b.slotKey()] {
			return nil, fmt.Errorf("invalid or duplicate pinned worker binding")
		}
		seen[b.slotKey()] = true
	}
	return document.Bindings, nil
}

type currentWorkerReader func(context.Context, currentWorkerBinding) (CurrentWorker, error)

func readCurrentWorker(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
	if b.NativeActivityResultPath != "" {
		return readNativeTransportWorker(ctx, b)
	}
	output, _, outcome := runConfiguredProbe(ctx, b.Context.Path, "/run/current-system/sw/bin/python3", "-c", currentWorkerGuestRead)
	if outcome == "cleanup_failed" {
		return CurrentWorker{}, errPublicationCleanup
	}
	if outcome != "verified_exit" {
		return CurrentWorker{}, fmt.Errorf("current worker read unavailable")
	}
	return decodeCurrentWorker([]byte(output), b, time.Now())
}

func decodeCurrentWorker(data []byte, b currentWorkerBinding, now time.Time) (CurrentWorker, error) {
	var guest struct {
		UUID       string `json:"uuid"`
		Generation string `json:"generation"`
		Cwd        string `json:"cwd"`
		ObservedAt string `json:"observedAt"`
	}
	if json.Unmarshal(data, &guest) != nil || guest.UUID != b.UUID || guest.Generation != b.Generation || guest.Cwd != b.Root {
		return CurrentWorker{}, fmt.Errorf("current guest identity does not match supplied binding")
	}
	if _, ok := sourceTime(guest.ObservedAt, now); !ok {
		return CurrentWorker{}, fmt.Errorf("invalid guest observation time")
	}
	return CurrentWorker{WorkerIdentity: b.WorkerIdentity, ObservedAt: guest.ObservedAt, ReceiptRef: b.ReceivingReceipt}, nil
}

// Results settle independently: a slow route cannot withhold a healthy route's
// update. The managed reader joins its subprocess group before returning.
func observeCurrentWorkers(ctx context.Context, bindings []currentWorkerBinding, timeout time.Duration, read currentWorkerReader, accept func(workerUpdate) error) error {
	return observeCurrentWorkersWithPolicy(ctx, bindings, timeout, read, nil, accept)
}

func observeCurrentWorkersWithPolicy(ctx context.Context, bindings []currentWorkerBinding, timeout time.Duration, read currentWorkerReader, beforeRead func(context.Context, currentWorkerBinding) error, accept func(workerUpdate) error) error {
	type result struct {
		binding currentWorkerBinding
		worker  CurrentWorker
		err     error
		started string
		skipped bool
	}
	results := make(chan result, len(bindings))
	slots := make(chan struct{}, 4)
	var group sync.WaitGroup
	for _, binding := range bindings {
		group.Add(1)
		go func(b currentWorkerBinding) {
			defer group.Done()
			if beforeRead != nil {
				if err := beforeRead(ctx, b); err != nil {
					results <- result{binding: b, err: err, skipped: true}
					return
				}
			}
			started := time.Now().UTC().Format(time.RFC3339Nano)
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				results <- result{binding: b, err: ctx.Err(), started: started}
				return
			}
			defer func() { <-slots }()
			started = time.Now().UTC().Format(time.RFC3339Nano)
			bounded, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			worker, err := read(bounded, b)
			results <- result{binding: b, worker: worker, err: err, started: started}
		}(binding)
	}
	go func() { group.Wait(); close(results) }()
	var failure error
	for result := range results {
		if errors.Is(result.err, errPublicationCleanup) {
			failure = errPublicationCleanup
		}
		if result.skipped {
			continue
		}
		update := workerUpdate{Workers: []CurrentWorker{result.worker}}
		if result.err != nil {
			update = workerUpdate{Invalidations: []WorkerIdentity{result.binding.WorkerIdentity}, InvalidateBefore: result.started}
		}
		if err := accept(update); err != nil {
			failure = errors.Join(failure, err)
		}
	}
	return failure
}

func automaticPublicationSource(cfg Config, stations []Station) *publicationSource {
	return automaticSelectedPublicationSource(cfg, stations, stations)
}

func automaticSelectedPublicationSource(cfg Config, inventory, stations []Station) *publicationSource {
	return automaticGuardedPublicationSource(cfg, inventory, stations, nil)
}

func automaticGuardedPublicationSource(cfg Config, inventory, stations []Station, guard *modeGuard) *publicationSource {
	selected := map[string]bool{}
	for _, station := range stations {
		selected[station.Name] = true
	}
	var beforeRead func(context.Context, currentWorkerBinding) error
	var nativeAllowed func(string) bool
	if guard != nil {
		beforeRead, nativeAllowed = guard.beforeRead, guard.nativeAllowed
	}
	return newObservationSource(cfg, inventory, observationSourceDependencies{includeStation: func(name string) bool {
		if guard != nil {
			if _, excluded := guard.excluded[name]; excluded {
				return false
			}
		}
		return selected[name]
	}, beforeRead: beforeRead, nativeAllowed: nativeAllowed, readFile: readRegularBytes, readWorker: readCurrentWorker, readNative: readNativeActivity, writeWorker: func(ctx context.Context, update workerUpdate) (*publication, error) {
		return updatePublication(ctx, cfg.PublicationPath, update)
	}, writeNative: func(ctx context.Context, update nativeReadUpdate) (*publication, error) {
		return updatePublication(ctx, cfg.PublicationPath, workerUpdate{NativeRead: &update})
	}})
}

func refreshWorkerPublication(ctx context.Context, last *publication, bindings []currentWorkerBinding, timeout time.Duration, read currentWorkerReader, write func(context.Context, workerUpdate) (*publication, error), emit func(*publication, error)) error {
	return refreshObservations(ctx, last, bindings, timeout, time.Minute, read, write, nil, nil, emit)
}
