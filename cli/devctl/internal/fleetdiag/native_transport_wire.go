package fleetdiag

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

const nativeTransportEnvelopeLimit = 1 << 20

var errNativeActivityUnavailable = errors.New("native activity observation unavailable")

// decodeNativeActivityNotification projects only the declared association, not
// guessed event fields. RawMessage retains the original params serialization;
// the notification remains the independently retained provenance artifact.
// This helper performs no transport, publication, or worker/placement admission.
func decodeNativeActivityNotification(data []byte, now time.Time) (nativeAssociation, []byte, error) {
	var event struct {
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if len(data) > nativeAssociationLimit || !uniqueBoundedNativeJSON(data) || decodeNativeJSON(data, &event) != nil || event.Method != "fleet/native-activity-binding" {
		return nativeAssociation{}, nil, fmt.Errorf("invalid public native activity notification")
	}
	association, err := decodeNativeAssociation(event.Params, now)
	if err != nil {
		return nativeAssociation{}, nil, err
	}
	return association, append([]byte(nil), event.Params...), nil
}

// decodeNativeTransportActivity consumes the existing fixed owner's envelope.
// Outer success proves neither activity nor availability. Only a successful
// native reader's exact association/status/source time becomes an observation.
// Transport admission, current incarnation and placement remain caller-owned.
func decodeNativeTransportActivity(data []byte, expected nativeAssociation, now time.Time) (PublishedActivity, error) {
	var envelope struct {
		Success        *bool    `json:"success"`
		WorkerIdentity []string `json:"workerIdentity"`
		Authoring      *struct {
			Exit                 *int            `json:"exit"`
			NativePublicMetadata json.RawMessage `json:"nativePublicMetadata"`
			PrivateBodyExported  *bool           `json:"privateBodyExported"`
			Status               string          `json:"status"`
		} `json:"authoring"`
	}
	// The fixed transport also returns public fit/identity telemetry. Those
	// independent fields are deliberately not interpreted as native status.
	if len(data) > nativeTransportEnvelopeLimit || !uniqueBoundedNativeJSON(data) || json.Unmarshal(data, &envelope) != nil || !expected.valid(now) || envelope.Success == nil || !*envelope.Success || len(envelope.WorkerIdentity) != 2 || envelope.WorkerIdentity[0] != expected.WorkerUUID || envelope.WorkerIdentity[1] != expected.WorkerGeneration || envelope.Authoring == nil || envelope.Authoring.Exit == nil || envelope.Authoring.PrivateBodyExported == nil || *envelope.Authoring.PrivateBodyExported {
		return PublishedActivity{}, fmt.Errorf("invalid native activity transport envelope")
	}
	a := envelope.Authoring
	if *a.Exit == 69 {
		if len(a.NativePublicMetadata) != 0 || a.Status != "native-activity-observation-unavailable" {
			return PublishedActivity{}, fmt.Errorf("inconsistent unavailable native activity envelope")
		}
		return PublishedActivity{}, errNativeActivityUnavailable
	}
	if *a.Exit != 0 || a.Status != "" || len(a.NativePublicMetadata) == 0 {
		return PublishedActivity{}, fmt.Errorf("native activity reader did not return metadata")
	}
	return decodeNativeActivity(a.NativePublicMetadata, expected, now)
}

// Reject duplicate keys at every level before typed decoding. A bounded depth
// also keeps malformed transport telemetry from becoming a parser resource task.
func uniqueBoundedNativeJSON(data []byte) bool {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value func(int) bool
	value = func(depth int) bool {
		if depth > 32 {
			return false
		}
		token, err := decoder.Token()
		if err != nil {
			return false
		}
		delimiter, isDelimiter := token.(json.Delim)
		if !isDelimiter {
			return true
		}
		switch delimiter {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				key, err := decoder.Token()
				name, ok := key.(string)
				if err != nil || !ok || seen[name] {
					return false
				}
				seen[name] = true
				if !value(depth + 1) {
					return false
				}
			}
			end, err := decoder.Token()
			return err == nil && end == json.Delim('}')
		case '[':
			for decoder.More() {
				if !value(depth + 1) {
					return false
				}
			}
			end, err := decoder.Token()
			return err == nil && end == json.Delim(']')
		default:
			return false
		}
	}
	if !value(0) {
		return false
	}
	_, err := decoder.Token()
	return err == io.EOF
}
