package capture

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func gr59TestIPv4(ihl, totalLen int, id uint16, proto, ttl uint8, src, dst [4]byte) []byte {
	h := make([]byte, ihl)
	h[0] = 0x40 | byte(ihl/4)
	binary.BigEndian.PutUint16(h[2:4], uint16(totalLen))
	binary.BigEndian.PutUint16(h[4:6], id)
	h[8] = ttl
	h[9] = proto
	copy(h[12:16], src[:])
	copy(h[16:20], dst[:])
	for i := 20; i < ihl; i++ {
		h[i] = 0x01 // NOP-style IP options padding
	}
	return h
}

func gr59TestTCP(dataOffset, flags uint8, srcPort, dstPort uint16, seq, ack uint32, window uint16) []byte {
	h := make([]byte, int(dataOffset)*4)
	binary.BigEndian.PutUint16(h[0:2], srcPort)
	binary.BigEndian.PutUint16(h[2:4], dstPort)
	binary.BigEndian.PutUint32(h[4:8], seq)
	binary.BigEndian.PutUint32(h[8:12], ack)
	h[12] = dataOffset << 4
	h[13] = flags
	binary.BigEndian.PutUint16(h[14:16], window)
	for i := tcpMinHeaderLen; i < len(h); i++ {
		h[i] = 0x01 // NOP-style TCP options padding
	}
	return h
}

func gr59TestUDP(srcPort, dstPort, length uint16) []byte {
	h := make([]byte, udpHeaderLen)
	binary.BigEndian.PutUint16(h[0:2], srcPort)
	binary.BigEndian.PutUint16(h[2:4], dstPort)
	binary.BigEndian.PutUint16(h[4:6], length)
	return h
}

func gr59Join(parts ...[]byte) []byte {
	var out []byte
	for _, part := range parts {
		out = append(out, part...)
	}
	return out
}

func TestGR59ParseIPv4TCPWithHeaderOptions(t *testing.T) {
	const ihl = 24
	payload := []byte("hello")
	tcp := gr59TestTCP(6, 0x12, 51234, 443, 0x11223344, 0x55667788, 64240)
	raw := gr59Join(
		gr59TestIPv4(ihl, ihl+len(tcp)+len(payload), 0x1234, ipProtoTCP, 64, [4]byte{192, 0, 2, 10}, [4]byte{198, 51, 100, 20}),
		tcp,
		payload,
	)
	stamp := time.Date(2026, 12, 13, 10, 30, 0, 0, time.UTC)
	view := parsePacketView(PacketRecord{
		Seq:         42,
		Timestamp:   stamp,
		Direction:   DirUp,
		TotalLen:    999,
		CapturedLen: len(raw),
		Raw:         raw,
	})

	if !view.HasIPv4 || view.IPVersion != 4 || view.IPIHL != ihl {
		t.Fatalf("IPv4 header: has=%v version=%d ihl=%d", view.HasIPv4, view.IPVersion, view.IPIHL)
	}
	if view.IPTotalLen != uint16(len(raw)) || view.IPID != 0x1234 || view.IPTTL != 64 || view.IPProto != ipProtoTCP {
		t.Fatalf("IPv4 fields: total=%d id=%#x ttl=%d proto=%d", view.IPTotalLen, view.IPID, view.IPTTL, view.IPProto)
	}
	if view.IPSrc != "192.0.2.10" || view.IPDst != "198.51.100.20" {
		t.Fatalf("IPv4 addresses: %q -> %q", view.IPSrc, view.IPDst)
	}
	if view.Src != view.IPSrc || view.Dst != view.IPDst || view.L4Proto != TCP {
		t.Fatalf("missing endpoint backfill: src=%q dst=%q l4=%q", view.Src, view.Dst, view.L4Proto)
	}
	if !view.HasTCP || view.HasUDP {
		t.Fatalf("transport flags: tcp=%v udp=%v", view.HasTCP, view.HasUDP)
	}
	if view.TCPSrcPort != 51234 || view.TCPDstPort != 443 {
		t.Fatalf("TCP ports: %d -> %d", view.TCPSrcPort, view.TCPDstPort)
	}
	if view.TCPSeq != 0x11223344 || view.TCPAck != 0x55667788 || view.TCPWindow != 64240 {
		t.Fatalf("TCP numbers: seq=%#x ack=%#x window=%d", view.TCPSeq, view.TCPAck, view.TCPWindow)
	}
	if view.TCPFlags != 0x12 || view.TCPFlagsText != "SYN,ACK" {
		t.Fatalf("TCP flags: %#x %q", view.TCPFlags, view.TCPFlagsText)
	}
	if view.PayloadOffset != ihl+len(tcp) || view.PayloadLen != len(payload) {
		t.Fatalf("payload: offset=%d len=%d", view.PayloadOffset, view.PayloadLen)
	}
	if view.PayloadText != "hello" {
		t.Fatalf("payload text: %q", view.PayloadText)
	}
	if view.RawHex != formatHexDump(raw) || view.PayloadHex != formatHexDump(payload) {
		t.Fatal("hex dumps do not match their inputs")
	}
	if view.Seq != 42 || !view.Timestamp.Equal(stamp) || view.TotalLen != 999 || view.CapturedLen != len(raw) {
		t.Fatalf("metadata not copied: %+v", view)
	}
	if view.Sniff == nil && view.AppProto != AppUnknown {
		t.Fatalf("AppProto changed without sniff data: %q", view.AppProto)
	}
	if view.Sniff != nil && view.AppProto != view.Sniff.Proto {
		t.Fatalf("AppProto %q not synced with sniff %q", view.AppProto, view.Sniff.Proto)
	}
}

