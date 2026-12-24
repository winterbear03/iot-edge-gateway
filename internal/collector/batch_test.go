package collector

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"github.com/winterbear03/iot-edge-gateway/internal/config"
)

func TestTCPBatchSortedDuplicateAndGap(t *testing.T) {
	l := listenDevice(t)
	dev := tcpDevice("sensor", l)
	dev.Points = []config.Point{{Name: "b", Register: 11, Scale: 0.5}, {Name: "a", Register: 10}, {Name: "copy", Register: 10, Scale: 2}, {Name: "c", Register: 13}}
	m := &ModbusCollector{}
	ctx := t.Context()
	result := make(chan Reading, 1)
	go func() { r, _ := m.pollTCPDevice(ctx, dev); result <- r }()
	l.SetDeadline(time.Now().Add(time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	for i, want := range [][]byte{{0, 10, 0, 2}, {0, 13, 0, 1}} {
		req := make([]byte, 12)
		if _, err := io.ReadFull(conn, req); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(req[8:], want) {
			t.Fatalf("request %d: %v, want %v", i, req[8:], want)
		}
		resp := [][]byte{{0, 1, 0, 0, 0, 7, 1, 3, 4, 0, 5, 0, 9}, {0, 2, 0, 0, 0, 5, 1, 3, 2, 0, 7}}
		if _, err := conn.Write(resp[i]); err != nil {
			t.Fatal(err)
		}
	}
	v := (<-result).Measurements
	if v["a"] != 5 || v["copy"] != 10 || v["b"] != 4.5 || v["c"] != 7 {
		t.Fatalf("values: %v", v)
	}
}

type batchPort struct {
	bytes.Reader
	requests [][2]uint16
	short    bool
}

func (p *batchPort) Close() error                       { return nil }
func (p *batchPort) SetReadTimeout(time.Duration) error { return nil }
func (p *batchPort) Write(req []byte) (int, error) {
	start, n := binary.BigEndian.Uint16(req[2:]), binary.BigEndian.Uint16(req[4:])
	p.requests = append(p.requests, [2]uint16{start, n})
	if p.short {
		n = 1
	}
	data := make([]byte, 1+2*int(n))
	data[0] = byte(2 * n)
	for i := range int(n) {
		binary.BigEndian.PutUint16(data[1+2*i:], uint16(i+1))
	}
	p.Reset(encodeRTUFrame(1, 3, data))
	return len(req), nil
}

func TestRTUBatchLimitAndShortReply(t *testing.T) {
	port := &batchPort{}
	m := &ModbusCollector{serialPort: port, serialCfg: config.SerialConfig{BaudRate: 19200}}
	d := config.DeviceConfig{Address: 1}
	for i := range 126 {
		d.Points = append(d.Points, config.Point{Name: string(rune('a' + i)), Register: 65410 + i})
	}
	r, err := m.pollRTUDevice(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	if len(port.requests) != 2 || port.requests[0] != [2]uint16{65410, 125} || port.requests[1] != [2]uint16{65535, 1} || len(r.Measurements) != 126 || r.Measurements[string(rune('a'+124))] != 125 {
		t.Fatalf("unexpected batches: %v", port.requests)
	}
	port.short = true
	if _, err = m.pollRTUDevice(t.Context(), d); err == nil {
		t.Fatal("accepted incomplete batch")
	}
}
