package telemetry_test

import (
	"testing"

	telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"google.golang.org/protobuf/proto"
)

func TestTelemetryBinaryRoundTrip(t *testing.T) {
	want := &telemetryv1.Telemetry{
		DeviceId:        "temp_sensor_01",
		GatewayId:       "gateway_01",
		Temperature:     proto.Float64(0),
		Humidity:        proto.Float64(51.2),
		TimestampUnixMs: 1_786_128_000_000,
		Sequence:        42,
		Measurements: map[string]float64{
			"line_voltage": 229.8,
		},
		Attributes: map[string]string{
			"protocol": "modbus-rtu",
		},
		Quality: telemetryv1.Quality_QUALITY_GOOD,
	}

	payload, err := proto.Marshal(want)
	if err != nil {
		t.Fatalf("proto.Marshal() error = %v", err)
	}

	got := new(telemetryv1.Telemetry)
	if err := proto.Unmarshal(payload, got); err != nil {
		t.Fatalf("proto.Unmarshal() error = %v", err)
	}
	if !proto.Equal(want, got) {
		t.Fatalf("round trip mismatch: got %v, want %v", got, want)
	}
	if got.Temperature == nil {
		t.Fatal("zero temperature lost field presence")
	}
}