func TestGR59ParseIPv4TCPFlagsCombinations(t *testing.T) {
	cases := []struct {
		flags uint8
		want  string
	}{
		{0x00, ""},
		{0x02, "SYN"},
		{0x12, "SYN,ACK"},
		{0x18, "PSH,ACK"},
		{0x11, "FIN,ACK"},
		{0x04, "RST"},
		{0x3f, "FIN,SYN,RST,PSH,ACK,URG"},
		{0xff, "FIN,SYN,RST,PSH,ACK,URG,ECE,CWR"},
	}
	for _, tc := range cases {
		if got := tcpFlagsText(tc.flags); got != tc.want {
			t.Errorf("tcpFlagsText(%#02x) = %q, want %q", tc.flags, got, tc.want)
		}
	}

	tcp := gr59TestTCP(5, 0x18, 1000, 80, 1, 2, 512)
	raw := gr59Join(gr59TestIPv4(20, 20+len(tcp), 7, ipProtoTCP, 48, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}), tcp)
	view := parsePacketView(PacketRecord{Raw: raw})
	if view.TCPFlags != 0x18 || view.TCPFlagsText != "PSH,ACK" || view.PayloadLen != 0 || view.PayloadOffset != 40 {
		t.Fatalf("view flags/payload: %#x %q offset=%d len=%d", view.TCPFlags, view.TCPFlagsText, view.PayloadOffset, view.PayloadLen)
	}
}

func TestGR59ParseIPv4UDP(t *testing.T) {
	payload := []byte("ping")
	udp := gr59TestUDP(5353, 53, uint16(udpHeaderLen+len(payload)))
	raw := gr59Join(
		gr59TestIPv4(20, 20+len(udp)+len(payload), 0x00ff, ipProtoUDP, 128, [4]byte{10, 1, 2, 3}, [4]byte{8, 8, 8, 8}),
		udp,
		payload,
	)
	view := parsePacketView(PacketRecord{Raw: raw, Direction: DirDown})

	if !view.HasIPv4 || !view.HasUDP || view.HasTCP {
		t.Fatalf("header flags: ipv4=%v udp=%v tcp=%v", view.HasIPv4, view.HasUDP, view.HasTCP)
	}
	if view.L4Proto != UDP || view.Src != "10.1.2.3" || view.Dst != "8.8.8.8" {
		t.Fatalf("backfill: l4=%q %q -> %q", view.L4Proto, view.Src, view.Dst)
	}
	if view.UDPSrcPort != 5353 || view.UDPDstPort != 53 || view.UDPLen != uint16(udpHeaderLen+len(payload)) {
		t.Fatalf("UDP fields: %d -> %d len=%d", view.UDPSrcPort, view.UDPDstPort, view.UDPLen)
	}
	if view.PayloadOffset != 20+udpHeaderLen || view.PayloadLen != len(payload) || view.PayloadText != "ping" {
		t.Fatalf("payload: offset=%d len=%d text=%q", view.PayloadOffset, view.PayloadLen, view.PayloadText)
	}
}

