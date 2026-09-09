# Protobuf telemetry over MQTT

The schema is `api/telemetry/v1/telemetry.proto`. Generate Go code from the repository root:

```powershell
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.30.0
protoc --go_out=. --go_opt=module=github.com/winterbear03/iot-edge-gateway api/telemetry/v1/telemetry.proto
```

Import the generated package as:

```go
import telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
```

## Gateway publishing

Previously, a publisher typically encoded a local struct and sent JSON:

```go
payload, err := json.Marshal(reading)
if err != nil {
	return err
}
token := client.Publish(topic, 1, false, payload)
token.Wait()
return token.Error()
```

Build and publish the generated protobuf message instead:

```go
reading := &telemetryv1.Telemetry{
	DeviceId:        device.ID,
	GatewayId:       gatewayID,
	Temperature:     proto.Float64(23.4),
	Humidity:        proto.Float64(51.2),
	TimestampUnixMs: time.Now().UnixMilli(),
	Sequence:        sequence,
	Measurements: map[string]float64{
		"line_voltage": 229.8,
	},
	Quality: telemetryv1.Quality_QUALITY_GOOD,
}

if err := publisher.PublishTelemetry(topic, reading); err != nil {
	log.Printf("publish telemetry: %v", err)
}
```

`PublishTelemetry` uses the exact topic passed by the caller, QoS 1, and `retained=false`, matching the old publisher.

## Cloud ingestion

The compileable handler in `examples/cloud/mqtt_handler.go` uses `proto.Unmarshal` and passes the typed message to a storage interface. Register it with the cloud service's existing topic and QoS:

```go
err := cloud.RegisterTelemetrySubscription(client, "gateways/+/devices/+/telemetry", 1, store)
```

## JSON compatibility window

MQTT 3.1.1, used by Eclipse Paho's v1 Go client, has no application message headers. A topic suffix is the simplest explicit encoding signal. During migration, set `mqtt.encoding: dual` to keep legacy-shaped JSON on the current topic and send protobuf to `/protobuf`:

```go
if err := publisher.PublishBoth("gateways/gw-01/devices/temp_sensor_01/telemetry", reading); err != nil {
	log.Printf("dual publish telemetry: %v", err)
}
```

Existing consumers continue subscribing to `gateways/+/devices/+/telemetry`. New consumers subscribe to `gateways/+/devices/+/telemetry/protobuf`.

After all consumers migrate, stop dual publishing and call `PublishTelemetry` with the original topic. This removes the suffix and restores one message per reading without changing the established topic or QoS.

If MQTT 5 is adopted later, a `content-type: application/x-protobuf` user property is another option, but every broker, publisher, and consumer must support MQTT 5 first.

The compatibility JSON is generated from an explicit legacy DTO rather than `protojson`, so `timestamp_unix_ms` remains a JSON number. If an existing deployment uses different JSON field names, adjust `legacyTelemetry` in `internal/reporter/mqtt_publisher.go` before enabling dual mode.

## Dashboard JSON

Browsers do not need to consume the MQTT protobuf payload directly. The cloud handler stores the typed values, and the cloud HTTP/WebSocket API serializes its response as normal human-readable JSON. If the backend returns the protobuf model directly, use `protojson.Marshal`; otherwise map it to the dashboard's existing response DTO and use `encoding/json`.
