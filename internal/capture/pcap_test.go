package capture

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// gr59pTCP builds a minimal IPv4 + TCP frame for reader tests. Checksums are
// intentionally left zero: the reader must not require them to be valid.
func gr59pTCP(src, dst [4]byte, sport, dport uint16, flags uint8, seq uint32, payload []byte) []byte {
	total := pcapIPv4MinHeaderLen + pcapTCPMinHeaderLen + len(payload)
	frame := make([]byte, total)
	frame[0] = 0x45
	binary.BigEndian.PutUint16(frame[2:4], uint16(total))
	frame[8] = 64
	frame[9] = 6
	copy(frame[12:16], src[:])
	copy(frame[16:20], dst[:])
	l4 := frame[pcapIPv4MinHeaderLen:]
	binary.BigEndian.PutUint16(l4[0:2], sport)
	binary.BigEndian.PutUint16(l4[2:4], dport)
	binary.BigEndian.PutUint32(l4[4:8], seq)
	l4[12] = 5 << 4
	l4[13] = flags
	binary.BigEndian.PutUint16(l4[14:16], 65535)
	copy(l4[pcapTCPMinHeaderLen:], payload)
	return frame
}

func gr59pUDP(src, dst [4]byte, sport, dport uint16, payload []byte) []byte {
	total := pcapIPv4MinHeaderLen + pcapUDPMinHeaderLen + len(payload)
	frame := make([]byte, total)
	frame[0] = 0x45
	binary.BigEndian.PutUint16(frame[2:4], uint16(total))
	frame[8] = 64
	frame[9] = 17
	copy(frame[12:16], src[:])
	copy(frame[16:20], dst[:])
	l4 := frame[pcapIPv4MinHeaderLen:]
	binary.BigEndian.PutUint16(l4[0:2], sport)
	binary.BigEndian.PutUint16(l4[2:4], dport)
	binary.BigEndian.PutUint16(l4[4:6], uint16(pcapUDPMinHeaderLen+len(payload)))
	copy(l4[pcapUDPMinHeaderLen:], payload)
	return frame
}

func gr59pEthernetFrame(vlan bool, ip []byte) []byte {
	frame := append([]byte{}, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11)
	if vlan {
		frame = append(frame, 0x81, 0x00, 0x00, 0x64)
	}
	frame = append(frame, 0x08, 0x00)
	return append(frame, ip...)
}

func gr59pFamilyFrame(networkOrder bool, family uint32, ip []byte) []byte {
	header := make([]byte, pcapFamilyHdrLen)
	if networkOrder {
		binary.BigEndian.PutUint32(header, family)
	} else {
		binary.LittleEndian.PutUint32(header, family)
	}
	return append(header, ip...)
}

func gr59pPCAPFile(order binary.ByteOrder, magic, linkType uint32, frames [][]byte, times []time.Time) []byte {
	var buf bytes.Buffer
	header := make([]byte, pcapGlobalHeaderLen)
	order.PutUint32(header[0:4], magic)
	order.PutUint16(header[4:6], 2)
	order.PutUint16(header[6:8], 4)
	order.PutUint32(header[16:20], pcapSnaplen)
	order.PutUint32(header[20:24], linkType)
	buf.Write(header)
	for i, frame := range frames {
		ts := time.Unix(1700000000+int64(i), 0).UTC()
		if i < len(times) {
			ts = times[i]
		}
		record := make([]byte, pcapPacketHeaderLen)
		order.PutUint32(record[0:4], uint32(ts.Unix()))
		frac := uint32(ts.Nanosecond() / 1000)
		if magic == pcapMagicNano {
			frac = uint32(ts.Nanosecond())
		}
		order.PutUint32(record[4:8], frac)
		order.PutUint32(record[8:12], uint32(len(frame)))
		order.PutUint32(record[12:16], uint32(len(frame)))
		buf.Write(record)
		buf.Write(frame)
	}
	return buf.Bytes()
}

