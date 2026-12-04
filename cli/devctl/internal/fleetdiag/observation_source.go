package fleetdiag

import (
	"context"
	"time"
)

type observationSourceDependencies struct {
	readFile       func(context.Context, string) ([]byte, error)
	readWorker     currentWorkerReader
	writeWorker    func(context.Context, workerUpdate) (*publication, error)
	readNative     nativeActivityReader
	writeNative    func(context.Context, nativeReadUpdate) (*publication, error)
	includeStation func(string) bool
	beforeRead     func(context.Context, currentWorkerBinding) error
	nativeAllowed  func(string) bool
}

func newObservationSource(cfg Config, stations []Station, deps observationSourceDependencies) *publicationSource {
	return &publicationSource{nativeAllowed: deps.nativeAllowed, staleAfter: time.Duration(cfg.StaleSeconds) * time.Second, run: func(ctx context.Context, emit func(*publication, error)) error {
		data, err := deps.readFile(ctx, cfg.PublicationPath)
		if err != nil {
			emit(nil, err)
			return err
		}
		initial, err := parsePublication(data, time.Now())
		emit(initial, err)
		if err != nil {
			return err
		}
		// Independent Scheduler/telemetry values are already visible. Automatic
		// cached activity remains history until THIS refresh loads compatible pins.
		data, err = deps.readFile(ctx, cfg.CurrentWorkerBindingsPath)
		if err != nil {
			return err
		}
		pins, err := parseCurrentWorkerBindings(data, stations)
		if err != nil {
			return err
		}
		if deps.includeStation != nil {
			selected := make([]currentWorkerBinding, 0, len(pins))
			for _, pin := range pins {
				if deps.includeStation(pin.Station) {
					selected = append(selected, pin)
				}
			}
			pins = selected
		}
		initial = initial.withNativePins(pins, time.Now())
		emit(initial, nil)
		return refreshObservationsWithPolicy(ctx, initial, pins, time.Duration(cfg.TimeoutSeconds)*time.Second, time.Duration(cfg.StaleSeconds)*time.Second, deps.readWorker, deps.writeWorker, deps.readNative, deps.writeNative, deps.beforeRead, emit)
	}}
}
