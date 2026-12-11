package fleetdiag

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func nativeWireFixture(t *testing.T) ([]byte, nativeAssociation, []byte, time.Time) {
	t.Helper()
	data, err := os.ReadFile("testdata/native_activity_notification_ec9b.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 605 || fmt.Sprintf("%x", sha256.Sum256(data)) != "9e1c9889015c442892e7def74ee8bef452964fde2dafeb824194f7a773085e63" {
		t.Fatal("original public notification fixture changed")
	}
	now := time.Date(2026, 12, 11, 5, 7, 0, 0, time.UTC)
	association, raw, err := decodeNativeActivityNotification(data, now)
	if err != nil {
		t.Fatal(err)
	}
	return data, association, raw, now
}

func TestNativeActivityNotificationPreservesOriginalParams(t *testing.T) {
	original, association, raw, now := nativeWireFixture(t)
	before := append([]byte(nil), original...)
	var event struct {
		Params json.RawMessage `json:"params"`
	}
	if err := json.Unmarshal(original, &event); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, event.Params) || association.AssociatedAt != "2026-12-11T05:06:45.192459+00:00" || association.ThreadID != "01a2637f-010c-78e1-b4a7-ba14300ada07" || association.TurnID != "01a2637f-1f00-70c3-8495-8db38953de57" {
		t.Fatal("public association values/serialization changed")
	}
	if _, err := decodeNativeAssociation(original, now); err == nil {
		t.Fatal("whole notification accepted as direct reader association")
	}
	raw[0] = '!'
	if !bytes.Equal(original, before) {
		t.Fatal("projection aliases original notification bytes")
	}
}

func TestNativeActivityNotificationRejectsMalformedShapes(t *testing.T) {
	original, _, raw, now := nativeWireFixture(t)
	for name, data := range map[string][]byte{
		"association-without-event":   raw,
		"wrong-method":                bytes.Replace(original, []byte("fleet/native-activity-binding"), []byte("other"), 1),
		"unknown-event-field":         []byte(`{"method":"fleet/native-activity-binding","params":` + string(raw) + `,"extra":true}`),
		"duplicate-method":            []byte(`{"method":"other","method":"fleet/native-activity-binding","params":` + string(raw) + `}`),
		"duplicate-association-field": bytes.Replace(original, []byte(`"provider": "native"`), []byte(`"provider":"app","provider":"native"`), 1),
		"missing-params":              []byte(`{"method":"fleet/native-activity-binding"}`),
		"null-params":                 []byte(`{"method":"fleet/native-activity-binding","params":null}`),
		"truncated":                   original[:len(original)-4],
		"extra-document":              append(append([]byte(nil), original...), []byte(` {}`)...),
		"oversized":                   []byte(strings.Repeat(" ", nativeAssociationLimit) + string(original)),
		"future-time":                 bytes.Replace(original, []byte("2026-12-11T05:06:45.192459+00:00"), []byte("2026-12-12T05:06:45.192459+00:00"), 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := decodeNativeActivityNotification(data, now); err == nil {
				t.Fatal("invalid notification accepted")
			}
		})
	}
}

func nativeWireEnvelope(t *testing.T, association nativeAssociation, now time.Time) map[string]any {
	t.Helper()
	wire, err := json.Marshal(association)
	if err != nil {
		t.Fatal(err)
	}
	sample := map[string]any{}
	if err = json.Unmarshal(wire, &sample); err != nil {
		t.Fatal(err)
	}
	sample["kind"], sample["status"], sample["observedAt"] = "turn", "inProgress", now.Add(-time.Second).Format(time.RFC3339Nano)
	return map[string]any{"success": true, "workerIdentity": []string{association.WorkerUUID, association.WorkerGeneration}, "nativeWindowsSampleAt": "independent transport metadata", "margins": map[string]int{"fixture": 1}, "authoring": map[string]any{"exit": 0, "nativePublicMetadata": sample, "privateBodyExported": false}}
}