func TestGR59ParseProxyPayload(t *testing.T) {
	full := []byte("POST /submit HTTP/1.1\r\nHost: example.com\r\n\r\n")
	cases := []struct {
		name   string
		offset int
		want   []byte
		wantAt int
	}{
		{"zero offset", 0, full, 0},
		{"mid offset", 5, full[5:], 5},
		{"offset at end", len(full), nil, len(full)},
		{"offset past end clamps to zero", len(full) + 5, full, 0},
		{"negative offset clamps to zero", -3, full, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := parsePacketView(PacketRecord{
				Direction:     DirUp,
				L4Proto:       TCP,
				AppProto:      AppHTTP,
				PayloadOffset: tc.offset,
				Raw:           full,
			})
			if view.HasIPv4 || view.HasTCP || view.HasUDP {
				t.Fatalf("plain payload parsed as headers: %+v", view)
			}
			if view.AppProto != AppHTTP {
				t.Fatalf("AppProto = %q, want http", view.AppProto)
			}
			if view.PayloadOffset != tc.wantAt || view.PayloadLen != len(tc.want) {
				t.Fatalf("payload window: offset=%d len=%d want %d/%d", view.PayloadOffset, view.PayloadLen, tc.wantAt, len(tc.want))
			}
			if view.PayloadText != string(tc.want) {
				t.Fatalf("payload text = %q, want %q", view.PayloadText, string(tc.want))
			}
			if view.PayloadHex != formatHexDump(tc.want) {
				t.Fatal("payload hex mismatch")
			}
		})
	}

	// A short HTTP fragment stays below the IPv4 minimum length and is kept
	// verbatim as payload.
	fragment := []byte("GET / HTTP/1.1")
	view := parsePacketView(PacketRecord{Raw: fragment, PayloadOffset: 0})
	if view.HasIPv4 || view.PayloadLen != len(fragment) || view.PayloadText != string(fragment) {
		t.Fatalf("fragment: ipv4=%v len=%d text=%q", view.HasIPv4, view.PayloadLen, view.PayloadText)
	}
}

// Proxy-mode plaintext HTTP records are L4 payloads, but "GET ..." ('G'=0x47,
// IHL 28) and "HTTP/1.1 ..." ('H'=0x48, IHL 32) share the IPv4 version nibble.
// They must never be parsed as IPv4 headers.
func TestGR59ParseASCIIPayloadIsNotIPv4(t *testing.T) {
	payloads := [][]byte{
		[]byte("GET /index.html HTTP/1.1\r\nHost: example.com\r\n\r\n"),
		[]byte("HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\n\r\n"),
	}
	for _, raw := range payloads {
		if len(raw) < 40 {
			t.Fatalf("fixture %q is %d bytes, want at least 40", raw[:8], len(raw))
		}
		for _, l4 := range []Protocol{TCP, ""} {
			view := parsePacketView(PacketRecord{
				Direction:     DirUp,
				L4Proto:       l4,
				PayloadOffset: 0,
				Raw:           raw,
			})
			if view.HasIPv4 || view.HasTCP || view.HasUDP {
				t.Fatalf("payload %q l4=%q parsed as headers: %+v", raw[:8], l4, view)
			}
			if view.PayloadOffset != 0 || view.PayloadLen != len(raw) || view.PayloadText != string(raw) {
				t.Fatalf("payload %q l4=%q window: offset=%d len=%d text=%q",
					raw[:8], l4, view.PayloadOffset, view.PayloadLen, view.PayloadText)
			}
		}
	}
}

