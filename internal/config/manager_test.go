package config

import (
	"gopkg.in/yaml.v3"
	"testing"
)

func TestRejectNegativeConcurrency(t *testing.T) {
	cfg := validConfig()
	if err := yaml.Unmarshal([]byte("collector:\n  max_concurrency: -1"), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Validate() == nil {
		t.Fatal("negative max_concurrency accepted")
	}
}

func validConfig() Config {
	return Config{
		Gateway: GatewayConfig{ID: "gateway-01"},
		MQTT: MQTTConfig{
			Enabled:     true,
			BrokerURL:   "tcp://localhost:1883",
			TopicPrefix: "gateways/gateway-01/devices",
			Encoding:    "protobuf",
		},
		Devices: []DeviceConfig{{
			ID:        "sensor-01",
			Protocol:  "modbus",
			Transport: "tcp",
			Address:   1,
			Points:    []Point{{Name: "temperature", Register: 0, Type: "uint16", Scale: 0.1}},
		}},
		Server: ServerConfig{Port: 7819},
	}
}

func TestValidateAcceptsValidConfigAndDefaultsClientID(t *testing.T) {
	cfg := validConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if cfg.Collector.MaxConcurrency != 10 {
		t.Fatalf("default concurrency: %d", cfg.Collector.MaxConcurrency)
	}
	if cfg.MQTT.ClientID != cfg.Gateway.ID {
		t.Fatalf("client ID = %q, want %q", cfg.MQTT.ClientID, cfg.Gateway.ID)
	}
}

func TestValidateRejectsDuplicatePointNames(t *testing.T) {
	cfg := validConfig()
	cfg.Devices[0].Points = append(cfg.Devices[0].Points, cfg.Devices[0].Points[0])
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want duplicate point error")
	}
}

func TestValidateRejectsMQTTWildcardInPublishPrefix(t *testing.T) {
	cfg := validConfig()
	cfg.MQTT.TopicPrefix = "gateways/+/devices"
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want wildcard error")
	}
}
