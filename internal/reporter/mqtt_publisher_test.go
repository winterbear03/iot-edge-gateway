package reporter

import (
	"encoding/json"
	"testing"

	telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"google.golang.org/protobuf/proto"
)

func TestLegacyTelemetryJSONKeepsNumericTimestamp(t *testing.T) {
	message := &telemetryv1.Telemetry{
		DeviceId:        "sensor-01",
		Temperature:     proto.Float64(0),
		TimestampUnixMs: 1_786_128_000_000,
		Quality:         telemetryv1.Quality_QUALITY_GOOD,
	}

	payload, err := json.Marshal(legacyTelemetryFromProto(message))
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if _, ok := decoded["timestamp_unix_ms"].(float64); !ok {
		t.Fatalf("timestamp_unix_ms must remain a JSON number: %s", payload)
	}
	if value, ok := decoded["temperature"].(float64); !ok || value != 0 {
		t.Fatalf("zero temperature must retain field presence: %s", payload)
	}
}
