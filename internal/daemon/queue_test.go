package daemon

import (
	"context"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	pb "github.com/winterbear03/iot-edge-gateway/gen/telemetry/v1"
	"github.com/winterbear03/iot-edge-gateway/internal/collector"
	"github.com/winterbear03/iot-edge-gateway/internal/config"
)

type slowPublisher struct {
	gate  chan struct{}
	delay time.Duration
	ids   []string
}

func (p *slowPublisher) PublishTelemetry(_ string, msg *pb.Telemetry) error {
	if p.gate != nil {
		<-p.gate
	}
	time.Sleep(p.delay)
	p.ids = append(p.ids, msg.DeviceId)
	return nil
}
func (p *slowPublisher) PublishBoth(topic string, msg *pb.Telemetry) error {
	return p.PublishTelemetry(topic, msg)
}
func (p *slowPublisher) Disconnect() {}

func TestQueueBackpressureAndDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, err := NewManager(&config.Config{})
		if err != nil {
			t.Fatal(err)
		}
		p := &slowPublisher{gate: make(chan struct{})}
		m.publisher = p
		m.Start(t.Context())
		sent := make(chan int, 130)
		go func() {
			for i := range 130 {
				m.handleReading(collector.Reading{DeviceID: strconv.Itoa(i)})
				sent <- i
			}
		}()
		synctest.Wait()
		n := len(sent)
		close(p.gate)
		synctest.Wait()
		m.Stop()
		if n != 129 {
			t.Fatalf("while blocked: %d accepted, want 1 publishing and 128 queued", n)
		}
		if len(p.ids) != 130 {
			t.Fatalf("published %d", len(p.ids))
		}
		for i, id := range p.ids {
			if id != strconv.Itoa(i) {
				t.Fatalf("out of order at %d", i)
			}
		}
	})
}

func TestCancelUnblocksFullQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, err := NewManager(&config.Config{})
		if err != nil {
			t.Fatal(err)
		}
		p := &slowPublisher{gate: make(chan struct{})}
		m.publisher = p
		ctx, cancel := context.WithCancel(t.Context())
		m.Start(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range 130 {
				m.handleReading(collector.Reading{})
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("producer still blocked after cancellation")
		}
		close(p.gate)
		<-done
		m.Stop()
		if len(p.ids) != 129 {
			t.Fatalf("drained %d readings, want 129", len(p.ids))
		}
	})
}

func TestStopLimitsDrainTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, err := NewManager(&config.Config{})
		if err != nil {
			t.Fatal(err)
		}
		p := &slowPublisher{delay: 6 * time.Second}
		m.publisher = p
		m.Start(t.Context())
		for range 4 {
			m.handleReading(collector.Reading{})
		}
		synctest.Wait()
		m.Stop()
		if len(p.ids) != 2 {
			t.Fatalf("expected only two publishes started before 10s, got %d", len(p.ids))
		}
	})
}
