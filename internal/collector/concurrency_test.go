package collector

import (
	"context"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/winterbear03/iot-edge-gateway/internal/config"
)

func TestPollLimitsWorkersAndSerializesSharedEndpoint(t *testing.T) {
	a, b, c := listenDevice(t), listenDevice(t), listenDevice(t)
	devices := []config.DeviceConfig{tcpDevice("a1", a), tcpDevice("a2", a), tcpDevice("b", b), tcpDevice("c", c)}
	var got []string
	m := NewModbusCollector(devices, config.SerialConfig{}, 2, func(r Reading) { got = append(got, r.DeviceID) })
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); m.pollDevices(ctx) }()
	defer func() { cancel(); <-done }()
	first := acceptRequest(t, a)
	second := acceptRequest(t, b)
	// Both workers are blocked on replies. Neither a2 nor c may start.
	for _, l := range []*net.TCPListener{a, c} {
		l.SetDeadline(time.Now().Add(50 * time.Millisecond))
		conn, err := l.Accept()
		if err == nil {
			conn.Close()
			t.Fatal("unexpected concurrent request", l.Addr())
		}
		if e, ok := err.(net.Error); !ok || !e.Timeout() {
			t.Fatal(err)
		}
	}
	first.Close() // a failed request must not skip the next device in this group
	reply := []byte{0, 1, 0, 0, 0, 5, 1, 3, 2, 0, 42}
	for _, conn := range []net.Conn{acceptRequest(t, a), second} {
		if _, err := conn.Write(reply); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := acceptRequest(t, c).Write(reply); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("round did not finish")
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"a2", "b", "c"}) {
		t.Fatalf("readings: %v", got)
	}
}

func TestSharedSerialAndDefaultTCPGrouping(t *testing.T) {
	groups := groupDevices([]config.DeviceConfig{
		{ID: "rtu1", Protocol: "modbus", Transport: "rtu", Endpoint: "ignored"},
		{ID: "tcp1", Protocol: "modbus", Transport: "tcp"},
		{ID: "rtu2", Protocol: "modbus", Transport: "rtu"},
		{ID: "tcp2", Protocol: "modbus", Transport: "tcp", Endpoint: "127.0.0.1:502"},
	})
	if len(groups) != 2 || len(groups[0]) != 2 || len(groups[1]) != 2 ||
		groups[0][0].ID != "rtu1" || groups[0][1].ID != "rtu2" || groups[1][0].ID != "tcp1" || groups[1][1].ID != "tcp2" {
		t.Fatalf("unexpected communication groups: %+v", groups)
	}
}

func listenDevice(t *testing.T) *net.TCPListener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l.(*net.TCPListener)
}

func tcpDevice(id string, l *net.TCPListener) config.DeviceConfig {
	return config.DeviceConfig{ID: id, Protocol: "modbus", Transport: "tcp", Endpoint: l.Addr().String(), Address: 1, Points: []config.Point{{Name: "temp"}}}
}

func acceptRequest(t *testing.T, l *net.TCPListener) net.Conn {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	l.SetDeadline(deadline)
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetReadDeadline(deadline)
	if _, err := io.ReadFull(conn, make([]byte, 12)); err != nil {
		t.Fatal(err)
	}
	return conn
}

func TestIndependentEndpointCompletesDuringStalledRead(t *testing.T) {
	slow, fast := listenDevice(t), listenDevice(t)
	readings := make(chan Reading, 2)
	m := NewModbusCollector([]config.DeviceConfig{tcpDevice("slow", slow), tcpDevice("fast", fast)}, config.SerialConfig{}, 2, func(r Reading) { readings <- r })
	m.Start(t.Context())
	t.Cleanup(m.Stop)
	acceptRequest(t, slow)
	conn := acceptRequest(t, fast)
	if _, err := conn.Write([]byte{0, 1, 0, 0, 0, 5, 1, 3, 2, 0, 42}); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-readings:
		if r.DeviceID != "fast" || r.Measurements["temp"] != 42 {
			t.Fatalf("unexpected reading: %+v", r)
		}
	case <-time.After(time.Second):
		t.Fatal("fast device blocked by slow device")
	}
	done := make(chan struct{})
	go func() { m.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stop did not interrupt TCP read")
	}
}