func TestGR59ParseIPv4GuardRequiresConsistentHints(t *testing.T) {
	wire := gr59Join(
		gr59TestIPv4(20, 40, 5, ipProtoTCP, 64, [4]byte{192, 0, 2, 9}, [4]byte{192, 0, 2, 10}),
		gr59TestTCP(5, 0x10, 1, 2, 3, 4, 5),
	)
	// Records explicitly marked as proxy HTTP/CONNECT are never IPv4, even when
	// the bytes form a valid header.
	for _, l4 := range []Protocol{HTTP, CONNECT} {
		view := parsePacketView(PacketRecord{Raw: wire, L4Proto: l4, PayloadOffset: 0})
		if view.HasIPv4 || view.HasTCP || view.PayloadLen != len(wire) {
			t.Fatalf("l4=%q parsed as IPv4: ipv4=%v tcp=%v len=%d", l4, view.HasIPv4, view.HasTCP, view.PayloadLen)
		}
	}

	// A transport hint must agree with the IP protocol byte.
	mismatch := gr59Join(
		gr59TestIPv4(20, 28, 6, ipProtoUDP, 64, [4]byte{192, 0, 2, 11}, [4]byte{192, 0, 2, 12}),
		gr59TestUDP(1000, 2000, 8),
	)
	if view := parsePacketView(PacketRecord{Raw: mismatch, L4Proto: TCP}); view.HasIPv4 {
		t.Fatal("TCP hint accepted a UDP IP protocol byte")
	}

	// A declared total length below the header length is not IPv4.
	shortTotal := append([]byte(nil), wire...)
	binary.BigEndian.PutUint16(shortTotal[2:4], 10)
	if view := parsePacketView(PacketRecord{Raw: shortTotal}); view.HasIPv4 {
		t.Fatal("IP total length below IHL accepted as IPv4")
	}
}

func TestGR59ParseTruncatedAndMalformedPackets(t *testing.T) {
	validTCP := gr59Join(
		gr59TestIPv4(20, 44, 1, ipProtoTCP, 64, [4]byte{192, 0, 2, 1}, [4]byte{192, 0, 2, 2}),
		gr59TestTCP(5, 0x10, 1234, 80, 9, 10, 100),
		[]byte("data"),
	)
	udpPrefix := gr59Join(
		gr59TestIPv4(20, 33, 2, ipProtoUDP, 64, [4]byte{192, 0, 2, 3}, [4]byte{192, 0, 2, 4}),
		gr59TestUDP(4000, 53, 13),
	)
	icmp := gr59Join(
		gr59TestIPv4(20, 24, 3, 1, 64, [4]byte{192, 0, 2, 5}, [4]byte{192, 0, 2, 6}),
		[]byte{8, 0, 0, 0},
	)

	cases := []struct {
		name       string
		raw        []byte
		hasIPv4    bool
		hasTCP     bool
		hasUDP     bool
		payloadLen int
	}{
		{"empty", nil, false, false, false, 0},
		{"shorter than IPv4 header", []byte{0x45, 0x00, 0x00, 0x28}, false, false, false, 4},
		{"IHL below minimum", append([]byte{0x44}, make([]byte, 39)...), false, false, false, 40},
		{"IHL past captured bytes", append([]byte{0x4f}, make([]byte, 23)...), false, false, false, 24},
		{"truncated TCP header", validTCP[:39], true, false, false, 0},
		{"truncated UDP header", udpPrefix[:27], true, false, false, 0},
		{"ICMP has no parsed transport", icmp, true, false, false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			view := parsePacketView(PacketRecord{Raw: tc.raw, PayloadOffset: 0})
			if view.HasIPv4 != tc.hasIPv4 || view.HasTCP != tc.hasTCP || view.HasUDP != tc.hasUDP {
				t.Fatalf("flags: ipv4=%v tcp=%v udp=%v", view.HasIPv4, view.HasTCP, view.HasUDP)
			}
			if view.PayloadLen != tc.payloadLen {
				t.Fatalf("payload len = %d, want %d", view.PayloadLen, tc.payloadLen)
			}
		})
	}

	// A TCP data offset beyond the captured bytes clamps the payload window to
	// the end of the buffer instead of slicing out of range.
	hugeTCP := gr59TestTCP(5, 0x10, 1, 2, 3, 4, 5)
	hugeTCP[12] = 15 << 4 // data offset points 40 bytes past the captured frame
	hugeOffset := gr59Join(
		gr59TestIPv4(20, 42, 4, ipProtoTCP, 64, [4]byte{192, 0, 2, 7}, [4]byte{192, 0, 2, 8}),
		hugeTCP,
		[]byte("xy"),
	)
	view := parsePacketView(PacketRecord{Raw: hugeOffset})
	if !view.HasTCP || view.PayloadOffset != len(hugeOffset) || view.PayloadLen != 0 {
		t.Fatalf("clamped TCP offset: offset=%d len=%d raw=%d", view.PayloadOffset, view.PayloadLen, len(hugeOffset))
	}

	// Every truncation of a valid packet must parse without panicking and keep
	// the payload window inside the captured bytes.
	for i := 0; i <= len(validTCP); i++ {
		prefix := append([]byte(nil), validTCP[:i]...)
		got := parsePacketView(PacketRecord{Raw: prefix, PayloadOffset: 5})
		if got.PayloadOffset < 0 || got.PayloadOffset > i {
			t.Fatalf("prefix %d: PayloadOffset %d out of range", i, got.PayloadOffset)
		}
		if got.PayloadLen < 0 || got.PayloadOffset+got.PayloadLen > i {
			t.Fatalf("prefix %d: payload window offset=%d len=%d", i, got.PayloadOffset, got.PayloadLen)
		}
	}
}