func gr59pCheckIPv4Checksum(t *testing.T, frame []byte) {
	t.Helper()
	if len(frame) < pcapIPv4MinHeaderLen {
		t.Fatalf("frame too short for IPv4 header: %d", len(frame))
	}
	if got := pcapFold(pcapSumWords(0, frame[:pcapIPv4MinHeaderLen])); got != 0xffff {
		t.Fatalf("IPv4 header checksum mismatch: sum=%#x", got)
	}
}

func gr59pCheckTransportChecksum(t *testing.T, frame []byte, protoNum uint8) {
	t.Helper()
	l4 := frame[pcapIPv4MinHeaderLen:]
	sum := uint32(binary.BigEndian.Uint16(frame[12:14])) + uint32(binary.BigEndian.Uint16(frame[14:16]))
	sum += uint32(binary.BigEndian.Uint16(frame[16:18])) + uint32(binary.BigEndian.Uint16(frame[18:20]))
	sum += uint32(protoNum)
	sum += uint32(len(l4))
	sum = pcapSumWords(sum, l4)
	if got := pcapFold(sum); got != 0xffff {
		t.Fatalf("transport checksum mismatch: sum=%#x", got)
	}
}

func TestPCAPWriteReadRawIPv4RoundTrip(t *testing.T) {
	base := time.Unix(1700000000, 123456000).UTC()
	reqPayload := []byte("GET /api/data HTTP/1.1\r\nHost: example.com\r\n\r\n")
	respPayload := []byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nOK")
	up := gr59pTCP([4]byte{10, 0, 0, 5}, [4]byte{192, 0, 2, 10}, 40000, 8080, 0x18, 1000, reqPayload)
	down := gr59pTCP([4]byte{192, 0, 2, 10}, [4]byte{10, 0, 0, 5}, 8080, 40000, 0x18, 2000, respPayload)
	udp := gr59pUDP([4]byte{10, 0, 0, 5}, [4]byte{203, 0, 113, 7}, 50000, 53, []byte{0x12, 0x34, 0x01, 0x00})

	records := []PacketRecord{
		{Timestamp: base, Direction: DirUp, Raw: up, TotalLen: len(up)},
		{Timestamp: base.Add(10 * time.Millisecond), Direction: DirDown, Raw: down, TotalLen: len(down)},
		{Timestamp: base.Add(20 * time.Millisecond), Direction: DirUp, Raw: udp, TotalLen: len(udp)},
	}
	var encoded bytes.Buffer
	n, err := WritePCAP(&encoded, records)
	if err != nil {
		t.Fatalf("WritePCAP: %v", err)
	}
	if n != len(records) {
		t.Fatalf("WritePCAP wrote %d packets, want %d", n, len(records))
	}

	archive, err := ReadPCAP(bytes.NewReader(encoded.Bytes()), "capture.pcap")
	if err != nil {
		t.Fatalf("ReadPCAP: %v", err)
	}
	if archive.LinkType != pcapLinkTypeRaw {
		t.Fatalf("LinkType = %d, want %d", archive.LinkType, pcapLinkTypeRaw)
	}
	if archive.Truncated {
		t.Fatal("round-trip archive unexpectedly truncated")
	}
	if len(archive.Packets) != 3 {
		t.Fatalf("packets = %d, want 3", len(archive.Packets))
	}
	for i := range archive.Packets {
		if archive.Packets[i].Seq != uint64(i+1) {
			t.Fatalf("packet %d Seq = %d", i, archive.Packets[i].Seq)
		}
	}

	first := archive.Packets[0]
	if first.FlowID != 1 || first.Direction != DirUp || first.L4Proto != TCP {
		t.Fatalf("first packet flow/direction/proto = %d/%s/%s", first.FlowID, first.Direction, first.L4Proto)
	}
	if first.Src != "10.0.0.5:40000" || first.Dst != "192.0.2.10:8080" {
		t.Fatalf("first packet endpoints = %s -> %s", first.Src, first.Dst)
	}
	if got := first.Raw[first.PayloadOffset:]; !bytes.Equal(got, reqPayload) {
		t.Fatalf("first packet payload = %q", got)
	}
	if first.TCPFlags != 0x18 || first.TCPSeq != 1000 {
		t.Fatalf("first packet flags/seq = %#x/%d", first.TCPFlags, first.TCPSeq)
	}
	if !first.Timestamp.Equal(base) {
		t.Fatalf("first packet timestamp = %v, want %v", first.Timestamp, base)
	}
	if archive.Packets[1].FlowID != 1 || archive.Packets[1].Direction != DirDown {
		t.Fatalf("second packet flow/direction = %d/%s", archive.Packets[1].FlowID, archive.Packets[1].Direction)
	}
	if archive.Packets[2].FlowID != 2 || archive.Packets[2].L4Proto != UDP {
		t.Fatalf("udp packet flow/proto = %d/%s", archive.Packets[2].FlowID, archive.Packets[2].L4Proto)
	}

	if len(archive.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(archive.Records))
	}
	tcpRecord := archive.Records[0]
	if tcpRecord.ID != 1 || tcpRecord.Protocol != TCP || tcpRecord.Target != "192.0.2.10:8080" {
		t.Fatalf("tcp record = id %d proto %s target %s", tcpRecord.ID, tcpRecord.Protocol, tcpRecord.Target)
	}
	if tcpRecord.UpBytes != int64(len(reqPayload)) || tcpRecord.DownBytes != int64(len(respPayload)) {
		t.Fatalf("tcp record bytes = up %d down %d", tcpRecord.UpBytes, tcpRecord.DownBytes)
	}
	if tcpRecord.PacketCount != 2 || tcpRecord.Duration != 10*time.Millisecond {
		t.Fatalf("tcp record packet count/duration = %d/%v", tcpRecord.PacketCount, tcpRecord.Duration)
	}
	if !tcpRecord.HasHTTP || tcpRecord.StatusCode != 200 || tcpRecord.AppProto != AppHTTP {
		t.Fatalf("tcp record http = %v status %d app %q", tcpRecord.HasHTTP, tcpRecord.StatusCode, tcpRecord.AppProto)
	}
	exchange := archive.Exchanges[1]
	if exchange == nil {
		t.Fatal("missing HTTP exchange for flow 1")
	}
	if exchange.Method != "GET" || exchange.Host != "example.com" || exchange.Path != "/api/data" {
		t.Fatalf("exchange request = %s %s%s", exchange.Method, exchange.Host, exchange.Path)
	}
	if exchange.URL != "http://example.com/api/data" || exchange.Proto != "HTTP/1.1" {
		t.Fatalf("exchange url/proto = %s/%s", exchange.URL, exchange.Proto)
	}
	if string(exchange.ResponseBody) != "OK" || exchange.StatusText != "OK" {
		t.Fatalf("exchange response body/status = %q/%q", exchange.ResponseBody, exchange.StatusText)
	}

	udpRecord := archive.Records[1]
	if udpRecord.ID != 2 || udpRecord.Protocol != UDP || udpRecord.Target != "203.0.113.7:53" {
		t.Fatalf("udp record = id %d proto %s target %s", udpRecord.ID, udpRecord.Protocol, udpRecord.Target)
	}
	if udpRecord.PacketCount != 1 || udpRecord.HasHTTP {
		t.Fatalf("udp record packets/http = %d/%v", udpRecord.PacketCount, udpRecord.HasHTTP)
	}
}

