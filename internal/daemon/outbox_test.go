package daemon

import (
	"database/sql"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/eclipse/paho.mqtt.golang/packets"
	pb "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"github.com/winterbear03/iot-edge-gateway/internal/collector"
	"github.com/winterbear03/iot-edge-gateway/internal/config"
	"google.golang.org/protobuf/proto"
)

func TestOutboxOfflineStartup(t *testing.T) {
	cfg := &config.Config{MQTT: config.MQTTConfig{
		Enabled: true, BrokerURL: "tcp://127.0.0.1:0",
		OutboxPath: filepath.Join(t.TempDir(), "offline.db"),
	}}
	m, err := NewManager(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer m.Stop()
	m.handleReading(collector.Reading{DeviceID: "offline"})
	item, err := m.outbox.First()
	if err != nil || item.ID != 1 {
		t.Fatalf("offline reading not persisted: %v", err)
	}
}

// 本地模拟 Broker：第一次在 PUBACK 前断线，第二次确认第一条，
// 第三次由重启后的网关继续发送尚未确认的第二条。
func TestOutboxReconnectAndRestart(t *testing.T) {
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := &config.Config{MQTT: config.MQTTConfig{
		Enabled: true, ClientID: "test", BrokerURL: "tcp://" + listener.Addr().String(),
		TopicPrefix: "original", OutboxPath: filepath.Join(t.TempDir(), "data", "mqtt.db"),
	}}
	start := func() *Manager {
		m, err := NewManager(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(m.Stop)
		return m
	}
	accept := func() net.Conn {
		deadline := time.Now().Add(8 * time.Second)
		listener.SetDeadline(deadline)
		c, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetDeadline(deadline)
		if _, err := packets.ReadPacket(c); err != nil {
			t.Fatal(err)
		}
		if err := packets.NewControlPacket(packets.Connack).Write(c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	receive := func(c net.Conn, id string, seq uint64, ack bool) {
		p, err := packets.ReadPacket(c)
		if err != nil {
			t.Fatal(err)
		}
		pub, ok := p.(*packets.PublishPacket)
		if !ok || pub.Qos != 1 || pub.Retain || pub.TopicName != "original/"+id+"/telemetry" {
			t.Fatalf("unexpected publish: %v", p)
		}
		var msg pb.Telemetry
		if err := proto.Unmarshal(pub.Payload, &msg); err != nil {
			t.Fatal(err)
		}
		if msg.DeviceId != id || msg.Sequence != seq || msg.TimestampUnixMs != 12345 {
			t.Fatalf("unexpected telemetry: %v", &msg)
		}
		if ack {
			reply := packets.NewControlPacket(packets.Puback).(*packets.PubackPacket)
			reply.MessageID = pub.MessageID
			if err := reply.Write(c); err != nil {
				t.Fatal(err)
			}
		}
	}
	m := start()
	for _, id := range []string{"a", "b"} {
		m.handleReading(collector.Reading{DeviceID: id, Timestamp: time.UnixMilli(12345)})
	}
	c := accept()
	receive(c, "a", 1, false)
	c.Close()
	c = accept()
	receive(c, "a", 1, true)
	receive(c, "b", 2, false)
	c.Close()
	m.Stop()
	cfg.MQTT.TopicPrefix = "changed"
	cfg.MQTT.Encoding = "dual"
	m = start()
	c = accept()
	receive(c, "b", 2, true)
	for deadline := time.Now().Add(3 * time.Second); ; {
		_, err := m.outbox.First()
		if err == sql.ErrNoRows {
			break
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("outbox not drained: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.Stop()
}
