// Package fleetdiag builds an observational fleet view. It never grants capacity.
package fleetdiag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

type Station struct {
	Name         string `json:"name"`
	Host         string `json:"worker_tail_ip"`
	User         string `json:"worker_user"`
	Hostname     string `json:"expected_hostname"`
	Identity     string `json:"ssh_identity"`
	Alias        string `json:"worker_alias"`
	HostKeyAlias string `json:"host_key_alias,omitempty"`
}

type Reading struct {
	resourceStaleAfter time.Duration
	State              string     `json:"state"`
	Source             string     `json:"source,omitempty"`
	SampledAt          *time.Time `json:"sampledAt,omitempty"`
	Detail             string     `json:"detail,omitempty"`
	Value              any        `json:"value,omitempty"`
	ObservedAt         *time.Time `json:"observedAt,omitempty"`
	VerifiedAt         *time.Time `json:"verifiedAt,omitempty"`
	Endpoint           string     `json:"endpoint,omitempty"`
	Outcome            string     `json:"outcome,omitempty"`
	HostKeyAlias       string     `json:"hostKeyAlias,omitempty"`
}

type Row struct {
	Name              string  `json:"name"`
	Reachability      Reading `json:"reachability"`
	HostObservation   Reading `json:"hostObservation"`
	WSLObservation    Reading `json:"wslObservation"`
	ModeIntent        Reading `json:"modeIntent"`
	RestartInhibition Reading `json:"restartInhibition"`
	CollectionPolicy  Reading `json:"collectionPolicy"`
	ConfiguredSSH     Reading `json:"configuredSsh"`
	Availability      Reading `json:"availability"`
	Memory            Reading `json:"memory"`
	Disk              Reading `json:"disk"`
	Assignments       Reading `json:"assignments"`
	Activity          Reading `json:"activity"`
	SourceProcess     Reading `json:"sourceProcess"`
	WindowsResources  Reading `json:"windowsResources"`
	ResourceProfiles  Reading `json:"resourceProfiles"`
	PayloadMemory     Reading `json:"payloadMemory"`
}

type View struct {
	RefreshedAt time.Time `json:"refreshedAt"`
	Complete    bool      `json:"complete"`
	Stations    []Row     `json:"stations"`
}

// Existing stream consumers see the original row shape until the optional
// profile source is explicitly published after reader adoption.
func (r Row) MarshalJSON() ([]byte, error) {
	type plain Row
	var profiles *Reading
	var payload *Reading
	if r.PayloadMemory.Source != "" || r.PayloadMemory.Value != nil {
		payload = &r.PayloadMemory
	}
	if r.ResourceProfiles.Source != "" || r.ResourceProfiles.Value != nil {
		profiles = &r.ResourceProfiles
	}
	return json.Marshal(struct {
		plain
		Profiles *Reading `json:"resourceProfiles,omitempty"`
		Payload  *Reading `json:"payloadMemory,omitempty"`
	}{plain(r), profiles, payload})
}

func Unknown(detail string) Reading { return Reading{State: "unknown", Detail: detail} }

func emptyRow(name string) Row {
	row := Row{Name: name, Reachability: Unknown("awaiting sample"),
		HostObservation:   Unknown("no maintained host-observation adapter bound"),
		WSLObservation:    Unknown("no maintained WSL-observation adapter bound"),
		ModeIntent:        Unknown("no maintained recorded-mode adapter bound"),
		RestartInhibition: Unknown("no maintained restart-inhibition observation bound"),
		CollectionPolicy:  Unknown("awaiting collection policy"),
		ConfiguredSSH:     Unknown("awaiting configured Linux SSH probe"),
		Availability:      Unknown("no maintained placement-availability producer bound"),
		Memory:            Unknown("awaiting sample"), Disk: Unknown("awaiting sample"),
		Assignments: Unknown("no aggregate Beads station-assignment contract supplied"),
		Activity:    Unknown("App thread status has no supplied station mapping or CLI adapter")}
	row.SourceProcess = Unknown("no maintained Source/process adapter supplied; native activity is independently scoped to its exact provider/thread/turn")
	row.WindowsResources = Unknown("no maintained Windows resource adapter bound")
	row.ResourceProfiles = Unknown("no public Scheduler resource-profile source bound")
	row.PayloadMemory = Unknown("no qualified fixed host payload-memory reader bound")
	row.Reachability.Source = "SSH hostname-bound Linux observation"
	row.ConfiguredSSH.Source = "configured Linux SSH probe"
	row.ConfiguredSSH.Outcome = "pending"
	row.Memory.Source = "Linux /proc/meminfo and /proc/pressure/memory"
	row.Disk.Source = "Linux df -Pk /"
	return row
}

