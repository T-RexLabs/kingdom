package netaccess

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"testing"
)

const approvedHost = "approved.example"

func TestReadApprovedClientHelloAcceptsFragmentation(t *testing.T) {
	full := clientHello(approvedHost)
	hello := full[5:]
	var fragmented []byte
	for _, chunk := range [][]byte{hello[:2], hello[2:20], hello[20:]} {
		fragmented = append(fragmented, tlsRecord(chunk)...)
	}
	reader := bufio.NewReader(bytes.NewReader(append(bytes.Clone(fragmented), 'X')))
	returned, err := readApprovedClientHello(reader, approvedHost)
	if err != nil || !bytes.Equal(returned, fragmented) {
		t.Fatalf("fragmented TLS hello was not preserved: %v", err)
	}
	if next, err := reader.ReadByte(); err != nil || next != 'X' {
		t.Fatalf("TLS parser consumed extra input: %q %v", next, err)
	}
}

func clientHello(hostname string) []byte { return makeClientHello(hostname, nil) }

func makeClientHello(hostname string, extraExtensions []byte) []byte {
	hello := make([]byte, 34)
	hello[0], hello[1] = 3, 3
	hello = append(hello, 0, 0, 2, 0x13, 1, 1, 0)
	serverName := append([]byte{0, 0, byte(len(hostname))}, hostname...)
	serverNameList := append([]byte{0, byte(len(serverName))}, serverName...)
	extensions := append([]byte{0, 0, 0, byte(len(serverNameList))}, serverNameList...)
	extensions = append(extensions, extraExtensions...)
	hello = binary.BigEndian.AppendUint16(hello, uint16(len(extensions)))
	hello = append(hello, extensions...)
	return tlsRecord(append([]byte{1, 0, 0, byte(len(hello))}, hello...))
}

func tlsRecord(payload []byte) []byte {
	record := binary.BigEndian.AppendUint16([]byte{22, 3, 1}, uint16(len(payload)))
	return append(record, payload...)
}
