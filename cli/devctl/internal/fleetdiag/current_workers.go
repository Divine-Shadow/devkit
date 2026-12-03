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
	Root               string `json:"root"`
	ReceivingDirectory string `json:"receivingDirectory"`
	ReceivingReceipt   string `json:"receivingReceipt"`
	Context            struct {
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
		if !b.valid() || !known[b.Station] || !filepath.IsAbs(b.Root) || !filepath.IsAbs(b.ReceivingDirectory) || b.Context.Path != filepath.Join(b.ReceivingDirectory, "context") || b.ReceivingReceipt != filepath.Join(b.ReceivingDirectory, "RECIPIENT-BINDING.json") || len(b.Context.PrefixArgs) != 0 || seen[b.slotKey()] {
			return nil, fmt.Errorf("invalid or duplicate pinned worker binding")
		}
		seen[b.slotKey()] = true
	}
	return document.Bindings, nil
}

type currentWorkerReader func(context.Context, currentWorkerBinding) (CurrentWorker, error)

func readCurrentWorker(ctx context.Context, b currentWorkerBinding) (CurrentWorker, error) {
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
	type result struct {
		binding currentWorkerBinding
		worker  CurrentWorker
		err     error
		started string
	}
	results := make(chan result, len(bindings))
	slots := make(chan struct{}, 4)
	var group sync.WaitGroup
	for _, binding := range bindings {
		group.Add(1)
		go func(b currentWorkerBinding) {
			defer group.Done()
			started := time.Now().UTC().Format(time.RFC3339Nano)
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				results <- result{binding: b, err: ctx.Err(), started: started}
				return
			}
			defer func() { <-slots }()
			bounded, stop := context.WithTimeout(ctx, timeout)
			defer stop()
			worker, err := read(bounded, b)
			results <- result{b, worker, err, started}
		}(binding)
	}
	go func() { group.Wait(); close(results) }()
	var failure error
	for result := range results {
		if errors.Is(result.err, errPublicationCleanup) {
			failure = errPublicationCleanup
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
	return &publicationSource{staleAfter: time.Duration(cfg.StaleSeconds) * time.Second, run: func(ctx context.Context, emit func(*publication, error)) error {
		initial, err := readPublication(ctx, cfg.PublicationPath)
		emit(initial, err)
		if err != nil {
			return err
		}
		data, err := readRegularBytes(ctx, cfg.CurrentWorkerBindingsPath)
		if err != nil {
			return err
		}
		bindings, err := parseCurrentWorkerBindings(data, stations)
		if err != nil {
			return err
		}
		return refreshWorkerPublication(ctx, initial, bindings, time.Duration(cfg.TimeoutSeconds)*time.Second, readCurrentWorker, func(ctx context.Context, update workerUpdate) (*publication, error) {
			return updatePublication(ctx, cfg.PublicationPath, update)
		}, emit)
	}}
}

func refreshWorkerPublication(ctx context.Context, last *publication, bindings []currentWorkerBinding, timeout time.Duration, read currentWorkerReader, write func(context.Context, workerUpdate) (*publication, error), emit func(*publication, error)) error {
	quarantined := map[WorkerIdentity]bool{}
	return observeCurrentWorkers(ctx, bindings, timeout, read, func(update workerUpdate) error {
		value, err := write(ctx, update)
		if err != nil {
			// The shared deadline can prevent persisting a failed-route invalidation.
			// Quarantine only that route in this view; retain unrelated settled results.
			for _, w := range update.Invalidations {
				quarantined[w] = true
			}
			for _, w := range update.Workers {
				quarantined[w.WorkerIdentity] = true
			}
			value = last
		} else {
			for _, w := range update.Workers {
				delete(quarantined, w.WorkerIdentity)
			}
		}
		if len(quarantined) > 0 {
			snapshot := *value
			snapshot.workers = map[string]CurrentWorker{}
			for key, w := range value.workers {
				if !quarantined[w.WorkerIdentity] {
					snapshot.workers[key] = w
				}
			}
			snapshot.prepareIndex(time.Now())
			value = &snapshot
		}
		last = value
		emit(value, err)
		return err
	})
}
