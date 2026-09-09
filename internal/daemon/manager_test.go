package daemon

import (
	"testing"
	"time"

	"github.com/winterbear03/iot-edge-gateway/internal/collector"
)

func TestBuildTelemetryPromotesCommonMeasurements(t *testing.T) {
	reading := collector.Reading{
		DeviceID: "sensor-01",
		Measurements: map[string]float64{
			"temperature": 0,
			"humidity":    42.5,
			"pressure":    101.3,
		},
		Timestamp: time.UnixMilli(1234),
	}

	message := buildTelemetry("gateway-01", 7, reading)
	if message.GetGatewayId() != "gateway-01" || message.GetDeviceId() != "sensor-01" {
		t.Fatalf("unexpected identity fields: %v", message)
	}
	if message.GetTimestampUnixMs() != 1234 || message.GetSequence() != 7 {
		t.Fatalf("unexpected metadata fields: %v", message)
	}
	if message.Temperature == nil || message.GetTemperature() != 0 {
		t.Fatalf("temperature presence/value lost: %v", message)
	}
	if message.Humidity == nil || message.GetHumidity() != 42.5 {
		t.Fatalf("humidity presence/value lost: %v", message)
	}
	if got := message.GetMeasurements()["pressure"]; got != 101.3 {
		t.Fatalf("pressure = %v, want 101.3", got)
	}
}