func TestGR59FormatHexDumpCanonicalLine(t *testing.T) {
	data := []byte("GET / HTTP/1.1\r\n")
	if len(data) != 16 {
		t.Fatalf("test data is %d bytes, want 16", len(data))
	}
	want := "0000  47 45 54 20 2f 20 48 54  54 50 2f 31 2e 31 0d 0a  |GET / HTTP/1.1..|"
	if got := formatHexDump(data); got != want {
		t.Fatalf("hex dump mismatch:\n got: %q\nwant: %q", got, want)
	}
	if formatHexDump(nil) != "" || formatHexDump([]byte{}) != "" {
		t.Fatal("empty input must produce an empty dump")
	}
}

func TestGR59FormatHexDumpRowsAndPadding(t *testing.T) {
	data := []byte("GET / HTTP/1.1\r\nX")
	out := formatHexDump(data)
	lines := strings.Split(out, "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2:\n%s", len(lines), out)
	}
	if !strings.HasPrefix(lines[0], "0000  ") || !strings.HasPrefix(lines[1], "0010  ") {
		t.Fatalf("row offsets wrong:\n%s", out)
	}
	for i, line := range lines {
		if idx := strings.Index(line, "|"); idx != 56 {
			t.Fatalf("line %d pipe at %d, want 56: %q", i, idx, line)
		}
		if !strings.HasSuffix(line, "|") {
			t.Fatalf("line %d lacks closing ASCII bar: %q", i, line)
		}
	}
	if !strings.HasSuffix(lines[1], "|X|") {
		t.Fatalf("last row ASCII = %q", lines[1])
	}
	if !strings.Contains(lines[1], "58") {
		t.Fatalf("last row hex missing byte: %q", lines[1])
	}
	if strings.HasSuffix(out, "\n") {
		t.Fatal("dump must not end with a newline")
	}

	// A short row keeps the same hex field width as a full row.
	short := formatHexDump([]byte("abc"))
	if strings.Index(short, "|") != 56 || !strings.HasSuffix(short, "|abc|") {
		t.Fatalf("short row layout: %q", short)
	}
	if strings.ContainsAny(short, "\n") {
		t.Fatalf("short row must stay on one line: %q", short)
	}

	// Bytes above 0x7e and non-printing controls render as '.'; hex is
	// lowercase and offsets widen past 0xFFF0.
	wide := make([]byte, 16*17)
	wide[0] = 0xab
	wide[1] = 0x00
	wide[16*16] = 0xff
	wideOut := formatHexDump(wide)
	wideLines := strings.Split(wideOut, "\n")
	if len(wideLines) != 17 {
		t.Fatalf("got %d wide rows, want 17", len(wideLines))
	}
	if !strings.Contains(wideLines[0], "ab 00 ") || !strings.HasSuffix(wideLines[0], "|.."+strings.Repeat(".", 14)+"|") {
		t.Fatalf("binary row formatting: %q", wideLines[0])
	}
	if !strings.HasPrefix(wideLines[16], "0100  ") {
		t.Fatalf("offset did not widen: %q", wideLines[16])
	}
}

