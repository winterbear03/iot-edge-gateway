package collector

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/winterbear03/iot-edge-gateway/internal/config"
)

// SerialReadWriter abstracts a serial port for RTU communication.
type SerialReadWriter interface {
	Read(p []byte) (n int, err error)
	Write(p []byte) (n int, err error)
	Close() error
	SetReadTimeout(d time.Duration) error
}

// CRC16 computes the Modbus RTU CRC16 over data.
// Polynomial 0xA001, initial value 0xFFFF.
// The return value uses the conventional numeric representation. RTU frames
// write it in little-endian order (CRC low byte first).
func CRC16(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if crc&0x0001 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// buildReadHoldingRegistersData returns the data portion of a Read Holding
// Registers request. encodeRTUFrame adds the function code separately.
func buildReadHoldingRegistersData(startAddr, quantity uint16) []byte {
	data := make([]byte, 4)
	binary.BigEndian.PutUint16(data[0:2], startAddr)
	binary.BigEndian.PutUint16(data[2:4], quantity)
	return data
}

// ---------- Modbus Collector ----------

type ModbusCollector struct {
	mu              sync.RWMutex
	groups          [][]config.DeviceConfig
	maxConcurrency  int
	callbackMu      sync.Mutex
	serialCfg       config.SerialConfig
	serialPort      SerialReadWriter
	serialMu        sync.Mutex
	serialErrLogged bool
	onReading       func(Reading)
	cancel          context.CancelFunc
	wg              sync.WaitGroup
}

type Reading struct {
	DeviceID     string
	Measurements map[string]float64
	Timestamp    time.Time
}

func NewModbusCollector(devices []config.DeviceConfig, serialCfg config.SerialConfig, maxConcurrency int, onReading func(Reading)) *ModbusCollector {
	if maxConcurrency <= 0 {
		maxConcurrency = config.DefaultMaxConcurrency
	}
	return &ModbusCollector{groups: groupDevices(devices), maxConcurrency: maxConcurrency, serialCfg: serialCfg, onReading: onReading}
}

// One worker owns each endpoint for the round. All RTU devices share one port.
func groupDevices(devices []config.DeviceConfig) [][]config.DeviceConfig {
	var groups [][]config.DeviceConfig
	index := make(map[string]int)
	for _, dev := range devices {
		if dev.Protocol != "modbus" {
			continue
		}
		key := "rtu"
		if dev.Transport != "rtu" {
			if dev.Endpoint == "" {
				dev.Endpoint = "127.0.0.1:502"
			}
			key = "tcp:" + dev.Endpoint
		}
		i, ok := index[key]
		if !ok {
			i = len(groups)
			index[key] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], dev)
	}
	return groups
}