func TestPCAPWriteProxyPayloadSynthesis(t *testing.T) {
	base := time.Unix(1700000300, 250000000).UTC()

	t.Run("TCP", func(t *testing.T) {
		req := []byte("POST /submit HTTP/1.1\r\nHost: api.example\r\nContent-Length: 3\r\n\r\nabc")
		resp := []byte("HTTP/1.1 201 Created\r\nContent-Length: 0\r\n\r\n")
		records := []PacketRecord{
			{Timestamp: base, Direction: DirUp, L4Proto: TCP, Src: "127.0.0.1:51234", Dst: "192.0.2.7:80", Raw: req},
			{Timestamp: base.Add(time.Millisecond), Direction: DirDown, L4Proto: TCP, Src: "192.0.2.7:80", Dst: "127.0.0.1:51234", Raw: resp},
		}
		var encoded bytes.Buffer
		if _, err := WritePCAP(&encoded, records); err != nil {
			t.Fatalf("WritePCAP: %v", err)
		}
		all := encoded.Bytes()
		inclLen := int(binary.LittleEndian.Uint32(all[pcapGlobalHeaderLen+8 : pcapGlobalHeaderLen+12]))
		frame := all[pcapGlobalHeaderLen+pcapPacketHeaderLen : pcapGlobalHeaderLen+pcapPacketHeaderLen+inclLen]
		if len(frame) < pcapIPv4MinHeaderLen+pcapTCPMinHeaderLen+len(req) {
			t.Fatalf("synthesized frame too short: %d", len(frame))
		}
		if frame[0]>>4 != 4 || frame[9] != 6 {
			t.Fatalf("synthesized header version/proto = %d/%d", frame[0]>>4, frame[9])
		}
		if !bytes.Equal(frame[12:16], []byte{127, 0, 0, 1}) || !bytes.Equal(frame[16:20], []byte{192, 0, 2, 7}) {
			t.Fatalf("synthesized endpoints = %v -> %v", frame[12:16], frame[16:20])
		}
		if got := binary.BigEndian.Uint16(frame[20:22]); got != 51234 {
			t.Fatalf("synthesized source port = %d", got)
		}
		if got := binary.BigEndian.Uint16(frame[22:24]); got != 80 {
			t.Fatalf("synthesized destination port = %d", got)
		}
		if got := frame[pcapIPv4MinHeaderLen+pcapTCPMinHeaderLen:]; !bytes.Equal(got, req) {
			t.Fatalf("synthesized payload = %q", got)
		}
		gr59pCheckIPv4Checksum(t, frame)
		gr59pCheckTransportChecksum(t, frame, 6)

		archive, err := ReadPCAP(bytes.NewReader(encoded.Bytes()), "proxy.pcap")
		if err != nil {
			t.Fatalf("ReadPCAP: %v", err)
		}
		if len(archive.Packets) != 2 || len(archive.Records) != 1 {
			t.Fatalf("packets/records = %d/%d", len(archive.Packets), len(archive.Records))
		}
		pkt := archive.Packets[0]
		if pkt.Src != "127.0.0.1:51234" || pkt.Dst != "192.0.2.7:80" {
			t.Fatalf("reopened endpoints = %s -> %s", pkt.Src, pkt.Dst)
		}
		if pkt.PayloadOffset != pcapIPv4MinHeaderLen+pcapTCPMinHeaderLen {
			t.Fatalf("PayloadOffset = %d", pkt.PayloadOffset)
		}
		if got := pkt.Raw[pkt.PayloadOffset:]; !bytes.Equal(got, req) {
			t.Fatalf("reopened payload = %q", got)
		}
		record := archive.Records[0]
		if record.Protocol != TCP || record.UpBytes != int64(len(req)) || record.DownBytes != int64(len(resp)) {
			t.Fatalf("record proto/bytes = %s/%d/%d", record.Protocol, record.UpBytes, record.DownBytes)
		}
		if !record.HasHTTP || record.StatusCode != 201 {
			t.Fatalf("record http/status = %v/%d", record.HasHTTP, record.StatusCode)
		}
		exchange := archive.Exchanges[record.ID]
		if exchange == nil || exchange.Method != "POST" || exchange.RequestBody == nil ||
			string(exchange.RequestBody) != "abc" || exchange.StatusText != "Created" {
			t.Fatalf("exchange = %+v", exchange)
		}
	})

	t.Run("UDP", func(t *testing.T) {
		payload := []byte{0xde, 0xad, 0xbe, 0xef}
		recordIn := PacketRecord{
			Timestamp: base, Direction: DirUp, L4Proto: UDP,
			Src: "127.0.0.1:53000", Dst: "192.0.2.9:5353", Raw: payload,
		}
		var encoded bytes.Buffer
		if _, err := WritePCAP(&encoded, []PacketRecord{recordIn}); err != nil {
			t.Fatalf("WritePCAP: %v", err)
		}
		frame := encoded.Bytes()[pcapGlobalHeaderLen+pcapPacketHeaderLen:]
		if frame[9] != 17 {
			t.Fatalf("synthesized protocol = %d, want UDP", frame[9])
		}
		if got := binary.BigEndian.Uint16(frame[20:22]); got != 53000 {
			t.Fatalf("synthesized source port = %d", got)
		}
		if got := binary.BigEndian.Uint16(frame[22:24]); got != 5353 {
			t.Fatalf("synthesized destination port = %d", got)
		}
		gr59pCheckIPv4Checksum(t, frame)
		gr59pCheckTransportChecksum(t, frame, 17)

		archive, err := ReadPCAP(bytes.NewReader(encoded.Bytes()), "proxy-udp.pcap")
		if err != nil {
			t.Fatalf("ReadPCAP: %v", err)
		}
		if len(archive.Records) != 1 || archive.Records[0].Protocol != UDP {
			t.Fatalf("records = %+v", archive.Records)
		}
		pkt := archive.Packets[0]
		if got := pkt.Raw[pkt.PayloadOffset:]; !bytes.Equal(got, payload) {
			t.Fatalf("reopened UDP payload = %v", got)
		}
	})
}