func TestGR59FormatPrintablePayload(t *testing.T) {
	utf8Text := []byte("你好\r\n\t\x00\xff世界")
	if got, want := formatPrintablePayload(utf8Text, 0), "你好\r\n\t..世界"; got != want {
		t.Fatalf("printable payload = %q, want %q", got, want)
	}

	long := []byte(strings.Repeat("A", 100) + "\x00")
	if got, want := formatPrintablePayload(long, 10), "AAAAAAAAAA\n... truncated 91 bytes"; got != want {
		t.Fatalf("truncated payload = %q, want %q", got, want)
	}

	// The cut backs off a split multi-byte rune instead of emitting dots for
	// the broken bytes.
	split := append([]byte(strings.Repeat("A", 8191)), []byte("é tail")...)
	got := formatPrintablePayload(split, 8192)
	if !strings.HasPrefix(got, strings.Repeat("A", 8191)) || !strings.HasSuffix(got, "\n... truncated 7 bytes") {
		t.Fatalf("rune-boundary truncation wrong: len=%d tail=%q", len(got), got[len(got)-32:])
	}
	if strings.Contains(got, "é") {
		t.Fatal("truncation kept a split multi-byte rune")
	}

	if formatPrintablePayload(nil, 10) != "" {
		t.Fatal("empty payload must render empty")
	}
}

func gr59TestPacket(seq, flowID uint64, src, dst string, l4 Protocol, app AppProto, dir PacketDirection, summary string, raw []byte) PacketRecord {
	return PacketRecord{
		Seq:       seq,
		FlowID:    flowID,
		Src:       src,
		Dst:       dst,
		L4Proto:   l4,
		AppProto:  app,
		Direction: dir,
		Summary:   summary,
		Raw:       raw,
	}
}

func gr59SeqIDs(packets []PacketRecord) []uint64 {
	ids := make([]uint64, len(packets))
	for i, pkt := range packets {
		ids[i] = pkt.Seq
	}
	return ids
}

func gr59WantSeqs(t *testing.T, got []PacketRecord, want ...uint64) {
	t.Helper()
	ids := gr59SeqIDs(got)
	if len(ids) != len(want) {
		t.Fatalf("matched %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("matched %v, want %v", ids, want)
		}
	}
}

