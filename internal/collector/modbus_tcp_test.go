package collector

import (
	"encoding/binary"
	"net"
	"testing"
)

func TestReadTCPRegisterHandlesFragmentedResponse(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	serverErr := make(chan error, 1)
	go func() {
		request := make([]byte, 12)
		if _, err := server.Read(request); err != nil {
			serverErr <- err
			return
		}
		response := []byte{0, 7, 0, 0, 0, 5, 1, 3, 2, 0x12, 0x34}
		if _, err := server.Write(response[:3]); err != nil {
			serverErr <- err
			return
		}
		_, err := server.Write(response[3:])
		serverErr <- err
	}()

	data, err := readTCPRegisters(client, 7, 1, 10, 1)
	if err != nil {
		t.Fatalf("readTCPRegisters() error = %v", err)
	}
	if len(data) != 3 || data[0] != 2 || binary.BigEndian.Uint16(data[1:]) != 0x1234 {
		t.Fatalf("unexpected register data: %x", data)
	}
	if err := <-serverErr; err != nil {
		t.Fatalf("server error = %v", err)
	}
}

func TestBuildReadHoldingRegistersRequestUsesTransactionID(t *testing.T) {
	request := buildReadHoldingRegistersRequest(42, 3, 17, 1)
	if got := binary.BigEndian.Uint16(request[0:2]); got != 42 {
		t.Fatalf("transaction ID = %d, want 42", got)
	}
}