func TestPCAPMagicAndLinkTypes(t *testing.T) {
	ip := gr59pTCP([4]byte{10, 9, 0, 1}, [4]byte{10, 9, 0, 2}, 1111, 2222, 0x02, 1, []byte("payload"))
	base := time.Unix(1700000100, 500000000).UTC()
	cases := []struct {
		name  string
		order binary.ByteOrder
		magic uint32
		link  uint32
		frame []byte
	}{
		{"raw-le-micro", binary.LittleEndian, pcapMagicMicro, pcapLinkTypeRaw, ip},
		{"raw-be-micro", binary.BigEndian, pcapMagicMicro, pcapLinkTypeRaw, ip},
		{"raw-le-nano", binary.LittleEndian, pcapMagicNano, pcapLinkTypeRaw, ip},
		{"raw-be-nano", binary.BigEndian, pcapMagicNano, pcapLinkTypeRaw, ip},
		{"ethernet-le", binary.LittleEndian, pcapMagicMicro, pcapLinkTypeEthernet, gr59pEthernetFrame(false, ip)},
		{"ethernet-vlan-be", binary.BigEndian, pcapMagicMicro, pcapLinkTypeEthernet, gr59pEthernetFrame(true, ip)},
		{"null-le", binary.LittleEndian, pcapMagicMicro, pcapLinkTypeNull, gr59pFamilyFrame(false, 2, ip)},
		{"loop-be-nano", binary.BigEndian, pcapMagicNano, pcapLinkTypeLoop, gr59pFamilyFrame(true, 2, ip)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			encoded := gr59pPCAPFile(tc.order, tc.magic, tc.link, [][]byte{tc.frame}, []time.Time{base})
			archive, err := ReadPCAP(bytes.NewReader(encoded), tc.name)
			if err != nil {
				t.Fatalf("ReadPCAP: %v", err)
			}
			if archive.LinkType != tc.link {
				t.Fatalf("LinkType = %d, want %d", archive.LinkType, tc.link)
			}
			if len(archive.Packets) != 1 {
				t.Fatalf("packets = %d, want 1", len(archive.Packets))
			}
			pkt := archive.Packets[0]
			if pkt.Src != "10.9.0.1:1111" || pkt.Dst != "10.9.0.2:2222" {
				t.Fatalf("endpoints = %s -> %s", pkt.Src, pkt.Dst)
			}
			if got := pkt.Raw[pkt.PayloadOffset:]; !bytes.Equal(got, []byte("payload")) {
				t.Fatalf("payload = %q", got)
			}
			if !pkt.Timestamp.Equal(base) {
				t.Fatalf("timestamp = %v, want %v", pkt.Timestamp, base)
			}
		})
	}
}

