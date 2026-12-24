package collector

import (
	"cmp"
	"encoding/binary"
	"fmt"
	"slices"

	"github.com/winterbear03/iot-edge-gateway/internal/config"
)

type registerBatch struct {
	start, quantity uint16
	points          []config.Point
}

// FC03 allows at most 125 registers. Never read an unconfigured gap.
func registerBatches(points []config.Point) []registerBatch {
	sorted := slices.Clone(points)
	slices.SortFunc(sorted, func(a, b config.Point) int { return cmp.Compare(a.Register, b.Register) })
	var batches []registerBatch
	for len(sorted) > 0 {
		start, end := sorted[0].Register, sorted[0].Register
		n := 1
		for n < len(sorted) {
			next := sorted[n].Register
			if next > end+1 || next-start >= 125 {
				break
			}
			end = next
			n++
		}
		batches = append(batches, registerBatch{uint16(start), uint16(end - start + 1), sorted[:n]})
		sorted = sorted[n:]
	}
	return batches
}

func (b registerBatch) decode(data []byte, values map[string]float64) error {
	size := 2 * int(b.quantity)
	if len(data) != size+1 || int(data[0]) != size {
		return fmt.Errorf("寄存器 %d 响应长度错误，期望 %d 字节数据", b.start, size)
	}
	for _, point := range b.points {
		offset := 1 + 2*(point.Register-int(b.start))
		value, err := scalePoint(point, binary.BigEndian.Uint16(data[offset:]))
		if err != nil {
			return err
		}
		values[point.Name] = value
	}
	return nil
}
