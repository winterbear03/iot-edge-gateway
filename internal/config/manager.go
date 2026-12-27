package config

import (
	"fmt"
	"gopkg.in/yaml.v3"
	"os"
	"strings"
)

type Config struct {
	Collector CollectorConfig `yaml:"collector"`
	Gateway   GatewayConfig   `yaml:"gateway"`
	Daemon    DaemonConfig    `yaml:"daemon"`
	Bus       BusConfig       `yaml:"bus"`
	MQTT      MQTTConfig      `yaml:"mqtt"`
	Serial    SerialConfig    `yaml:"serial"`
	Devices   []DeviceConfig  `yaml:"devices"`
	Storage   StorageConfig   `yaml:"storage"`
	Server    ServerConfig    `yaml:"server"`
}

type CollectorConfig struct {
	MaxConcurrency int `yaml:"max_concurrency"`
}

const DefaultMaxConcurrency = 10

type GatewayConfig struct {
	ID string `yaml:"id"`
}
type MQTTConfig struct {
	OutboxPath  string `yaml:"outbox_path"`
	Enabled     bool   `yaml:"enabled"`
	BrokerURL   string `yaml:"broker_url"`
	ClientID    string `yaml:"client_id"`
	TopicPrefix string `yaml:"topic_prefix"`
	Encoding    string `yaml:"encoding"`
}

type SerialConfig struct {
	Port     string `yaml:"port"`
	BaudRate int    `yaml:"baud_rate"`
	DataBits int    `yaml:"data_bits"`
	StopBits int    `yaml:"stop_bits"`
	Parity   string `yaml:"parity"`
}

type DaemonConfig struct {
	HealthCheckInterval int `yaml:"health_check_interval_sec"`
}
type BusConfig struct {
	RedisAddr string `yaml:"redis_addr"`
}
type DeviceConfig struct {
	ID        string  `yaml:"id"`
	Protocol  string  `yaml:"protocol"`
	Transport string  `yaml:"transport"`
	Endpoint  string  `yaml:"endpoint"`
	Address   int     `yaml:"address"`
	Points    []Point `yaml:"points"`
}
type Point struct {
	Name     string  `yaml:"name"`
	Register int     `yaml:"register"`
	Type     string  `yaml:"type"`
	Scale    float64 `yaml:"scale"`
}
type StorageConfig struct {
	InfluxDBURL    string `yaml:"influxdb_url"`
	InfluxDBToken  string `yaml:"influxdb_token"`
	InfluxDBOrg    string `yaml:"influxdb_org"`
	InfluxDBBucket string `yaml:"influxdb_bucket"`
}
type ServerConfig struct {
	Port int `yaml:"port"`
}

func Load() (*Config, error) {
	data, err := os.ReadFile("config/config.yaml")
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if value := os.Getenv("MQTT_BROKER_URL"); value != "" {
		cfg.MQTT.BrokerURL = value
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (cfg *Config) Validate() error {
	if cfg.Collector.MaxConcurrency < 0 {
		return fmt.Errorf("collector.max_concurrency 不能为负数")
	}
	if cfg.Collector.MaxConcurrency == 0 {
		cfg.Collector.MaxConcurrency = DefaultMaxConcurrency
	}
	if cfg.Gateway.ID == "" {
		return fmt.Errorf("gateway.id 不能为空")
	}
	if strings.ContainsAny(cfg.Gateway.ID, "/+#") {
		return fmt.Errorf("gateway.id 不能包含 MQTT 主题保留字符")
	}
	if cfg.Server.Port < 1 || cfg.Server.Port > 65535 {
		return fmt.Errorf("server.port 必须在 1 到 65535 之间")
	}
	if cfg.MQTT.Enabled {
		if cfg.MQTT.BrokerURL == "" {
			return fmt.Errorf("mqtt.broker_url 不能为空")
		}
		if cfg.MQTT.ClientID == "" {
			cfg.MQTT.ClientID = cfg.Gateway.ID
		}
		if cfg.MQTT.TopicPrefix == "" {
			return fmt.Errorf("mqtt.topic_prefix 不能为空")
		}
		if strings.ContainsAny(cfg.MQTT.TopicPrefix, "+#") {
			return fmt.Errorf("mqtt.topic_prefix 不能包含通配符")
		}
		if cfg.MQTT.Encoding == "" {
			cfg.MQTT.Encoding = "protobuf"
		}
		if cfg.MQTT.Encoding != "protobuf" && cfg.MQTT.Encoding != "dual" {
			return fmt.Errorf("mqtt.encoding 必须是 protobuf 或 dual")
		}
	}
	deviceIDs := make(map[string]struct{}, len(cfg.Devices))
	hasRTU := false
	for i, device := range cfg.Devices {
		if device.ID == "" {
			return fmt.Errorf("devices[%d].id 不能为空", i)
		}
		if strings.ContainsAny(device.ID, "/+#") {
			return fmt.Errorf("设备 ID %s 不能包含 MQTT 主题保留字符", device.ID)
		}
		if _, exists := deviceIDs[device.ID]; exists {
			return fmt.Errorf("设备 ID %s 重复", device.ID)
		}
		deviceIDs[device.ID] = struct{}{}
		if device.Address < 1 || device.Address > 247 {
			return fmt.Errorf("设备 %s 地址超出范围", device.ID)
		}
		if device.Protocol != "modbus" {
			return fmt.Errorf("设备 %s: 暂不支持协议 %q", device.ID, device.Protocol)
		}
		if device.Transport != "tcp" && device.Transport != "rtu" {
			return fmt.Errorf("设备 %s transport 必须是 tcp 或 rtu", device.ID)
		}
		hasRTU = hasRTU || device.Transport == "rtu"
		if len(device.Points) == 0 {
			return fmt.Errorf("设备 %s 没有配置 points", device.ID)
		}
		pointNames := make(map[string]struct{}, len(device.Points))
		for _, point := range device.Points {
			if point.Name == "" {
				return fmt.Errorf("设备 %s 存在空点位名称", device.ID)
			}
			if _, exists := pointNames[point.Name]; exists {
				return fmt.Errorf("设备 %s 的点位 %s 重复", device.ID, point.Name)
			}
			pointNames[point.Name] = struct{}{}
			if point.Register < 0 || point.Register > 65535 {
				return fmt.Errorf("设备 %s 点位 %s 寄存器超出范围", device.ID, point.Name)
			}
			if point.Type != "" && strings.ToLower(point.Type) != "uint16" {
				return fmt.Errorf("设备 %s 点位 %s 暂不支持类型 %q", device.ID, point.Name, point.Type)
			}
		}
	}
	if hasRTU {
		if cfg.Serial.Port == "" || cfg.Serial.BaudRate <= 0 {
			return fmt.Errorf("RTU 设备需要有效的 serial.port 和 serial.baud_rate")
		}
		if cfg.Serial.DataBits < 5 || cfg.Serial.DataBits > 8 {
			return fmt.Errorf("serial.data_bits 必须在 5 到 8 之间")
		}
		if cfg.Serial.StopBits != 1 && cfg.Serial.StopBits != 2 {
			return fmt.Errorf("serial.stop_bits 必须是 1 或 2")
		}
		if cfg.Serial.Parity != "none" && cfg.Serial.Parity != "even" && cfg.Serial.Parity != "odd" {
			return fmt.Errorf("serial.parity 必须是 none、even 或 odd")
		}
	}
	return nil
}
