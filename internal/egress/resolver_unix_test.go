//go:build unix

package egress_test

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/netip"
	"strings"
)

const (
	dnsHeader  = 12
	dnsA       = 1
	dnsAAAA    = 28
	dnsFound   = 0x8180
	dnsNoName  = 0x8183
	dnsPointer = 0xc00c
)

// resolving is a resolver that knows only the names given, so no test asks the
// network and a name can lead wherever a rebinding one would.
func resolving(names map[string]string) *net.Resolver {
	return &net.Resolver{PreferGo: true, Dial: func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go answer(server, names)
		return client, nil
	}}
}

// answer serves DNS over one stream, each message behind its length.
func answer(conn net.Conn, names map[string]string) {
	defer func() { _ = conn.Close() }()
	var size [2]byte
	for {
		if _, err := io.ReadFull(conn, size[:]); err != nil {
			return
		}
		query := make([]byte, binary.BigEndian.Uint16(size[:]))
		if _, err := io.ReadFull(conn, query); err != nil {
			return
		}
		reply := respond(query, names)
		framed := binary.BigEndian.AppendUint16(nil, uint16(len(reply)))
		if _, err := conn.Write(append(framed, reply...)); err != nil {
			return
		}
	}
}

// question reads the name and type a query asks for, and where they end.
func question(query []byte) (name string, kind uint16, end int) {
	var labels []string
	for end = dnsHeader; query[end] != 0; end += int(query[end]) + 1 {
		labels = append(labels, string(query[end+1:end+1+int(query[end])]))
	}
	kind = binary.BigEndian.Uint16(query[end+1:])
	return strings.ToLower(strings.Join(labels, ".")), kind, end + 5
}

// record is the answer's bytes when addr is of the kind asked for.
func record(addr string, kind uint16) []byte {
	parsed, err := netip.ParseAddr(addr)
	if err != nil || parsed.Is4() && kind != dnsA || parsed.Is6() && kind != dnsAAAA {
		return nil
	}
	data := parsed.AsSlice()
	out := binary.BigEndian.AppendUint16(nil, dnsPointer)
	out = binary.BigEndian.AppendUint16(out, kind)
	out = binary.BigEndian.AppendUint16(out, 1)
	out = binary.BigEndian.AppendUint32(out, 0)
	out = binary.BigEndian.AppendUint16(out, uint16(len(data)))
	return append(out, data...)
}

func respond(query []byte, names map[string]string) []byte {
	name, kind, end := question(query)
	addr, known := names[name]
	flags, found := uint16(dnsNoName), []byte(nil)
	if known {
		flags, found = dnsFound, record(addr, kind)
	}
	reply := append([]byte(nil), query[:2]...)
	reply = binary.BigEndian.AppendUint16(reply, flags)
	reply = binary.BigEndian.AppendUint16(reply, 1)
	reply = binary.BigEndian.AppendUint16(reply, min(1, uint16(len(found))))
	reply = binary.BigEndian.AppendUint32(reply, 0)
	return append(append(reply, query[dnsHeader:end]...), found...)
}
