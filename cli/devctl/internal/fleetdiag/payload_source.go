package fleetdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"sync"
	"time"

	"devkit/cli/devctl/internal/execx"
)

const payloadReadTimeout = 20 * time.Second // qualification plus bounded receiver and both managed settlements

type hostPayloadReader func(context.Context, hostPayloadBinding) (PayloadMemoryObservation, error)
type payloadSource struct {
	staleAfter time.Duration
	run        func(context.Context, func(string, Reading)) error
}

func payloadRequest(b hostPayloadBinding) []byte {
	request := map[string]string{"station": b.Station, "slot": b.Slot, "workerUuid": b.UUID, "workerGeneration": b.Generation}
	if b.ExpectedSource != "" {
		request["expectedSource"] = b.ExpectedSource
	}
	data, _ := json.Marshal(request)
	return append(data, '\n')
}
func readHostPayload(ctx context.Context, b hostPayloadBinding) (PayloadMemoryObservation, error) {
	return readHostPayloadWithQualification(ctx, b, qualifyHostReceiver)
}
func readHostPayloadWithQualification(ctx context.Context, b hostPayloadBinding, qualify func(context.Context, hostPayloadBinding) (string, error)) (PayloadMemoryObservation, error) {
	if ctx.Err() != nil {
		return unknownPayloadObservation(b, "host read cancelled before qualification"), ctx.Err()
	}
	path, err := qualify(ctx, b)
	if err != nil {
		return unknownPayloadObservation(b, "immutable fixed host receiver unqualified"), err
	}
	if ctx.Err() != nil {
		return unknownPayloadObservation(b, "host read cancelled before start"), ctx.Err()
	}
	readCtx, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	cmd := exec.Command(path) // canonical prequalified immutable object, never original mutable symlink
	cmd.Stdin = bytes.NewReader(payloadRequest(b))
	return readHostPayloadCommand(readCtx, b, cmd, time.Now)
}
func fixedHostEnvironment() []string {
	environment := []string{"LC_ALL=C", "PATH=/run/current-system/sw/bin"}
	for _, name := range []string{"HOME", "USER", "LOGNAME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS", "SSH_AUTH_SOCK"} {
		if value, ok := os.LookupEnv(name); ok {
			environment = append(environment, name+"="+value)
		}
	}
	return environment
}

type payloadCommandResult struct {
	output   []byte
	code     int
	err      error
	overflow bool
}