func (m *ModbusCollector) Start(parent context.Context) {
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(parent)
	m.cancel = cancel
	m.wg.Add(1)
	m.mu.Unlock()

	log.Println("Modbus 采集器启动")
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()

		for {
			m.pollDevices(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (m *ModbusCollector) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()

	m.serialMu.Lock()
	if m.serialPort != nil {
		_ = m.serialPort.Close()
		m.serialPort = nil
	}
	m.serialMu.Unlock()
}

func (m *ModbusCollector) pollDevices(ctx context.Context) {
	jobs := make(chan []config.DeviceConfig)
	var workers sync.WaitGroup
	for range min(m.maxConcurrency, len(m.groups)) {
		workers.Go(func() {
			for group := range jobs {
				m.pollGroup(ctx, group)
			}
		})
	}
dispatch:
	for _, group := range m.groups {
		select {
		case <-ctx.Done():
			break dispatch
		case jobs <- group:
		}
	}
	close(jobs)
	workers.Wait()
}

func (m *ModbusCollector) pollGroup(ctx context.Context, group []config.DeviceConfig) {
	for _, dev := range group {
		if ctx.Err() != nil {
			return
		}
		var reading Reading
		var err error
		switch dev.Transport {
		case "rtu":
			reading, err = m.pollRTUDevice(ctx, dev)
		default:
			reading, err = m.pollTCPDevice(ctx, dev)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("采集设备 %s 失败: %v", dev.ID, err)
			continue
		}
		if m.onReading != nil {
			// Preserve the serial callback contract, including dual MQTT publishing.
			m.callbackMu.Lock()
			if ctx.Err() == nil {
				m.onReading(reading)
			}
			m.callbackMu.Unlock()
		}
	}
}

func (m *ModbusCollector) pollTCPDevice(ctx context.Context, dev config.DeviceConfig) (Reading, error) {
	endpoint := dev.Endpoint
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", endpoint)
	if err != nil {
		return Reading{}, fmt.Errorf("连接 %s: %w", endpoint, err)
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { conn.Close() })
	defer stopClose()
	_ = conn.SetDeadline(time.Now().Add(3 * time.Second))

	if len(dev.Points) == 0 {
		return Reading{}, fmt.Errorf("未配置数据点")
	}
	values := make(map[string]float64, len(dev.Points))
	for transactionID, point := range dev.Points {
		raw, err := readTCPRegister(conn, uint16(transactionID+1), byte(dev.Address), uint16(point.Register))
		if err != nil {
			return Reading{}, fmt.Errorf("读取点位 %s: %w", point.Name, err)
		}
		value, err := scalePoint(point, raw)
		if err != nil {
			return Reading{}, err
		}
		values[point.Name] = value
	}
	return Reading{DeviceID: dev.ID, Measurements: values, Timestamp: time.Now()}, nil
}

func buildReadHoldingRegistersRequest(transactionID uint16, unitID byte, startAddr, quantity uint16) []byte {
	frame := make([]byte, 12)
	binary.BigEndian.PutUint16(frame[0:2], transactionID)
	binary.BigEndian.PutUint16(frame[2:4], 0)
	binary.BigEndian.PutUint16(frame[4:6], 6)
	frame[6] = unitID
	frame[7] = 3
	binary.BigEndian.PutUint16(frame[8:10], startAddr)
	binary.BigEndian.PutUint16(frame[10:12], quantity)
	return frame
}

func readTCPRegister(conn net.Conn, transactionID uint16, unitID byte, register uint16) (uint16, error) {
	request := buildReadHoldingRegistersRequest(transactionID, unitID, register, 1)
	if err := writeAll(conn, request); err != nil {
		return 0, fmt.Errorf("write request: %w", err)
	}

	header := make([]byte, 7)
	if _, err := io.ReadFull(conn, header); err != nil {
		return 0, fmt.Errorf("read MBAP header: %w", err)
	}
	if binary.BigEndian.Uint16(header[0:2]) != transactionID {
		return 0, fmt.Errorf("transaction ID mismatch")
	}
	if binary.BigEndian.Uint16(header[2:4]) != 0 {
		return 0, fmt.Errorf("invalid protocol ID")
	}
	if header[6] != unitID {
		return 0, fmt.Errorf("unit ID mismatch: got %d", header[6])
	}
	length := int(binary.BigEndian.Uint16(header[4:6]))
	if length < 2 || length > 254 {
		return 0, fmt.Errorf("invalid MBAP length %d", length)
	}
	pdu := make([]byte, length-1)
	if _, err := io.ReadFull(conn, pdu); err != nil {
		return 0, fmt.Errorf("read PDU: %w", err)
	}
	if pdu[0]&0x80 != 0 {
		if len(pdu) < 2 {
			return 0, fmt.Errorf("truncated Modbus exception")
		}
		return 0, fmt.Errorf("Modbus exception 0x%02X", pdu[1])
	}
	if pdu[0] != 3 || len(pdu) != 4 || pdu[1] != 2 {
		return 0, fmt.Errorf("invalid read response")
	}
	return binary.BigEndian.Uint16(pdu[2:4]), nil
}

func writeAll(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := writer.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func scalePoint(point config.Point, raw uint16) (float64, error) {
	pointType := strings.ToLower(point.Type)
	if pointType != "" && pointType != "uint16" {
		return 0, fmt.Errorf("点位 %s: 暂不支持类型 %q", point.Name, point.Type)
	}
	scale := point.Scale
	if scale == 0 {
		scale = 1
	}
	return float64(raw) * scale, nil
}

// ---------- TCP 从站模拟器 ----------

type ModbusSlaveSimulator struct {
	addr    string
	holding map[uint16]uint16
}

func NewModbusSlaveSimulator(addr string) *ModbusSlaveSimulator {
	s := &ModbusSlaveSimulator{addr: addr, holding: make(map[uint16]uint16)}
	s.holding[0] = 12345
	return s
}

func (s *ModbusSlaveSimulator) ListenAndServe() {
	ln, err := net.Listen("tcp", s.addr)
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()
	for {
		conn, err := ln.Accept()
		if err != nil {
			log.Printf("Modbus TCP 接收连接失败: %v", err)
			continue
		}
		go s.handleConnection(conn)
	}
}

func (s *ModbusSlaveSimulator) handleConnection(conn net.Conn) {
	defer conn.Close()
	for {
		header := make([]byte, 7)
		if _, err := io.ReadFull(conn, header); err != nil {
			return
		}
		length := int(binary.BigEndian.Uint16(header[4:6]))
		if length < 2 || length > 254 {
			return
		}
		body := make([]byte, length-1)
		if _, err := io.ReadFull(conn, body); err != nil {
			return
		}
		request := append(header, body...)
		response := s.processRequest(request)
		if len(response) > 0 && writeAll(conn, response) != nil {
			return
		}
	}
}

func (s *ModbusSlaveSimulator) processRequest(req []byte) []byte {
	if len(req) < 12 || binary.BigEndian.Uint16(req[2:4]) != 0 || req[7] != 3 {
		return nil
	}
	start := binary.BigEndian.Uint16(req[8:10])
	quantity := binary.BigEndian.Uint16(req[10:12])
	if quantity == 0 || quantity > 125 {
		return nil
	}
	resp := make([]byte, 9+int(quantity)*2)
	copy(resp[0:7], req[0:7])
	resp[7] = 3
	resp[8] = byte(quantity * 2)
	for i := uint16(0); i < quantity; i++ {
		val := s.holding[start+i]
		binary.BigEndian.PutUint16(resp[9+int(i)*2:], val)
	}
	binary.BigEndian.PutUint16(resp[4:6], uint16(3+int(quantity)*2))
	return resp
}
