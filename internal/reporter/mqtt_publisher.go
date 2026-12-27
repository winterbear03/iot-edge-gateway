package reporter

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"google.golang.org/protobuf/proto"
)

const telemetryQoS byte = 1

type MQTTPublisher struct {
	client mqtt.Client
	lazy   bool
}

// NewOutboxPublisher 由补传协程串行调用；首次连接和断线重连统一由队列重试。
func NewOutboxPublisher(brokerURL, clientID string) *MQTTPublisher {
	opts := mqtt.NewClientOptions().AddBroker(brokerURL).SetClientID(clientID).
		SetAutoReconnect(false).
		SetConnectTimeout(5 * time.Second).
		SetWriteTimeout(10 * time.Second)
	return &MQTTPublisher{client: mqtt.NewClient(opts), lazy: true}
}

func NewMQTTPublisher(brokerURL, clientID string) (*MQTTPublisher, error) {
	opts := mqtt.NewClientOptions().AddBroker(brokerURL).SetClientID(clientID).
		SetAutoReconnect(true).
		SetConnectTimeout(10 * time.Second).
		SetWriteTimeout(10 * time.Second)
	client := mqtt.NewClient(opts)
	token := client.Connect()
	if !token.WaitTimeout(10 * time.Second) {
		return nil, fmt.Errorf("connect MQTT broker %q: timeout", brokerURL)
	}
	if err := token.Error(); err != nil {
		return nil, fmt.Errorf("connect MQTT broker %q: %w", brokerURL, err)
	}
	return &MQTTPublisher{client: client}, nil
}

// Publish remains available for existing text/JSON callers.
func (p *MQTTPublisher) Publish(topic, payload string) error {
	return p.publishBytes(topic, "text", []byte(payload))
}

// PublishTelemetry publishes protobuf binary on the caller's existing topic.
// The existing QoS 1 and retained=false settings are unchanged.
func (p *MQTTPublisher) PublishTelemetry(topic string, message *telemetryv1.Telemetry) error {
	if message == nil {
		return fmt.Errorf("marshal telemetry: message is nil")
	}

	payload, err := proto.Marshal(message)
	if err != nil {
		return fmt.Errorf("marshal telemetry: %w", err)
	}
	return p.publishBytes(topic, "protobuf", payload)
}

// PublishBoth keeps JSON on the original topic and publishes protobuf to a
// sibling /protobuf topic during a compatibility window.
func (p *MQTTPublisher) PublishBoth(topic string, message *telemetryv1.Telemetry) error {
	if message == nil {
		return fmt.Errorf("marshal telemetry: message is nil")
	}

	jsonPayload, err := json.Marshal(legacyTelemetryFromProto(message))
	if err != nil {
		return fmt.Errorf("marshal telemetry JSON: %w", err)
	}
	if err := p.publishBytes(topic, "json", jsonPayload); err != nil {
		return err
	}

	protobufPayload, err := proto.Marshal(message)
	if err != nil {
		return fmt.Errorf("marshal telemetry protobuf: %w", err)
	}
	protobufTopic := strings.TrimSuffix(topic, "/") + "/protobuf"
	return p.publishBytes(protobufTopic, "protobuf", protobufPayload)
}

type legacyTelemetry struct {
	DeviceID        string             `json:"device_id"`
	Temperature     *float64           `json:"temperature,omitempty"`
	Humidity        *float64           `json:"humidity,omitempty"`
	TimestampUnixMs int64              `json:"timestamp_unix_ms"`
	GatewayID       string             `json:"gateway_id,omitempty"`
	Sequence        uint64             `json:"sequence,omitempty"`
	Measurements    map[string]float64 `json:"measurements,omitempty"`
	Attributes      map[string]string  `json:"attributes,omitempty"`
	Quality         string             `json:"quality,omitempty"`
}

func legacyTelemetryFromProto(message *telemetryv1.Telemetry) legacyTelemetry {
	return legacyTelemetry{
		DeviceID:        message.GetDeviceId(),
		Temperature:     message.Temperature,
		Humidity:        message.Humidity,
		TimestampUnixMs: message.GetTimestampUnixMs(),
		GatewayID:       message.GetGatewayId(),
		Sequence:        message.GetSequence(),
		Measurements:    message.GetMeasurements(),
		Attributes:      message.GetAttributes(),
		Quality:         message.GetQuality().String(),
	}
}

func (p *MQTTPublisher) publishBytes(topic, encoding string, payload []byte) error {
	if p.lazy && !p.client.IsConnectionOpen() {
		token := p.client.Connect()
		if !token.WaitTimeout(5 * time.Second) {
			return fmt.Errorf("MQTT 连接超时")
		}
		if err := token.Error(); err != nil {
			return fmt.Errorf("MQTT 连接失败: %w", err)
		}
	}
	token := p.client.Publish(topic, telemetryQoS, false, payload)
	if !token.WaitTimeout(10 * time.Second) {
		return fmt.Errorf("publish MQTT topic %q: timeout", topic)
	}
	if err := token.Error(); err != nil {
		return fmt.Errorf("publish MQTT topic %q: %w", topic, err)
	}
	log.Printf("MQTT 发送: topic=%s encoding=%s bytes=%d", topic, encoding, len(payload))
	return nil
}

func (p *MQTTPublisher) Disconnect() {
	p.client.Disconnect(250)
}