func capturePayloadCommand(parent context.Context, cmd *exec.Cmd) payloadCommandResult {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	output := &probeOutput{limit: 64 << 10, cancel: cancel}
	diagnostic := &probeOutput{limit: 8 << 10, cancel: cancel}
	cmd.Env = fixedHostEnvironment()
	cmd.Dir = "/"
	cmd.Stdout, cmd.Stderr = output, diagnostic
	result := execx.RunManagedCommand(ctx, execx.ManagedPolicy{TerminationGrace: time.Second}, cmd)
	if execx.IsManagedCleanupError(result.Err) {
		return payloadCommandResult{code: result.Code, err: errors.Join(result.Err, parent.Err(), errPublicationCleanup)}
	}
	return payloadCommandResult{output: output.data, code: result.Code, err: result.Err, overflow: output.overflow || diagnostic.overflow}
}
func readHostPayloadCommand(parent context.Context, b hostPayloadBinding, cmd *exec.Cmd, now func() time.Time) (PayloadMemoryObservation, error) {
	unknown := unknownPayloadObservation(b, "fixed host payload read unavailable")
	if parent.Err() != nil {
		return unknown, parent.Err()
	}
	started := now()
	run := capturePayloadCommand(parent, cmd)
	finished := now()
	if errors.Is(run.err, errPublicationCleanup) {
		return unknown, run.err
	}
	// Keep a qualified producer's typed cleanup result even alongside cancellation.
	parsed, parseErr := decodePayloadMemory(run.output, b, started, finished)
	if errors.Is(parseErr, errPublicationCleanup) {
		return unknown, errors.Join(parent.Err(), parseErr)
	}
	if parent.Err() != nil {
		return unknown, parent.Err()
	}
	if run.overflow {
		return unknown, fmt.Errorf("host payload output exceeded bounds")
	}
	if run.err != nil || run.code != 0 {
		return unknown, fmt.Errorf("fixed host payload receiver unavailable")
	}
	return parsed, parseErr
}
func unknownPayloadReading(detail string) Reading {
	r := Unknown(detail)
	r.Source = payloadMemorySource
	return r
}
func payloadSetReading(rows map[string]PayloadMemoryObservation) Reading {
	keys := make([]string, 0, len(rows))
	for key := range rows {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	set := PayloadMemorySet{Coverage: "partial"}
	hasCurrent := false
	for _, key := range keys {
		r := rows[key]
		set.Observations = append(set.Observations, r)
		hasCurrent = hasCurrent || r.State == "current" || r.State == "partial"
	}
	state := "unknown"
	if hasCurrent {
		state = "current"
	}
	return Reading{State: state, Source: payloadMemorySource, Value: set, Detail: "partial fixed host payload coverage; no assignment, admitted budget, installed entry, or Source process inferred"}
}

type payloadBindingSnapshot struct {
	once      sync.Once
	bindings  []hostPayloadBinding
	err       error
	path      string
	inventory []Station
	timeout   time.Duration
	readFile  func(context.Context, string) ([]byte, error)
}

func (s *payloadBindingSnapshot) load(parent context.Context) ([]hostPayloadBinding, error) {
	s.once.Do(func() {
		ctx, stop := context.WithTimeout(parent, s.timeout)
		defer stop()
		var data []byte
		data, s.err = s.readFile(ctx, s.path)
		if s.err == nil {
			s.bindings, s.err = parseHostPayloadBindings(data, s.inventory)
		}
	})
	return s.bindings, s.err
}
func newPayloadSource(cfg Config, inventory, selected []Station, guard *modeGuard) *payloadSource {
	if cfg.HostPayloadBindingsPath == "" {
		return nil
	}
	snapshot := &payloadBindingSnapshot{path: cfg.HostPayloadBindingsPath, inventory: inventory, timeout: time.Duration(cfg.TimeoutSeconds) * time.Second, readFile: readRegularBytes}
	if guard != nil {
		guard.unmappedPolicy = func(ctx context.Context, name string) error {
			bindings, err := snapshot.load(ctx)
			if err != nil {
				if errors.Is(err, errPublicationCleanup) {
					guard.intentCleanup.Store(true)
					return err
				}
				return fmt.Errorf("%w: fixed host collection policy unavailable", errCollectionSuppressed)
			}
			for _, b := range bindings {
				if b.Station == name && b.StationPolicy == "windows-guarded" {
					return fmt.Errorf("%w: guarded station has no Windows observation binding", errCollectionSuppressed)
				}
			}
			return ctx.Err()
		}
	}
	var allowed func(context.Context, hostPayloadBinding) error
	if guard != nil {
		allowed = guard.allowedPayload
	}
	return makeLoadedPayloadSource(selected, time.Duration(cfg.StaleSeconds)*time.Second, snapshot.load, readHostPayload, allowed)
}
func makePayloadSource(path string, inventory, selected []Station, pinTimeout, stale time.Duration, readFile func(context.Context, string) ([]byte, error), read hostPayloadReader, allowed func(context.Context, hostPayloadBinding) error) *payloadSource {
	// Test seams and callers retain fresh pins on every run. Production shares one
	// refresh-local snapshot with the normal Linux/worker/native policy guard.
	return makeLoadedPayloadSource(selected, stale, func(parent context.Context) ([]hostPayloadBinding, error) {
		ctx, stop := context.WithTimeout(parent, pinTimeout)
		defer stop()
		data, err := readFile(ctx, path)
		if err != nil {
			return nil, err
		}
		return parseHostPayloadBindings(data, inventory)
	}, read, allowed)
}
func makeLoadedPayloadSource(selected []Station, stale time.Duration, load func(context.Context) ([]hostPayloadBinding, error), read hostPayloadReader, allowed func(context.Context, hostPayloadBinding) error) *payloadSource {
	selectedNames := map[string]bool{}
	for _, s := range selected {
		selectedNames[s.Name] = true
	}
	return &payloadSource{staleAfter: stale, run: func(parent context.Context, emit func(string, Reading)) error {
		bindings, err := load(parent)
		if err != nil {
			for name := range selectedNames {
				emit(name, unknownPayloadReading("fixed host-payload bindings unavailable or invalid for this refresh"))
			}
			if errors.Is(err, errPublicationCleanup) {
				return err
			}
			return nil
		}
		rows := map[string]map[string]PayloadMemoryObservation{}
		active := []hostPayloadBinding{}
		for _, b := range bindings {
			if selectedNames[b.Station] {
				active = append(active, b)
				if rows[b.Station] == nil {
					rows[b.Station] = map[string]PayloadMemoryObservation{}
				}
				rows[b.Station][b.Slot] = unknownPayloadObservation(b, "awaiting independent fixed host payload read")
			}
		}
		for name := range selectedNames {
			if rows[name] == nil {
				emit(name, unknownPayloadReading("no fixed host payload binding in partial coverage"))
			} else {
				emit(name, payloadSetReading(rows[name]))
			}
		}
		type answer struct {
			binding     hostPayloadBinding
			observation PayloadMemoryObservation
			err         error
		}
		answers := make(chan answer, len(active))
		slots := make(chan struct{}, 4)
		ctx, cancel := context.WithCancel(parent)
		defer cancel()
		var joined sync.WaitGroup
		for _, binding := range active {
			joined.Add(1)
			go func(b hostPayloadBinding) {
				defer joined.Done()
				// Await Windows policy before starting a payload probe timer or host read.
				if allowed == nil && b.StationPolicy != "linux-only" {
					answers <- answer{b, unknownPayloadObservation(b, "Windows-only collection policy unverified"), errCollectionSuppressed}
					return
				}
				if allowed != nil {
					if err := allowed(ctx, b); err != nil {
						if errors.Is(err, errPublicationCleanup) {
							cancel()
						}
						detail := "host payload read suppressed by collection policy"
						if !errors.Is(err, errCollectionSuppressed) {
							detail = "host payload collection policy unavailable"
						}
						answers <- answer{b, unknownPayloadObservation(b, detail), err}
						return
					}
				}
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					answers <- answer{b, unknownPayloadObservation(b, "payload read cancelled before start"), ctx.Err()}
					return
				}
				defer func() { <-slots }()
				if ctx.Err() != nil {
					answers <- answer{b, unknownPayloadObservation(b, "payload read cancelled before start"), ctx.Err()}
					return
				}
				bounded, stop := context.WithTimeout(ctx, payloadReadTimeout)
				observation, err := read(bounded, b)
				stop()
				if errors.Is(err, errPublicationCleanup) {
					cancel()
				}
				if err != nil {
					observation = unknownPayloadObservation(b, "fixed host payload read unavailable or unsettled")
				}
				answers <- answer{b, observation, err}
			}(binding)
		}
		go func() { joined.Wait(); close(answers) }()
		var fatal error
		for answer := range answers {
			rows[answer.binding.Station][answer.binding.Slot] = answer.observation
			emit(answer.binding.Station, payloadSetReading(rows[answer.binding.Station]))
			if errors.Is(answer.err, errPublicationCleanup) {
				fatal = errors.Join(fatal, answer.err)
			}
		}
		return fatal
	}}
}