func TestPCAPOfflineFlowReassembly(t *testing.T) {
	client := [4]byte{10, 1, 0, 2}
	server := [4]byte{198, 51, 100, 4}
	t0 := time.Unix(1700000200, 0).UTC()
	frames := [][]byte{
		gr59pTCP(client, server, 33000, 443, 0x02, 100, nil),
		gr59pTCP(client, server, 33000, 443, 0x18, 101, []byte("hello-up")),
		gr59pTCP(server, client, 443, 33000, 0x18, 900, []byte("hello-down!")),
		gr59pTCP(server, client, 443, 33000, 0x11, 912, nil),
		gr59pUDP(client, server, 33001, 53, []byte{0, 1, 2, 3}),
	}
	times := []time.Time{
		t0,
		t0.Add(time.Millisecond),
		t0.Add(2 * time.Millisecond),
		t0.Add(3 * time.Millisecond),
		t0.Add(4 * time.Millisecond),
	}
	encoded := gr59pPCAPFile(binary.LittleEndian, pcapMagicMicro, pcapLinkTypeRaw, frames, times)
	archive, err := ReadPCAP(bytes.NewReader(encoded), "flows.pcap")
	if err != nil {
		t.Fatalf("ReadPCAP: %v", err)
	}
	wantDirs := []PacketDirection{DirUp, DirUp, DirDown, DirDown, DirUp}
	wantFlows := []uint64{1, 1, 1, 1, 2}
	if len(archive.Packets) != len(wantDirs) {
		t.Fatalf("packets = %d, want %d", len(archive.Packets), len(wantDirs))
	}
	for i := range archive.Packets {
		if archive.Packets[i].Direction != wantDirs[i] || archive.Packets[i].FlowID != wantFlows[i] {
			t.Fatalf("packet %d direction/flow = %s/%d, want %s/%d", i,
				archive.Packets[i].Direction, archive.Packets[i].FlowID, wantDirs[i], wantFlows[i])
		}
	}
	if len(archive.Records) != 2 {
		t.Fatalf("records = %d, want 2", len(archive.Records))
	}
	tcpRecord := archive.Records[0]
	if tcpRecord.ID != 1 || tcpRecord.Protocol != TCP || tcpRecord.Target != "198.51.100.4:443" {
		t.Fatalf("tcp record = %+v", tcpRecord)
	}
	if tcpRecord.UpBytes != int64(len("hello-up")) || tcpRecord.DownBytes != int64(len("hello-down!")) {
		t.Fatalf("tcp record bytes = %d/%d", tcpRecord.UpBytes, tcpRecord.DownBytes)
	}
	if tcpRecord.PacketCount != 4 || tcpRecord.Duration != 3*time.Millisecond {
		t.Fatalf("tcp record count/duration = %d/%v", tcpRecord.PacketCount, tcpRecord.Duration)
	}
	if !tcpRecord.Started.Equal(t0) {
		t.Fatalf("tcp record started = %v, want %v", tcpRecord.Started, t0)
	}
	udpRecord := archive.Records[1]
	if udpRecord.ID != 2 || udpRecord.Protocol != UDP || udpRecord.UpBytes != 4 || udpRecord.PacketCount != 1 {
		t.Fatalf("udp record = %+v", udpRecord)
	}
	if udpRecord.Target != "198.51.100.4:53" {
		t.Fatalf("udp target = %s", udpRecord.Target)
	}
}