func TestGR59FilterPacketsConditions(t *testing.T) {
	packets := []PacketRecord{
		gr59TestPacket(1, 7, "192.0.2.10:50000", "1.1.1.1:443", TCP, AppHTTPS, DirUp, "TLS handshake", []byte("\x16\x03\x01GET /x HTTP/1.1")),
		gr59TestPacket(2, 8, "10.0.0.5:51000", "8.8.8.8:53", UDP, AppDNS, DirDown, "DNS query example.com", []byte{0x00, 0x01, 0x7f}),
		gr59TestPacket(3, 7, "192.0.2.10:50001", "1.1.1.1:80", TCP, AppHTTP, DirDown, "GET response", []byte("HTTP/1.1 200 OK\r\n")),
		gr59TestPacket(4, 9, "Example.COM:8080", "203.0.113.9:443", TCP, AppTCP, DirUp, "raw tcp", []byte{0xde, 0xad, 0xbe, 0xef}),
		gr59TestPacket(5, 10, "172.16.0.1:6000", "172.16.0.2:6001", UDP, AppUnknown, DirUp, "", nil),
	}

	cases := []struct {
		name   string
		filter PacketFilter
		want   []uint64
	}{
		{"no conditions", PacketFilter{}, []uint64{1, 2, 3, 4, 5}},
		{"flow id", PacketFilter{FlowID: 7}, []uint64{1, 3}},
		{"endpoint exact host and port", PacketFilter{Endpoint: "1.1.1.1:443"}, []uint64{1}},
		{"endpoint port only", PacketFilter{Endpoint: ":443"}, []uint64{1, 4}},
		{"endpoint case insensitive", PacketFilter{Endpoint: "example.com"}, []uint64{4}},
		{"endpoint source prefix", PacketFilter{Endpoint: "192.0.2.10"}, []uint64{1, 3}},
		{"app https", PacketFilter{AppProto: AppHTTPS}, []uint64{1}},
		{"app tcp bucket", PacketFilter{AppProto: AppTCP}, []uint64{1, 3, 4}},
		{"app udp bucket", PacketFilter{AppProto: AppUDP}, []uint64{2, 5}},
		{"direction down", PacketFilter{Direction: DirDown}, []uint64{2, 3}},
		{"query summary", PacketFilter{Query: "dns"}, []uint64{2}},
		{"query summary case insensitive", PacketFilter{Query: "TLS"}, []uint64{1}},
		{"query raw printable run", PacketFilter{Query: "get /x"}, []uint64{1}},
		{"query raw response", PacketFilter{Query: "200 ok"}, []uint64{3}},
		{"query address", PacketFilter{Query: "1.1.1.1"}, []uint64{1, 3}},
		{"query app proto text", PacketFilter{Query: "https"}, []uint64{1}},
		{"query binary byte is not printable", PacketFilter{Query: "\x00"}, nil},
		{"query non-ascii raw bytes do not match", PacketFilter{Query: "dead"}, nil},
		{"limit", PacketFilter{Limit: 2}, []uint64{1, 2}},
		{"all conditions combined", PacketFilter{
			FlowID: 7, Endpoint: ":80", AppProto: AppHTTP, Direction: DirDown, Query: "200",
		}, []uint64{3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gr59WantSeqs(t, filterPackets(packets, tc.filter), tc.want...)
		})
	}
}

func TestGR59FilterPacketsDeepCopies(t *testing.T) {
	packets := []PacketRecord{
		gr59TestPacket(1, 1, "10.0.0.1:1", "10.0.0.2:2", TCP, AppUnknown, DirUp, "", []byte("original")),
		gr59TestPacket(2, 2, "10.0.0.3:3", "10.0.0.4:4", UDP, AppUnknown, DirDown, "", []byte("second")),
	}
	all := filterPackets(packets, PacketFilter{})
	gr59WantSeqs(t, all, 1, 2)

	all[0].Raw[0] = 'X'
	if packets[0].Raw[0] != 'o' {
		t.Fatal("mutating a filtered packet changed the source record")
	}
	packets[1].Raw[0] = 'Y'
	if all[1].Raw[0] != 's' {
		t.Fatal("source mutation after filtering changed the filtered copy")
	}
	if string(all[0].Raw) != "Xriginal" || string(packets[0].Raw) != "original" {
		t.Fatalf("filtered copy not isolated: copy=%q source=%q", all[0].Raw, packets[0].Raw)
	}
	if all[0].FlowID != packets[0].FlowID || all[1].Dst != packets[1].Dst {
		t.Fatal("filtered copies lost record fields")
	}
	if got := filterPackets(nil, PacketFilter{}); len(got) != 0 {
		t.Fatalf("nil input returned %d packets", len(got))
	}
}

func TestGR59PacketViewRegistration(t *testing.T) {
	view := ParsePacketView(PacketRecord{Raw: []byte("abc"), PayloadOffset: 0})
	if view.PayloadLen != 3 || view.PayloadText != "abc" {
		t.Fatalf("registered parser not used: %+v", view)
	}
	if got := FormatHexDump([]byte{0x01}); !strings.HasSuffix(got, "|.|") {
		t.Fatalf("registered formatter not used: %q", got)
	}
	packets := []PacketRecord{gr59TestPacket(9, 9, "a:1", "b:2", TCP, AppUnknown, DirUp, "", nil)}
	gr59WantSeqs(t, FilterPackets(packets, PacketFilter{FlowID: 9}), 9)
}