// LoadInventory consumes the existing Management inventory v1, including unresolved
// controllers. Historical route/state/last_seen annotations are not live readings.
func LoadInventory(r io.Reader) ([]Station, error) {
	var wire struct {
		Version     int       `json:"version"`
		Stations    []Station `json:"stations"`
		Controllers map[string]struct {
			Host         string `json:"tailscale_ip"`
			User         string `json:"ssh_user"`
			Alias        string `json:"worker_alias"`
			Hostname     string `json:"expected_hostname"`
			Identity     string `json:"ssh_identity"`
			HostKeyAlias string `json:"host_key_alias"`
		} `json:"controllers"`
	}
	d := json.NewDecoder(io.LimitReader(r, 2<<20))
	if err := d.Decode(&wire); err != nil {
		return nil, err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("inventory must contain one JSON value")
	}
	if wire.Version != 1 {
		return nil, fmt.Errorf("inventory version 1 required")
	}
	stations := wire.Stations
	for name, c := range wire.Controllers {
		stations = append(stations, Station{Name: name, Host: c.Host, User: c.User, Alias: c.Alias, Hostname: c.Hostname, Identity: c.Identity, HostKeyAlias: c.HostKeyAlias})
	}
	if len(stations) == 0 || len(stations) > 128 {
		return nil, fmt.Errorf("inventory needs 1..128 stations/controllers")
	}
	seen := map[string]bool{}
	for _, s := range stations {
		if !safeName(s.Name) || seen[s.Name] {
			return nil, fmt.Errorf("invalid or duplicate station name")
		}
		seen[s.Name] = true
	}
	sort.Slice(stations, func(i, j int) bool { return stations[i].Name < stations[j].Name })
	return stations, nil
}