func encodeNativeWire(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNativeTransportActivityPreservesNativeStatusAndSourceTime(t *testing.T) {
	_, association, _, now := nativeWireFixture(t)
	for _, status := range []string{"inProgress", "completed", "interrupted", "failed"} {
		t.Run(status, func(t *testing.T) {
			envelope := nativeWireEnvelope(t, association, now)
			sample := envelope["authoring"].(map[string]any)["nativePublicMetadata"].(map[string]any)
			sample["status"] = status
			actual, err := decodeNativeTransportActivity(encodeNativeWire(t, envelope), association, now)
			if err != nil {
				t.Fatal(err)
			}
			if actual.Status != status || actual.Kind != "turn" || actual.ObservedAt != sample["observedAt"] || actual.ThreadID != association.ThreadID || actual.TurnID != association.TurnID || actual.ObservedAt == association.AssociatedAt {
				t.Fatalf("native metadata changed: %#v", actual)
			}
		})
	}
	// Old native sample times remain old; downstream existing freshness policy
	// decides stale versus current. This adapter never renews or invents a TTL.
	envelope := nativeWireEnvelope(t, association, now)
	old := "2026-12-11T04:00:00Z"
	envelope["authoring"].(map[string]any)["nativePublicMetadata"].(map[string]any)["observedAt"] = old
	actual, err := decodeNativeTransportActivity(encodeNativeWire(t, envelope), association, now)
	if err != nil || actual.ObservedAt != old {
		t.Fatalf("old source time renewed/refused: %#v %v", actual, err)
	}
}

func TestNativeTransportActivityUnavailableIsNotSuccess(t *testing.T) {
	_, association, _, now := nativeWireFixture(t)
	envelope := nativeWireEnvelope(t, association, now)
	envelope["authoring"] = map[string]any{"exit": 69, "status": "native-activity-observation-unavailable", "privateBodyExported": false}
	actual, err := decodeNativeTransportActivity(encodeNativeWire(t, envelope), association, now)
	if !errors.Is(err, errNativeActivityUnavailable) || actual != (PublishedActivity{}) {
		t.Fatalf("unavailable promoted: %#v %v", actual, err)
	}
	envelope["authoring"].(map[string]any)["nativePublicMetadata"] = nil
	if _, err := decodeNativeTransportActivity(encodeNativeWire(t, envelope), association, now); err == nil || errors.Is(err, errNativeActivityUnavailable) {
		t.Fatal("ambiguous unavailable body accepted")
	}
}

func TestNativeTransportActivityRejectsEnvelopeAndAssociationDrift(t *testing.T) {
	_, association, _, now := nativeWireFixture(t)
	for _, name := range []string{"outer-failure", "missing-success", "missing-authoring", "missing-exit", "missing-privacy", "private-body", "reader-error", "missing-sample", "worker-drift", "generation-drift", "root-drift", "thread-drift", "turn-drift", "binding-drift", "association-time-drift", "bad-kind", "bad-status", "future-time", "missing-time"} {
		t.Run(name, func(t *testing.T) {
			e := nativeWireEnvelope(t, association, now)
			a := e["authoring"].(map[string]any)
			sample := a["nativePublicMetadata"].(map[string]any)
			switch name {
			case "outer-failure":
				e["success"] = false
			case "missing-success":
				delete(e, "success")
			case "missing-authoring":
				delete(e, "authoring")
			case "missing-exit":
				delete(a, "exit")
			case "missing-privacy":
				delete(a, "privateBodyExported")
			case "private-body":
				a["privateBodyExported"] = true
			case "reader-error":
				a["exit"] = 1
			case "missing-sample":
				delete(a, "nativePublicMetadata")
			case "worker-drift":
				e["workerIdentity"] = []string{"foreign", association.WorkerGeneration}
			case "generation-drift":
				sample["workerGeneration"] = "foreign"
			case "root-drift":
				sample["root"] = "/foreign"
			case "thread-drift":
				sample["threadId"] = "foreign"
			case "turn-drift":
				sample["turnId"] = "foreign"
			case "binding-drift":
				sample["readBindingRef"] = "foreign"
			case "association-time-drift":
				sample["associatedAt"] = now.Format(time.RFC3339Nano)
			case "bad-kind":
				sample["kind"] = "thread"
			case "bad-status":
				sample["status"] = "idle"
			case "future-time":
				sample["observedAt"] = now.Add(time.Hour).Format(time.RFC3339Nano)
			case "missing-time":
				delete(sample, "observedAt")
			}
			if actual, err := decodeNativeTransportActivity(encodeNativeWire(t, e), association, now); err == nil || actual != (PublishedActivity{}) {
				t.Fatalf("invalid envelope promoted: %#v %v", actual, err)
			}
		})
	}
	good := encodeNativeWire(t, nativeWireEnvelope(t, association, now))
	for name, b := range map[string][]byte{"duplicate-success": bytes.Replace(good, []byte(`"success":true`), []byte(`"success":false,"success":true`), 1), "trailing-object": append(append([]byte(nil), good...), []byte(`{}`)...), "oversized": []byte(strings.Repeat(" ", nativeTransportEnvelopeLimit) + string(good)), "too-deep": []byte(strings.Repeat("[", 34) + "0" + strings.Repeat("]", 34))} {
		t.Run(name, func(t *testing.T) {
			if _, err := decodeNativeTransportActivity(b, association, now); err == nil {
				t.Fatal("invalid bounded JSON accepted")
			}
		})
	}
}
