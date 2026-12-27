package daemon

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	telemetryv1 "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"github.com/winterbear03/iot-edge-gateway/internal/collector"
	"github.com/winterbear03/iot-edge-gateway/internal/config"
	"github.com/winterbear03/iot-edge-gateway/internal/reporter"
	"github.com/winterbear03/iot-edge-gateway/internal/storage"
	"google.golang.org/protobuf/proto"
)

type telemetryPublisher interface {
	PublishTelemetry(string, *telemetryv1.Telemetry) error
	PublishBoth(string, *telemetryv1.Telemetry) error
	Disconnect()
}

type Manager struct {
	cfg       *config.Config
	collector *collector.ModbusCollector
	publisher telemetryPublisher
	sequence  atomic.Uint64
	lifecycle sync.Mutex
	cancel    context.CancelFunc
	stopping  <-chan struct{}
	queue     chan collector.Reading
	sender    sync.WaitGroup
	expired   chan struct{}
	outbox    *storage.Outbox
	wake      chan struct{}
}

func NewManager(cfg *config.Config) (*Manager, error) {
	manager := &Manager{cfg: cfg}
	if cfg.MQTT.Enabled && cfg.MQTT.OutboxPath != "" {
		manager.publisher = reporter.NewOutboxPublisher(cfg.MQTT.BrokerURL, cfg.MQTT.ClientID)
	} else if cfg.MQTT.Enabled {
		publisher, err := reporter.NewMQTTPublisher(cfg.MQTT.BrokerURL, cfg.MQTT.ClientID)
		if err != nil {
			return nil, err
		}
		manager.publisher = publisher
	}
	manager.collector = collector.NewModbusCollector(cfg.Devices, cfg.Serial, cfg.Collector.MaxConcurrency, manager.handleReading)
	return manager, nil
}

func (m *Manager) Start(ctx context.Context) error {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if m.cancel != nil {
		return nil
	}
	if m.publisher != nil && m.cfg.MQTT.OutboxPath != "" {
		box, err := storage.OpenOutbox(m.cfg.MQTT.OutboxPath)
		if err != nil {
			return fmt.Errorf("打开 MQTT 缓存: %w", err)
		}
		m.outbox = box
	}
	ctx, m.cancel = context.WithCancel(ctx)
	m.stopping = ctx.Done()
	if m.outbox != nil {
		m.wake = make(chan struct{}, 1)
		m.sender.Go(m.replay)
	} else if m.publisher != nil {
		m.queue = make(chan collector.Reading, 128)
		m.expired = make(chan struct{})
		m.sender.Go(m.sendLoop)
	}
	log.Println("守护进程启动")
	m.collector.Start(ctx)
	return nil
}

func (m *Manager) Stop() {
	m.lifecycle.Lock()
	defer m.lifecycle.Unlock()
	if m.cancel == nil {
		return
	}
	m.cancel()
	m.collector.Stop()
	if m.outbox != nil {
		m.sender.Wait()
		m.publisher.Disconnect()
		if err := m.outbox.Close(); err != nil {
			log.Printf("关闭 MQTT 缓存失败: %v", err)
		}
		m.outbox = nil
	} else if m.publisher != nil {
		// No producers remain. Let an in-flight MQTT operation finish before disconnect.
		expired := m.expired
		timer := time.AfterFunc(10*time.Second, func() { close(expired) })
		close(m.queue)
		m.sender.Wait()
		timer.Stop()
		m.publisher.Disconnect()
	}
	m.cancel = nil
	log.Println("守护进程停止")
}

func (m *Manager) handleReading(reading collector.Reading) {
	log.Printf("设备 %s 采集完成: %v", reading.DeviceID, reading.Measurements)
	if m.publisher == nil {
		return
	}
	if m.outbox != nil {
		payload, err := proto.Marshal(buildTelemetry(m.cfg.Gateway.ID, 0, reading))
		if err == nil {
			err = m.outbox.Put(m.topic(reading), m.cfg.MQTT.Encoding == "dual", payload)
		}
		if err != nil {
			log.Printf("设备 %s MQTT 缓存写入失败，本条未保存: %v", reading.DeviceID, err)
			return
		}
		// 数据已落盘，通知只负责唤醒发送协程，多次通知可以合并。
		select {
		case m.wake <- struct{}{}:
		default:
		}
		return
	}

	select {
	case m.queue <- reading:
	case <-m.stopping:
		log.Printf("停机取消入队: %s", reading.DeviceID)
	}
}

func (m *Manager) sendLoop() {
	for reading := range m.queue {
		select {
		case <-m.expired:
			log.Printf("MQTT 排空超时，未发送 %d 条", 1+len(m.queue))
			return
		default:
			m.publish(reading)
		}
	}
}

func (m *Manager) topic(reading collector.Reading) string {
	return strings.TrimSuffix(m.cfg.MQTT.TopicPrefix, "/") + "/" + reading.DeviceID + "/telemetry"
}

func (m *Manager) deliver(topic string, dual bool, message *telemetryv1.Telemetry) error {
	if dual {
		return m.publisher.PublishBoth(topic, message)
	}
	return m.publisher.PublishTelemetry(topic, message)
}

func (m *Manager) publish(reading collector.Reading) {
	message := buildTelemetry(m.cfg.Gateway.ID, m.sequence.Add(1), reading)
	if err := m.deliver(m.topic(reading), m.cfg.MQTT.Encoding == "dual", message); err != nil {
		log.Printf("设备 %s MQTT 上报失败: %v", reading.DeviceID, err)
	}
}

func (m *Manager) replay() {
	delay := time.Second
	for {
		select {
		case <-m.stopping:
			return
		default:
		}
		item, err := m.outbox.First()
		if err == sql.ErrNoRows {
			select {
			case <-m.stopping:
				return
			case <-m.wake:
				continue
			}
		}
		if err == nil {
			err = m.sendPending(item)
		}
		if err == nil {
			delay = time.Second
			continue
		}
		log.Printf("MQTT 补传失败，%s 后重试: %v", delay, err)
		select {
		case <-m.stopping:
			return
		case <-time.After(delay):
			delay = min(2*delay, 30*time.Second)
		}
	}
}

func (m *Manager) sendPending(item storage.Pending) error {
	var msg telemetryv1.Telemetry
	if err := proto.Unmarshal(item.Payload, &msg); err != nil {
		return err
	}
	// SQLite 自增主键在重试和重启后保持不变，队列清空后也不会复用。
	msg.Sequence = uint64(item.ID)
	if err := m.deliver(item.Topic, item.Dual, &msg); err != nil {
		return err
	}
	return m.outbox.Ack(item.ID)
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