func TestPCAPImportLimitsAndTruncation(t *testing.T) {
	t.Run("packet buffer cap", func(t *testing.T) {
		payload := bytes.Repeat([]byte("a"), 5960)
		frame := gr59pTCP([4]byte{10, 2, 0, 1}, [4]byte{10, 2, 0, 2}, 1234, 4321, 0x18, 1, payload)
		if len(frame) != 6000 {
			t.Fatalf("test frame length = %d", len(frame))
		}
		encoded := gr59pPCAPFile(binary.LittleEndian, pcapMagicMicro, pcapLinkTypeRaw, [][]byte{frame}, nil)
		archive, err := ReadPCAP(bytes.NewReader(encoded), "oversize.pcap")
		if err != nil {
			t.Fatalf("ReadPCAP: %v", err)
		}
		if !archive.Truncated {
			t.Fatal("archive should be marked truncated")
		}
		if len(archive.Packets) != 1 {
			t.Fatalf("packets = %d, want 1", len(archive.Packets))
		}
		pkt := archive.Packets[0]
		if pkt.CapturedLen != MaxPacketCaptureBytes || len(pkt.Raw) != MaxPacketCaptureBytes {
			t.Fatalf("captured length = %d/%d", pkt.CapturedLen, len(pkt.Raw))
		}
		if pkt.TotalLen != 6000 {
			t.Fatalf("total length = %d, want 6000", pkt.TotalLen)
		}
		if got := len(pkt.Raw[pkt.PayloadOffset:]); got != MaxPacketCaptureBytes-pcapIPv4MinHeaderLen-pcapTCPMinHeaderLen {
			t.Fatalf("captured payload length = %d", got)
		}
	})

	t.Run("packet count cap", func(t *testing.T) {
		frame := gr59pTCP([4]byte{10, 3, 0, 1}, [4]byte{10, 3, 0, 2}, 1234, 80, 0x18, 1, nil)
		frames := make([][]byte, MaxPCAPImportPackets+1)
		for i := range frames {
			frames[i] = frame
		}
		encoded := gr59pPCAPFile(binary.LittleEndian, pcapMagicMicro, pcapLinkTypeRaw, frames, nil)
		archive, err := ReadPCAP(bytes.NewReader(encoded), "many.pcap")
		if err != nil {
			t.Fatalf("ReadPCAP: %v", err)
		}
		if !archive.Truncated {
			t.Fatal("archive should be marked truncated")
		}
		if len(archive.Packets) != MaxPCAPImportPackets {
			t.Fatalf("packets = %d, want %d", len(archive.Packets), MaxPCAPImportPackets)
		}
	})
}

