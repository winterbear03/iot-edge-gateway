package daemon

import (
	"context"
	"log"
	"strings"
	"sync/atomic"

	telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"github.com/winterbear03/iot-edge-gateway/internal/collector"
	"github.com/winterbear03/iot-edge-gateway/internal/config"
	"github.com/winterbear03/iot-edge-gateway/internal/reporter"
	"google.golang.org/protobuf/proto"
)

type Manager struct {
	cfg       *config.Config
	collector *collector.ModbusCollector
	publisher *reporter.MQTTPublisher
	sequence  atomic.Uint64
}

func NewManager(cfg *config.Config) (*Manager, error) {
	manager := &Manager{cfg: cfg}
	if cfg.MQTT.Enabled {
		publisher, err := reporter.NewMQTTPublisher(cfg.MQTT.BrokerURL, cfg.MQTT.ClientID)
		if err != nil {
			return nil, err
		}
		manager.publisher = publisher
	}
	manager.collector = collector.NewModbusCollector(cfg.Devices, cfg.Serial, cfg.Collector.MaxConcurrency, manager.handleReading)
	return manager, nil
}

func (m *Manager) Start(ctx context.Context) {
	log.Println("守护进程启动")
	m.collector.Start(ctx)
}

func (m *Manager) Stop() {
	m.collector.Stop()
	if m.publisher != nil {
		m.publisher.Disconnect()
	}
	log.Println("守护进程停止")
}

func (m *Manager) handleReading(reading collector.Reading) {
	log.Printf("设备 %s 采集完成: %v", reading.DeviceID, reading.Measurements)
	if m.publisher == nil {
		return
	}

	message := buildTelemetry(m.cfg.Gateway.ID, m.sequence.Add(1), reading)

	topic := strings.TrimSuffix(m.cfg.MQTT.TopicPrefix, "/") + "/" + reading.DeviceID + "/telemetry"
	var err error
	if m.cfg.MQTT.Encoding == "dual" {
		err = m.publisher.PublishBoth(topic, message)
	} else {
		err = m.publisher.PublishTelemetry(topic, message)
	}
	if err != nil {
		log.Printf("设备 %s MQTT 上报失败: %v", reading.DeviceID, err)
	}
}

func buildTelemetry(gatewayID string, sequence uint64, reading collector.Reading) *telemetryv1.Telemetry {
	message := &telemetryv1.Telemetry{
		DeviceId:        reading.DeviceID,
		GatewayId:       gatewayID,
		TimestampUnixMs: reading.Timestamp.UnixMilli(),
		Sequence:        sequence,
		Measurements:    make(map[string]float64),
		Quality:         telemetryv1.Quality_QUALITY_GOOD,
	}
	for name, value := range reading.Measurements {
		switch name {
		case "temperature":
			message.Temperature = proto.Float64(value)
		case "humidity":
			message.Humidity = proto.Float64(value)
		default:
			message.Measurements[name] = value
		}
	}
	return message
}
