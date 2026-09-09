// Package cloud demonstrates protobuf telemetry ingestion in a Go MQTT service.
package cloud

import (
	"context"
	"log"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"google.golang.org/protobuf/proto"
)

// TelemetryStore is implemented by the cloud service's database layer.
type TelemetryStore interface {
	StoreTelemetry(context.Context, *telemetryv1.Telemetry) error
}

func NewTelemetryMessageHandler(store TelemetryStore) mqtt.MessageHandler {
	return func(_ mqtt.Client, message mqtt.Message) {
		reading := new(telemetryv1.Telemetry)
		if err := proto.Unmarshal(message.Payload(), reading); err != nil {
			log.Printf("reject invalid protobuf telemetry: topic=%s error=%v", message.Topic(), err)
			return
		}
		if reading.GetDeviceId() == "" || reading.GetTimestampUnixMs() <= 0 {
			log.Printf("reject incomplete telemetry: topic=%s", message.Topic())
			return
		}

		if err := store.StoreTelemetry(context.Background(), reading); err != nil {
			log.Printf("store telemetry: device_id=%s error=%v", reading.GetDeviceId(), err)
		}
	}
}

// RegisterTelemetrySubscription keeps the service's configured topic and QoS.
func RegisterTelemetrySubscription(client mqtt.Client, topic string, qos byte, store TelemetryStore) error {
	token := client.Subscribe(topic, qos, NewTelemetryMessageHandler(store))
	token.Wait()
	return token.Error()
}