func TestPCAPMalformedInput(t *testing.T) {
	frame := gr59pTCP([4]byte{10, 4, 0, 1}, [4]byte{10, 4, 0, 2}, 1234, 80, 0x18, 1, []byte("data"))
	valid := gr59pPCAPFile(binary.LittleEndian, pcapMagicMicro, pcapLinkTypeRaw, [][]byte{frame}, nil)
	badMagic := make([]byte, pcapGlobalHeaderLen)
	binary.LittleEndian.PutUint32(badMagic[20:24], pcapLinkTypeRaw)
	unknownLink := gr59pPCAPFile(binary.LittleEndian, pcapMagicMicro, 999, nil, nil)
	hugeLength := gr59pPCAPFile(binary.LittleEndian, pcapMagicMicro, pcapLinkTypeRaw, nil, nil)
	packetHeader := make([]byte, pcapPacketHeaderLen)
	binary.LittleEndian.PutUint32(packetHeader[8:12], pcapMaxRecordLen+1)
	binary.LittleEndian.PutUint32(packetHeader[12:16], pcapMaxRecordLen+1)
	hugeLength = append(hugeLength, packetHeader...)

	cases := []struct {
		name string
		data []byte
	}{
		{"empty input", nil},
		{"short global header", valid[:10]},
		{"bad magic", badMagic},
		{"unknown link type", unknownLink},
		{"truncated packet header", valid[:pcapGlobalHeaderLen+8]},
		{"truncated packet body", valid[:pcapGlobalHeaderLen+pcapPacketHeaderLen+10]},
		{"oversized incl_len", hugeLength},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ReadPCAP(bytes.NewReader(tc.data), tc.name); !errors.Is(err, ErrInvalidPCAP) {
				t.Fatalf("ReadPCAP error = %v, want ErrInvalidPCAP", err)
			}
		})
	}
}

