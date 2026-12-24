package collector

import (
	"context"

	"fmt"
	"log"
	"time"

	"github.com/winterbear03/iot-edge-gateway/internal/config"
	"go.bug.st/serial"
)

func parityFromString(p string) serial.Parity {
	switch p {
	case "even":
		return serial.EvenParity
	case "odd":
		return serial.OddParity
	default:
		return serial.NoParity
	}
}

func stopBitsFromInt(n int) serial.StopBits {
	if n == 2 {
		return serial.TwoStopBits
	}
	return serial.OneStopBit
}

func (m *ModbusCollector) ensureSerialPort() error {
	m.serialMu.Lock()
	defer m.serialMu.Unlock()

	if m.serialPort != nil {
		return nil
	}

	mode := &serial.Mode{
		BaudRate: m.serialCfg.BaudRate,
		DataBits: m.serialCfg.DataBits,
		StopBits: stopBitsFromInt(m.serialCfg.StopBits),
		Parity:   parityFromString(m.serialCfg.Parity),
	}
	port, err := serial.Open(m.serialCfg.Port, mode)
	if err != nil {
		return fmt.Errorf("打开串口 %s 失败: %w", m.serialCfg.Port, err)
	}
	m.serialPort = port
	log.Printf("串口 %s 已打开 (波特率=%d, 数据位=%d, 停止位=%d, 校验=%s)",
		m.serialCfg.Port, m.serialCfg.BaudRate, m.serialCfg.DataBits, m.serialCfg.StopBits, m.serialCfg.Parity)
	return nil
}

func (m *ModbusCollector) pollRTUDevice(ctx context.Context, dev config.DeviceConfig) (Reading, error) {
	if err := m.ensureSerialPort(); err != nil {
		if !m.serialErrLogged {
			log.Printf("RTU 初始化失败: %v (后续相同错误将被抑制)", err)
			m.serialErrLogged = true
		}
		return Reading{}, err
	}
	if m.serialErrLogged {
		log.Printf("RTU 串口已恢复")
		m.serialErrLogged = false
	}

	m.serialMu.Lock()
	defer m.serialMu.Unlock()

	if len(dev.Points) == 0 {
		return Reading{}, fmt.Errorf("未配置数据点")
	}
	timeout := charTimeout(m.serialCfg.BaudRate)
	values := make(map[string]float64, len(dev.Points))

	for _, batch := range registerBatches(dev.Points) {
		if err := ctx.Err(); err != nil {
			return Reading{}, err
		}
		data := buildReadHoldingRegistersData(batch.start, batch.quantity)
		req := encodeRTUFrame(byte(dev.Address), 3, data)

		if err := writeRTUFrame(m.serialPort, req, timeout); err != nil {
			m.closeSerialPortLocked()
			return Reading{}, fmt.Errorf("写入寄存器 %d: %w", batch.start, err)
		}

		resp, err := readRTUFrame(m.serialPort, timeout)
		if err != nil {
			m.closeSerialPortLocked()
			return Reading{}, fmt.Errorf("读取寄存器 %d: %w", batch.start, err)
		}

		unitID, funcCode, data, err := DecodeFrame(resp)
		if err != nil {
			return Reading{}, fmt.Errorf("解码寄存器 %d: %w", batch.start, err)
		}
		if unitID != byte(dev.Address) {
			return Reading{}, fmt.Errorf("寄存器 %d 响应地址不匹配: 期望 %d, 收到 %d", batch.start, dev.Address, unitID)
		}
		if funcCode&0x80 != 0 {
			if len(data) == 0 {
				return Reading{}, fmt.Errorf("寄存器 %d 返回截断的异常响应", batch.start)
			}
			return Reading{}, fmt.Errorf("寄存器 %d 返回 Modbus 异常 0x%02X", batch.start, data[0])
		}
		if funcCode != 3 {
			return Reading{}, fmt.Errorf("寄存器 %d 响应格式无效", batch.start)
		}
		if err := batch.decode(data, values); err != nil {
			return Reading{}, err
		}
	}

	return Reading{DeviceID: dev.ID, Measurements: values, Timestamp: time.Now()}, nil
}

func (m *ModbusCollector) closeSerialPortLocked() {
	if m.serialPort != nil {
		_ = m.serialPort.Close()
		m.serialPort = nil
	}
}