func safeName(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

type Collector func(context.Context, Station) Row

// Collect emits an initial full view, then a full view on each completed station.
// Slow stations cannot delay fast results. All workers share the enclosing deadline;
// adapters must settle their subprocesses when that context is cancelled.
func Collect(ctx context.Context, stations []Station, fetch Collector, now func() time.Time, emit func(View) error) error {
	return collect(ctx, stations, fetch, now, emit, nil)
}
func collect(ctx context.Context, stations []Station, fetch Collector, now func() time.Time, emit func(View) error, source *publicationSource) error {
	return collectSources(ctx, stations, fetch, now, emit, source, nil)
}
func collectSources(ctx context.Context, stations []Station, fetch Collector, now func() time.Time, emit func(View) error, source *publicationSource, payload *payloadSource) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rows := make([]Row, len(stations))
	for i, s := range stations {
		rows[i] = emptyRow(s.Name)
		rows[i].ConfiguredSSH.Endpoint = s.Host
	}
	type publicationResult struct {
		value *publication
		err   error
		done  bool
	}
	var projection *publication
	var publicationErr error
	var publicationFatal error
	var payloadFatal error
	payloadPending := payload != nil
	payloadReadings := map[string]Reading{}
	if payload != nil {
		for _, station := range stations {
			payloadReadings[station.Name] = unknownPayloadReading("awaiting bounded fixed host payload bindings")
		}
	}
	type payloadResult struct {
		station string
		reading Reading
		err     error
		done    bool
	}
	payloadAnswers := make(chan payloadResult, len(stations)+9)
	var payloadSettled sync.WaitGroup
	publicationPending := source != nil
	// Initial, verified-pin projection, eight metadata/eight native updates, terminal.
	publicationAnswers := make(chan publicationResult, 19)
	var publicationSettled sync.WaitGroup
	publish := func(complete bool) error {
		view := View{RefreshedAt: now().UTC(), Complete: complete && publicationFatal == nil && payloadFatal == nil, Stations: append([]Row(nil), rows...)}
		for i := range view.Stations {
			view.Stations[i].WindowsResources = ageWindowsResourceReading(view.Stations[i].WindowsResources, view.RefreshedAt)
			if payload != nil {
				view.Stations[i].PayloadMemory = agePayloadMemory(payloadReadings[view.Stations[i].Name], view.RefreshedAt, payload.staleAfter)
			}
		}
		if source != nil {
			if publicationPending && projection == nil && publicationErr == nil {
				publicationErr = fmt.Errorf("awaiting bounded observation publication")
			}
			return publicationEmitterWithPolicy(emit, projection, publicationErr, source.staleAfter, source.nativeAllowed)(view)
		}
		return emit(view)
	}
	if err := publish(false); err != nil {
		return err
	}
	if source != nil {
		publicationSettled.Add(1)
		go func() {
			defer publicationSettled.Done()
			if source.run != nil {
				err := source.run(ctx, func(p *publication, err error) { publicationAnswers <- publicationResult{value: p, err: err} })
				publicationAnswers <- publicationResult{err: err, done: true}
			} else {
				p, err := source.read(ctx)
				publicationAnswers <- publicationResult{value: p, err: err, done: true}
			}
		}()
	}
	if payload != nil {
		payloadSettled.Add(1)
		go func() {
			defer payloadSettled.Done()
			err := payload.run(ctx, func(station string, reading Reading) {
				payloadAnswers <- payloadResult{station: station, reading: reading}
			})
			payloadAnswers <- payloadResult{err: err, done: true}
		}()
	}
	defer func() { cancel(); publicationSettled.Wait(); payloadSettled.Wait() }()
	acceptPayload := func(result payloadResult) {
		if _, known := payloadReadings[result.station]; known && result.station != "" {
			payloadReadings[result.station] = result.reading
		}
		if errors.Is(result.err, errPublicationCleanup) {
			payloadFatal = errors.Join(payloadFatal, result.err)
			cancel()
		}
		if result.done {
			payloadPending = false
		}
	}
	acceptPublication := func(result publicationResult) {
		if result.value != nil {
			projection, publicationErr = result.value, nil
		} else if result.err != nil && projection == nil {
			publicationErr = result.err
		}
		if errors.Is(result.err, errPublicationCleanup) {
			publicationFatal = result.err
		}
		if result.done {
			publicationPending = false
		}
	}
	type result struct {
		index int
		row   Row
	}
	answers := make(chan result, len(stations))
	jobs := make(chan int)
	workers := len(stations)
	if workers > 8 {
		workers = 8
	}
	var settled sync.WaitGroup
	settled.Add(workers)
	defer func() { cancel(); settled.Wait() }()
	for w := 0; w < workers; w++ {
		go func() {
			defer settled.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				row := fetch(ctx, stations[i])
				row.Name = stations[i].Name
				answers <- result{i, row}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for i := range stations {
			select {
			case jobs <- i:
			case <-ctx.Done():
				return
			}
		}
	}()
	for left := len(stations); left > 0 || publicationPending || payloadPending; {
		select {
		case a := <-answers:
			rows[a.index] = a.row
			left--
			if left == 0 && !publicationPending && !payloadPending {
				cancel()
				settled.Wait()
			}
			if err := publish(left == 0 && !publicationPending && !payloadPending); err != nil {
				return err
			}
		case result := <-publicationAnswers:
			acceptPublication(result)
			if !publicationPending {
				publicationSettled.Wait()
			}
			if left == 0 && !publicationPending && !payloadPending {
				cancel()
				settled.Wait()
			}
			if err := publish(left == 0 && !publicationPending && !payloadPending); err != nil {
				return err
			}
		case result := <-payloadAnswers:
			acceptPayload(result)
			if !payloadPending {
				payloadSettled.Wait()
			}
			if left == 0 && !publicationPending && !payloadPending {
				cancel()
				settled.Wait()
			}
			if err := publish(left == 0 && !publicationPending && !payloadPending); err != nil {
				return err
			}
		case <-ctx.Done():
			cancel()
			settled.Wait()
			publicationSettled.Wait()
			payloadSettled.Wait()
			for len(payloadAnswers) > 0 {
				acceptPayload(<-payloadAnswers)
			}
			payloadPending = false
			for len(publicationAnswers) > 0 {
				acceptPublication(<-publicationAnswers)
			}
			publicationPending = false
			for len(answers) > 0 {
				a := <-answers
				rows[a.index] = a.row
			}
			for i := range rows {
				if rows[i].Reachability.Detail == "awaiting sample" {
					rows[i].Reachability.Detail = "collection deadline or cancellation"
					rows[i].ConfiguredSSH.Detail = "collection deadline or cancellation before probe result"
					rows[i].ConfiguredSSH.Outcome = "cancelled"
					observed := now().UTC()
					rows[i].ConfiguredSSH.ObservedAt = &observed
				}
			}
			if err := publish(true); err != nil {
				return err
			}
			if fatal := errors.Join(publicationFatal, payloadFatal); fatal != nil {
				return fatal
			}
			return ctx.Err()
		}
	}
	if fatal := errors.Join(publicationFatal, payloadFatal); fatal != nil {
		return fatal
	}
	return nil
}