func TestPCAPEmptyArchive(t *testing.T) {
	var encoded bytes.Buffer
	n, err := WritePCAP(&encoded, nil)
	if err != nil {
		t.Fatalf("WritePCAP: %v", err)
	}
	if n != 0 || encoded.Len() != pcapGlobalHeaderLen {
		t.Fatalf("empty write = %d packets, %d bytes", n, encoded.Len())
	}
	archive, err := ReadPCAP(bytes.NewReader(encoded.Bytes()), "empty.pcap")
	if err != nil {
		t.Fatalf("ReadPCAP: %v", err)
	}
	if len(archive.Packets) != 0 || len(archive.Records) != 0 || archive.Truncated {
		t.Fatalf("empty archive = %+v", archive)
	}
}

func TestPCAPFileRoundTrip(t *testing.T) {
	base := time.Unix(1700000400, 0).UTC()
	frame := gr59pTCP([4]byte{10, 5, 0, 1}, [4]byte{10, 5, 0, 2}, 2000, 80, 0x18, 7, []byte("file-payload"))
	path := filepath.Join(t.TempDir(), "nested", "sample.pcap")
	n, err := ExportPCAPFile(path, []PacketRecord{{Timestamp: base, Raw: frame, TotalLen: len(frame)}})
	if err != nil {
		t.Fatalf("ExportPCAPFile: %v", err)
	}
	if n != 1 {
		t.Fatalf("ExportPCAPFile wrote %d packets", n)
	}
	archive, err := OpenPCAPFile(path)
	if err != nil {
		t.Fatalf("OpenPCAPFile: %v", err)
	}
	if archive.Name != "sample.pcap" || archive.SourcePath != path {
		t.Fatalf("archive name/path = %q/%q", archive.Name, archive.SourcePath)
	}
	if len(archive.Packets) != 1 {
		t.Fatalf("packets = %d, want 1", len(archive.Packets))
	}
	pkt := archive.Packets[0]
	if got := pkt.Raw[pkt.PayloadOffset:]; !bytes.Equal(got, []byte("file-payload")) {
		t.Fatalf("payload = %q", got)
	}
	if !pkt.Timestamp.Equal(base) {
		t.Fatalf("timestamp = %v, want %v", pkt.Timestamp, base)
	}

	bigPath := filepath.Join(t.TempDir(), "big.pcap")
	big, err := os.Create(bigPath)
	if err != nil {
		t.Fatalf("create sparse file: %v", err)
	}
	if err := big.Truncate(MaxPCAPImportBytes + 1); err != nil {
		_ = big.Close()
		t.Fatalf("truncate sparse file: %v", err)
	}
	if err := big.Close(); err != nil {
		t.Fatalf("close sparse file: %v", err)
	}
	if _, err := OpenPCAPFile(bigPath); !errors.Is(err, ErrInvalidPCAP) {
		t.Fatalf("oversized OpenPCAPFile error = %v, want ErrInvalidPCAP", err)
	}
}
