package fleetdiag

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"
)

const payloadMemorySource = "Environment fixed host payload-cgroup observation"
const payloadMemorySchema = "environment/product-worker-payload-memory/v1"

// These bindings are configured independently of the public publication and of
// guest execution contexts. ReaderPath names an already qualified fixed HOST
// receiver. The consumer supplies no argv, command, socket or cgroup path.
type hostPayloadBinding struct {
	WorkerIdentity
	ExpectedSource      string `json:"expectedSource,omitempty"`
	ProducerSHA256      string `json:"producerSha256"`
	ReceiverSHA256      string `json:"receiverSha256"`
	StationPolicy       string `json:"stationPolicy"`
	ReaderPath          string `json:"readerPath"`
	ReceivingReceiptRef string `json:"receivingReceiptRef"`
}

func payloadUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, c := range value {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
		} else if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}
func payloadStation(name string) bool {
	if !safeName(name) {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}
func payloadSlot(slot string) bool { return slot == "1" || slot == "2" || slot == "3" || slot == "4" }
func parseHostPayloadBindings(data []byte, stations []Station) ([]hostPayloadBinding, error) {
	var wire struct {
		Schema   string               `json:"schemaVersion"`
		Bindings []hostPayloadBinding `json:"bindings"`
	}
	if len(data) > 64<<10 || profileJSONUnique(data) != nil {
		return nil, fmt.Errorf("invalid host-payload bindings")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || wire.Schema != "devkit/fleet-host-payload-bindings/v1" || wire.Bindings == nil || len(wire.Bindings) > 8 {
		return nil, fmt.Errorf("unsupported host-payload bindings")
	}
	known := map[string]bool{}
	for _, s := range stations {
		known[s.Name] = true
	}
	seen := map[string]bool{}
	for _, b := range wire.Bindings {
		if !b.valid() || !payloadStation(b.Station) || !payloadSlot(b.Slot) || !payloadUUID(b.UUID) || !payloadUUID(b.Generation) || !known[b.Station] || !filepath.IsAbs(b.ReaderPath) || !immutableReceiverPath(b.ReaderPath) || !boundedText(b.ReaderPath) || !profileHex(b.ProducerSHA256, 64) || !profileHex(b.ReceiverSHA256, 64) || (b.StationPolicy != "windows-guarded" && b.StationPolicy != "linux-only") || !boundedText(b.ReceivingReceiptRef) || len(b.ExpectedSource) > 512 || strings.IndexFunc(b.ExpectedSource, func(r rune) bool { return r < 32 || r == 127 }) >= 0 || seen[b.slotKey()] {
			return nil, fmt.Errorf("invalid or duplicate fixed host-payload binding")
		}
		seen[b.slotKey()] = true
	}
	return wire.Bindings, nil
}

type PayloadNumber struct {
	Supported bool    `json:"supported"`
	Value     *uint64 `json:"value"`
	Kind      string  `json:"kind"`
	Reason    string  `json:"reason,omitempty"`
}

func payloadReason(reason string) string {
	switch reason {
	case "not-observed", "field-absent", "kernel-or-controller-field-absent", "host-read-permission-unavailable":
		return reason
	}
	return "unsupported or invalid fact"
}
func unknownPayloadNumber() PayloadNumber {
	return PayloadNumber{Kind: "unknown", Reason: "unsupported or invalid counter"}
}
func (n PayloadNumber) normalize(limit bool) PayloadNumber {
	if !n.Supported {
		n.Value = nil
		n.Kind = "unknown"
		n.Reason = payloadReason(n.Reason)
		return n
	}
	if n.Kind == "unbounded" && limit && n.Value == nil {
		n.Reason = ""
		return n
	}
	expected := "value"
	if limit {
		expected = "finite"
	}
	if n.Kind != expected || n.Value == nil {
		return unknownPayloadNumber()
	}
	n.Reason = ""
	return n
}

type PayloadPressureValue struct {
	Avg10             float64 `json:"avg10"`
	Avg60             float64 `json:"avg60"`
	Avg300            float64 `json:"avg300"`
	TotalMicroseconds uint64  `json:"totalMicroseconds"`
}
type PayloadPressure struct {
	Supported bool                  `json:"supported"`
	Value     *PayloadPressureValue `json:"value"`
	Kind      string                `json:"kind"`
	Reason    string                `json:"reason,omitempty"`
}

// Decode each pressure row independently. Missing/null components are not
// measured zero and must not discard unrelated pressure or memory facts.
func (p *PayloadPressure) UnmarshalJSON(data []byte) error {
	*p = PayloadPressure{Kind: "unknown", Reason: "pressure not observed or invalid"}
	var wire struct {
		Supported bool            `json:"supported"`
		Value     json.RawMessage `json:"value"`
		Kind      string          `json:"kind"`
		Reason    string          `json:"reason,omitempty"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&wire) != nil {
		return nil
	}
	if !wire.Supported || wire.Kind != "value" {
		p.Reason = payloadReason(wire.Reason)
		return nil
	}
	var value struct {
		Avg10  *float64 `json:"avg10"`
		Avg60  *float64 `json:"avg60"`
		Avg300 *float64 `json:"avg300"`
		Total  *uint64  `json:"totalMicroseconds"`
	}
	decoder = json.NewDecoder(bytes.NewReader(wire.Value))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || value.Avg10 == nil || value.Avg60 == nil || value.Avg300 == nil || value.Total == nil {
		return nil
	}
	*p = PayloadPressure{Supported: true, Kind: "value", Value: &PayloadPressureValue{Avg10: *value.Avg10, Avg60: *value.Avg60, Avg300: *value.Avg300, TotalMicroseconds: *value.Total}}
	return nil
}

func (p PayloadPressure) normalize() PayloadPressure {
	if p.Supported && p.Kind == "value" && p.Value != nil {
		valid := true
		for _, n := range []float64{p.Value.Avg10, p.Value.Avg60, p.Value.Avg300} {
			valid = valid && !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 0
		}
		if valid {
			p.Reason = ""
			return p
		}
	}
	return PayloadPressure{Kind: "unknown", Reason: "pressure not observed or invalid"}
}

type payloadFieldSupport struct {
	Supported bool   `json:"supported"`
	Reason    string `json:"reason,omitempty"`
}
type PayloadCounters struct {
	CurrentBytes     PayloadNumber                  `json:"currentBytes"`
	MaxBytes         PayloadNumber                  `json:"maxBytes"`
	AnonBytes        PayloadNumber                  `json:"anonBytes"`
	FileBytes        PayloadNumber                  `json:"fileBytes"`
	KernelBytes      PayloadNumber                  `json:"kernelBytes"`
	SwapCurrentBytes PayloadNumber                  `json:"swapCurrentBytes"`
	SwapMaxBytes     PayloadNumber                  `json:"swapMaxBytes"`
	Events           json.RawMessage                `json:"events,omitempty"`
	EventCounters    map[string]PayloadNumber       `json:"eventCounters"`
	MemoryPressure   map[string]PayloadPressure     `json:"memoryPressure"`
	FieldSupport     map[string]payloadFieldSupport `json:"fieldSupport,omitempty"`
}

func (c PayloadCounters) normalize() PayloadCounters {
	c.CurrentBytes = c.CurrentBytes.normalize(false)
	c.MaxBytes = c.MaxBytes.normalize(true)
	c.AnonBytes = c.AnonBytes.normalize(false)
	c.FileBytes = c.FileBytes.normalize(false)
	c.KernelBytes = c.KernelBytes.normalize(false)
	c.SwapCurrentBytes = c.SwapCurrentBytes.normalize(false)
	c.SwapMaxBytes = c.SwapMaxBytes.normalize(true)
	events := map[string]PayloadNumber{}
	for _, name := range []string{"low", "high", "max", "oom", "oom_kill", "oom_group_kill"} {
		events[name] = c.EventCounters[name].normalize(false)
	}
	c.EventCounters = events
	pressure := map[string]PayloadPressure{}
	for _, name := range []string{"some", "full"} {
		pressure[name] = c.MemoryPressure[name].normalize()
	}
	c.MemoryPressure = pressure

	supported := func(file string) bool { return c.FieldSupport[file].Supported }
	if !supported("memory.current") {
		c.CurrentBytes = unknownPayloadNumber()
	}
	if !supported("memory.max") {
		c.MaxBytes = unknownPayloadNumber()
	}
	if !supported("memory.stat") {
		c.AnonBytes = unknownPayloadNumber()
		c.FileBytes = unknownPayloadNumber()
		c.KernelBytes = unknownPayloadNumber()
	}
	if !supported("memory.swap.current") {
		c.SwapCurrentBytes = unknownPayloadNumber()
	}
	if !supported("memory.swap.max") {
		c.SwapMaxBytes = unknownPayloadNumber()
	}
	var rawEvents struct {
		Supported bool                       `json:"supported"`
		Kind      string                     `json:"kind"`
		Value     map[string]json.RawMessage `json:"value"`
		Reason    string                     `json:"reason,omitempty"`
	}
	eventFile := supported("memory.events") && json.Unmarshal(c.Events, &rawEvents) == nil && rawEvents.Supported && rawEvents.Kind == "value" && rawEvents.Value != nil
	for name, fact := range c.EventCounters {
		raw, present := rawEvents.Value[name]
		var value *uint64
		validValue := present && json.Unmarshal(raw, &value) == nil && value != nil
		if !eventFile || !validValue || fact.Value == nil || *fact.Value != *value {
			c.EventCounters[name] = unknownPayloadNumber()
		}
	}
	if !supported("memory.pressure") {
		for _, name := range []string{"some", "full"} {
			c.MemoryPressure[name] = PayloadPressure{Kind: "unknown", Reason: "pressure file not observed"}
		}
	}
	// The normalized named event facts are the public numeric projection. Raw
	// kernel maps and diagnostic strings cannot override these independent facts.
	c.Events = nil
	c.FieldSupport = nil
	return c
}

type payloadBindingEcho struct {
	Status           string             `json:"status"`
	WorkerUUID       string             `json:"workerUuid"`
	WorkerGeneration string             `json:"workerGeneration"`
	Source           *string            `json:"source"`
	ResourceClass    map[string]*string `json:"resourceClass"`
}
type payloadMemoryWire struct {
	Schema   string `json:"schemaVersion"`
	Producer struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
	} `json:"producer"`
	ObservationStartedAt string             `json:"observationStartedAt"`
	ObservedAt           string             `json:"observedAt"`
	ReadOnly             bool               `json:"readOnly"`
	Station              string             `json:"station"`
	Slot                 string             `json:"slot"`
	Status               string             `json:"status"`
	Binding              payloadBindingEcho `json:"binding"`
	PayloadPath          string             `json:"payloadPath"`
	PayloadIdentity      struct {
		Device *uint64 `json:"device"`
		Inode  *uint64 `json:"inode"`
	} `json:"payloadIdentity"`
	Counters              *PayloadCounters `json:"counters"`
	PrePostBindingMatched bool             `json:"prePostBindingMatched"`
	InstalledEntry        json.RawMessage  `json:"installedEntry"`
	Consistency           string           `json:"consistency"`
	ErrorCode             string           `json:"errorCode,omitempty"`
}
type PayloadMemoryObservation struct {
	WorkerIdentity
	State               string             `json:"state"`
	ObservedAt          *time.Time         `json:"observedAt,omitempty"`
	VerifiedAt          *time.Time         `json:"verifiedAt,omitempty"`
	ProducerSHA256      string             `json:"producerSha256"`
	ReceivingReceiptRef string             `json:"receivingReceiptRef"`
	RootfsSource        *string            `json:"rootfsSource,omitempty"`
	ConfiguredLimits    map[string]*string `json:"configuredLimits,omitempty"`
	PayloadIdentity     struct {
		Device uint64 `json:"device"`
		Inode  uint64 `json:"inode"`
	} `json:"payloadIdentity"`
	Counters       *PayloadCounters `json:"counters,omitempty"`
	InstalledEntry Reading          `json:"installedEntry"`
	Detail         string           `json:"detail,omitempty"`
}
type PayloadMemorySet struct {
	Coverage     string                     `json:"coverage"`
	Observations []PayloadMemoryObservation `json:"observations"`
}

func unknownPayloadObservation(b hostPayloadBinding, detail string) PayloadMemoryObservation {
	return PayloadMemoryObservation{WorkerIdentity: b.WorkerIdentity, State: "unknown", ProducerSHA256: b.ProducerSHA256, ReceivingReceiptRef: b.ReceivingReceiptRef, InstalledEntry: Unknown("host payload reader does not observe an installed entry or Source process"), Detail: detail}
}
func decodePayloadMemory(data []byte, b hostPayloadBinding, started, finished time.Time) (PayloadMemoryObservation, error) {
	result := unknownPayloadObservation(b, "fixed host payload observation unavailable")
	var wire payloadMemoryWire
	if len(data) > 64<<10 || profileJSONUnique(data) != nil {
		return result, fmt.Errorf("invalid host payload observation")
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&wire) != nil || wire.Schema != payloadMemorySchema || !wire.ReadOnly || wire.Producer.Name != "fixed-incus-payload-memory-reader" || !profileHex(wire.Producer.SHA256, 64) || !strings.EqualFold(wire.Producer.SHA256, b.ProducerSHA256) {
		return result, fmt.Errorf("unqualified host payload producer")
	}
	// An actual qualified producer's unsettled child takes precedence over a
	// simultaneous invalid/expired sample or enclosing collection deadline.
	if wire.ErrorCode == "incus-query-child-not-reaped" {
		return result, errPublicationCleanup
	}
	at, ok := sourceTime(wire.ObservedAt, finished)
	begin, valid := sourceTime(wire.ObservationStartedAt, finished)
	if !ok || !valid || at.Before(begin) || begin.Before(started.Add(-5*time.Second)) || at.After(finished.Add(5*time.Second)) {
		return result, fmt.Errorf("invalid host payload source time")
	}
	if wire.Station != b.Station || wire.Slot != b.Slot {
		return result, fmt.Errorf("host payload receiving scope mismatch")
	}
	if wire.Status == "unavailable" {
		return result, fmt.Errorf("fixed host payload observation unavailable")
	}
	if wire.ErrorCode != "" || (wire.Status != "observed" && wire.Status != "partial") || !wire.PrePostBindingMatched || wire.Counters == nil || wire.Binding.Status != "Running" || wire.Binding.WorkerUUID != b.UUID || wire.Binding.WorkerGeneration != b.Generation || wire.PayloadIdentity.Device == nil || wire.PayloadIdentity.Inode == nil || *wire.PayloadIdentity.Inode == 0 || wire.PayloadPath != "/sys/fs/cgroup/lxc.payload.product-workers_product-worker-"+b.Slot {
		return result, fmt.Errorf("host payload incarnation or named payload identity unverified")
	}
	if b.ExpectedSource != "" && (wire.Binding.Source == nil || *wire.Binding.Source != b.ExpectedSource) {
		return result, fmt.Errorf("host payload rootfs source mismatch")
	}
	if wire.Binding.Source != nil && (!boundedText(*wire.Binding.Source) || len(*wire.Binding.Source) > 512) {
		return result, fmt.Errorf("invalid payload source binding")
	}
	limits := map[string]*string{}
	for _, name := range []string{"limits.memory", "limits.memory.swap", "limits.cpu"} {
		v := wire.Binding.ResourceClass[name]
		if v != nil && (!boundedText(*v) || len(*v) > 512) {
			return result, fmt.Errorf("invalid configured payload limit")
		}
		limits[name] = v
	}
	result.State = "current"
	if wire.Status == "partial" {
		result.State = "partial"
	}
	result.ObservedAt = &at
	result.VerifiedAt = &finished
	result.PayloadIdentity.Device = *wire.PayloadIdentity.Device
	result.PayloadIdentity.Inode = *wire.PayloadIdentity.Inode
	result.RootfsSource = wire.Binding.Source
	result.ConfiguredLimits = limits
	normalized := wire.Counters.normalize()
	result.Counters = &normalized
	for _, n := range []PayloadNumber{normalized.CurrentBytes, normalized.MaxBytes, normalized.AnonBytes, normalized.FileBytes, normalized.KernelBytes, normalized.SwapCurrentBytes, normalized.SwapMaxBytes} {
		if !n.Supported {
			result.State = "partial"
		}
	}
	for _, n := range normalized.EventCounters {
		if !n.Supported {
			result.State = "partial"
		}
	}
	for _, n := range normalized.MemoryPressure {
		if !n.Supported {
			result.State = "partial"
		}
	}
	result.Detail = "same exact worker and named payload inode before/after; sequential payload counters; kernel categories can overlap"
	return result, nil
}
func agePayloadMemory(reading Reading, now time.Time, stale time.Duration) Reading {
	set, ok := reading.Value.(PayloadMemorySet)
	if !ok {
		return reading
	}
	set.Observations = append([]PayloadMemoryObservation(nil), set.Observations...)
	current := false
	for i, r := range set.Observations {
		if r.State == "current" || r.State == "partial" {
			if r.ObservedAt == nil || r.ObservedAt.After(now.Add(5*time.Second)) {
				r.State = "unknown"
				r.Detail = "payload source time unverified for this frame"
			} else if now.Sub(*r.ObservedAt) > stale {
				r.State = "stale"
				r.Detail = "payload source observation expired; retained values are historical"
			} else {
				current = true
			}
		}
		set.Observations[i] = r
	}
	reading.Value = set
	if !current {
		reading.State = "unknown"
		reading.Detail = "no fresh supported payload observation in partial coverage"
	}
	return reading
}

func payloadNumberLabel(n PayloadNumber, bytesValue bool) string {
	if !n.Supported {
		return "unknown"
	}
	if n.Kind == "unbounded" {
		return "unbounded"
	}
	if n.Value == nil {
		return "unknown"
	}
	if bytesValue {
		return healthBytes(*n.Value)
	}
	return fmt.Sprint(*n.Value)
}
func payloadHealthSummaries(reading Reading) (string, string, string, string, string) {
	set, ok := reading.Value.(PayloadMemorySet)
	if !ok || len(set.Observations) == 0 {
		return "unknown", "unknown", "unknown", "unknown", "unknown"
	}
	columns := [5][]string{}
	for i, r := range set.Observations {
		if i == 2 {
			for k := range columns {
				columns[k] = append(columns[k], fmt.Sprintf("+%d payloads", len(set.Observations)-2))
			}
			break
		}
		prefix := r.Slot + ":"
		if (r.State != "current" && r.State != "partial") || r.Counters == nil {
			for k := range columns {
				columns[k] = append(columns[k], prefix+r.State)
			}
			continue
		}
		c := r.Counters
		columns[0] = append(columns[0], prefix+payloadNumberLabel(c.CurrentBytes, true)+"/"+payloadNumberLabel(c.MaxBytes, true))
		columns[1] = append(columns[1], prefix+payloadNumberLabel(c.AnonBytes, true)+"/"+payloadNumberLabel(c.FileBytes, true)+"/"+payloadNumberLabel(c.KernelBytes, true))
		columns[2] = append(columns[2], prefix+payloadNumberLabel(c.SwapCurrentBytes, true)+"/"+payloadNumberLabel(c.SwapMaxBytes, true))
		columns[3] = append(columns[3], prefix+"oom="+payloadNumberLabel(c.EventCounters["oom"], false)+"/kill="+payloadNumberLabel(c.EventCounters["oom_kill"], false))
		values := []string{}
		for _, kind := range []string{"some", "full"} {
			p := c.MemoryPressure[kind]
			value := "unknown"
			if p.Supported && p.Value != nil {
				value = fmt.Sprintf("%.2f", p.Value.Avg10)
			}
			values = append(values, kind+"="+value)
		}
		columns[4] = append(columns[4], prefix+strings.Join(values, "/"))
	}
	return strings.Join(columns[0], "; "), strings.Join(columns[1], "; "), strings.Join(columns[2], "; "), strings.Join(columns[3], "; "), strings.Join(columns[4], "; ")
}
