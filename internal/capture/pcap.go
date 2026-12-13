package capture

// GR59-P: standard libpcap (.pcap) codec and offline flow reassembly.
//
// The writer always emits a little-endian microsecond libpcap file with
// LINKTYPE_RAW. Packets whose Raw buffer already starts with an IPv4 header
// are stored verbatim; proxy payload segments without an IP header get a
// synthetic minimal IPv4 + TCP/UDP envelope so Wireshark can decode the file
// and this package can reopen it losslessly.
//
// The reader accepts the four standard magic variants (little/big endian,
// micro/nanosecond) and the four common link types produced by macOS, Windows
// and Linux capture tools: RAW, Ethernet (with one 802.1Q tag), NULL and LOOP.

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	pcapLinkTypeNull     uint32 = 0
	pcapLinkTypeEthernet uint32 = 1
	pcapLinkTypeRaw      uint32 = 101
	pcapLinkTypeLoop     uint32 = 108

	pcapGlobalHeaderLen  = 24
	pcapPacketHeaderLen  = 16
	pcapSnaplen          = 65535
	pcapMaxRecordLen     = 1 << 20
	pcapEthernetHdrLen   = 14
	pcapVLANHdrLen       = 4
	pcapFamilyHdrLen     = 4
	pcapIPv4MinHeaderLen = 20
	pcapIPv4MaxPacketLen = 65535
	pcapTCPMinHeaderLen  = 20
	pcapUDPMinHeaderLen  = 8

	pcapMagicMicro uint32 = 0xa1b2c3d4
	pcapMagicNano  uint32 = 0xa1b23c4d

	// pcapHTTPBufferBytes bounds the per-direction plaintext bytes retained for
	// the lightweight HTTP/1.x fallback parser; bodies are capped separately by
	// MaxHTTPBodyCaptureBytes.
	pcapHTTPBufferBytes  = MaxHTTPBodyCaptureBytes + 32<<10
	pcapHTTPMaxHeaders   = 256
	pcapHTTPMaxLineBytes = 8 << 10
	pcapHTTPMaxStringLen = 2048
)

var (
	pcapClientPlaceholder = netip.AddrFrom4([4]byte{127, 0, 0, 1})
	pcapServerPlaceholder = netip.AddrFrom4([4]byte{192, 0, 2, 1})
	errPCAPBudget         = errors.New("pcap import budget exhausted")
)

func init() {
	registerPCAPCodec(writePCAP, readPCAP)
}

// writePCAP encodes packets as a standard little-endian microsecond libpcap
// stream with LINKTYPE_RAW and returns the number of packets written.
func writePCAP(w io.Writer, packets []PacketRecord) (int, error) {
	if w == nil {
		return 0, ErrInvalidPCAP
	}
	var global [pcapGlobalHeaderLen]byte
	binary.LittleEndian.PutUint32(global[0:4], pcapMagicMicro)
	binary.LittleEndian.PutUint16(global[4:6], 2)
	binary.LittleEndian.PutUint16(global[6:8], 4)
	binary.LittleEndian.PutUint32(global[16:20], pcapSnaplen)
	binary.LittleEndian.PutUint32(global[20:24], pcapLinkTypeRaw)
	if err := pcapWriteAll(w, global[:]); err != nil {
		return 0, fmt.Errorf("pcap: write global header: %w", err)
	}
	written := 0
	for i := range packets {
		data, origLen := pcapEncodePacket(packets[i])
		sec, usec := pcapTimestampParts(packets[i].Timestamp)
		var hdr [pcapPacketHeaderLen]byte
		binary.LittleEndian.PutUint32(hdr[0:4], sec)
		binary.LittleEndian.PutUint32(hdr[4:8], usec)
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(data)))
		binary.LittleEndian.PutUint32(hdr[12:16], origLen)
		if err := pcapWriteAll(w, hdr[:]); err != nil {
			return written, fmt.Errorf("pcap: write packet %d header: %w", i+1, err)
		}
		if err := pcapWriteAll(w, data); err != nil {
			return written, fmt.Errorf("pcap: write packet %d body: %w", i+1, err)
		}
		written++
	}
	return written, nil
}

func pcapWriteAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n <= 0 || n > len(data) {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// pcapEncodePacket returns the stored LINKTYPE_RAW bytes and the original
// on-wire length for one record. IPv4 records pass through unchanged; other
// payload fragments are wrapped in synthetic IPv4 + L4 headers.
func pcapEncodePacket(pkt PacketRecord) ([]byte, uint32) {
	raw := pkt.Raw
	if pcapLooksLikeIPv4(raw) {
		orig := pcapClampUint32(len(raw))
		if pkt.TotalLen > 0 {
			orig = pcapClampUint32(pkt.TotalLen)
		}
		if len(raw) > pcapSnaplen {
			raw = raw[:pcapSnaplen]
		}
		if orig < uint32(len(raw)) {
			orig = uint32(len(raw))
		}
		return raw, orig
	}
	return pcapSynthesizeIPv4(pkt)
}

// pcapLooksLikeIPv4 reports whether raw carries a real IPv4 header. Checking
// the version nibble alone is not enough: plaintext proxy payloads starting
// with "GET " (0x47) or "HTTP/1." (0x48) also have a high nibble of 4. Header
// length, total length and a supported TCP/UDP protocol make the distinction
// reliable while still keeping truncated captures as raw IPv4.
func pcapLooksLikeIPv4(raw []byte) bool {
	if len(raw) < pcapIPv4MinHeaderLen || raw[0]>>4 != 4 {
		return false
	}
	ihl := int(raw[0]&0x0f) * 4
	if ihl < pcapIPv4MinHeaderLen || ihl > len(raw) {
		return false
	}
	if int(binary.BigEndian.Uint16(raw[2:4])) < ihl {
		return false
	}
	switch raw[9] {
	case 6, 17: // TCP, UDP
		return true
	}
	return false
}

func pcapClampUint32(v int) uint32 {
	if v <= 0 {
		return 0
	}
	const maxUint32 = 1<<32 - 1
	if uint64(v) > maxUint32 {
		return maxUint32
	}
	return uint32(v)
}

func pcapTimestampParts(t time.Time) (uint32, uint32) {
	if t.IsZero() {
		return 0, 0
	}
	sec := t.Unix()
	if sec <= 0 {
		return 0, 0
	}
	if sec > 1<<32-1 {
		sec = 1<<32 - 1
	}
	return uint32(sec), uint32(t.Nanosecond() / 1000)
}

// pcapSynthesizeIPv4 builds a minimal RFC 791 packet around a proxy payload
// fragment. The client side uses 127.0.0.1 and the server side 192.0.2.1
// (RFC 5737 TEST-NET-1) unless the record carries parseable IPv4 endpoints.
func pcapSynthesizeIPv4(pkt PacketRecord) ([]byte, uint32) {
	udp := pkt.L4Proto == UDP
	clientIP, clientPort := pcapClientPlaceholder, uint16(49152)
	serverIP, serverPort := pcapServerPlaceholder, uint16(80)
	if udp {
		serverPort = 53
	}
	srcIP, srcPort, srcOK := pcapParseIPPort(pkt.Src)
	dstIP, dstPort, dstOK := pcapParseIPPort(pkt.Dst)
	if pkt.Direction == DirDown {
		if srcOK {
			serverIP, serverPort = srcIP, srcPort
		}
		if dstOK {
			clientIP, clientPort = dstIP, dstPort
		}
	} else {
		if srcOK {
			clientIP, clientPort = srcIP, srcPort
		}
		if dstOK {
			serverIP, serverPort = dstIP, dstPort
		}
	}

	l4HeaderLen, protoNum := pcapTCPMinHeaderLen, uint8(6)
	maxPayload := pcapIPv4MaxPacketLen - pcapIPv4MinHeaderLen - pcapTCPMinHeaderLen
	if udp {
		l4HeaderLen, protoNum = pcapUDPMinHeaderLen, 17
		maxPayload = pcapIPv4MaxPacketLen - pcapIPv4MinHeaderLen - pcapUDPMinHeaderLen
	}
	payload := pkt.Raw
	if len(payload) > maxPayload {
		payload = payload[:maxPayload]
	}
	total := pcapIPv4MinHeaderLen + l4HeaderLen + len(payload)
	packet := make([]byte, total)
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(total))
	packet[8] = 64
	packet[9] = protoNum
	src4, dst4 := clientIP.As4(), serverIP.As4()
	if pkt.Direction == DirDown {
		src4, dst4 = dst4, src4
	}
	copy(packet[12:16], src4[:])
	copy(packet[16:20], dst4[:])
	l4 := packet[pcapIPv4MinHeaderLen:]
	srcPort, dstPort = clientPort, serverPort
	if pkt.Direction == DirDown {
		srcPort, dstPort = serverPort, clientPort
	}
	if udp {
		binary.BigEndian.PutUint16(l4[0:2], srcPort)
		binary.BigEndian.PutUint16(l4[2:4], dstPort)
		binary.BigEndian.PutUint16(l4[4:6], uint16(l4HeaderLen+len(payload)))
		copy(l4[l4HeaderLen:], payload)
		binary.BigEndian.PutUint16(l4[6:8], pcapTransportChecksum(src4, dst4, protoNum, l4[:l4HeaderLen], payload))
	} else {
		flags := pkt.TCPFlags
		if flags == 0 {
			flags = 0x18 // PSH|ACK for a payload segment
		}
		window := pkt.TCPWindow
		if window == 0 {
			window = 0xffff
		}
		binary.BigEndian.PutUint16(l4[0:2], srcPort)
		binary.BigEndian.PutUint16(l4[2:4], dstPort)
		binary.BigEndian.PutUint32(l4[4:8], pkt.TCPSeq)
		binary.BigEndian.PutUint32(l4[8:12], pkt.TCPAck)
		l4[12] = 5 << 4
		l4[13] = flags
		binary.BigEndian.PutUint16(l4[14:16], window)
		copy(l4[l4HeaderLen:], payload)
		binary.BigEndian.PutUint16(l4[16:18], pcapTransportChecksum(src4, dst4, protoNum, l4[:l4HeaderLen], payload))
	}
	binary.BigEndian.PutUint16(packet[10:12], pcapInternetChecksum(packet[:pcapIPv4MinHeaderLen]))
	return packet, uint32(total)
}

func pcapParseIPPort(s string) (netip.Addr, uint16, bool) {
	if len(s) == 0 || len(s) > 300 {
		return netip.Addr{}, 0, false
	}
	host, portText, err := net.SplitHostPort(s)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, 0, false
	}
	ip = ip.Unmap()
	if !ip.Is4() {
		return netip.Addr{}, 0, false
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		return netip.Addr{}, 0, false
	}
	return ip, uint16(port), true
}

func pcapInternetChecksum(header []byte) uint16 {
	return ^pcapFold(pcapSumWords(0, header))
}

func pcapTransportChecksum(src, dst [4]byte, proto uint8, header, payload []byte) uint16 {
	sum := uint32(binary.BigEndian.Uint16(src[0:2])) + uint32(binary.BigEndian.Uint16(src[2:4]))
	sum += uint32(binary.BigEndian.Uint16(dst[0:2])) + uint32(binary.BigEndian.Uint16(dst[2:4]))
	sum += uint32(proto)
	sum += uint32(len(header) + len(payload))
	sum = pcapSumWords(sum, header)
	sum = pcapSumWords(sum, payload)
	checksum := ^pcapFold(sum)
	if checksum == 0 {
		checksum = 0xffff // 0 means "no checksum" for IPv4 UDP
	}
	return checksum
}

func pcapSumWords(sum uint32, data []byte) uint32 {
	for len(data) >= 2 {
		sum += uint32(binary.BigEndian.Uint16(data[:2]))
		data = data[2:]
	}
	if len(data) == 1 {
		sum += uint32(data[0]) << 8
	}
	return sum
}

func pcapFold(sum uint32) uint16 {
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return uint16(sum)
}

// pcapByteReader enforces MaxPCAPImportBytes while reading a capture.
type pcapByteReader struct {
	r         io.Reader
	remaining int64
}

func (pr *pcapByteReader) readFull(n int) ([]byte, error) {
	if n < 0 || int64(n) > pr.remaining {
		return nil, errPCAPBudget
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(pr.r, buf); err != nil {
		return nil, err
	}
	pr.remaining -= int64(n)
	return buf, nil
}

func (pr *pcapByteReader) discard(n int64) error {
	if n <= 0 {
		return nil
	}
	if n > pr.remaining {
		return errPCAPBudget
	}
	if _, err := io.CopyN(io.Discard, pr.r, n); err != nil {
		if errors.Is(err, io.EOF) {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	pr.remaining -= n
	return nil
}

// readPCAP decodes a standard libpcap stream, rebuilds IPv4 TCP/UDP flows and
// fills a bounded CaptureArchive. Malformed or truncated input never panics.
func readPCAP(r io.Reader, name string) (*CaptureArchive, error) {
	if r == nil {
		return nil, ErrInvalidPCAP
	}
	pr := &pcapByteReader{r: r, remaining: MaxPCAPImportBytes}
	head, err := pr.readFull(pcapGlobalHeaderLen)
	if err != nil {
		return nil, ErrInvalidPCAP
	}
	order, nano, ok := pcapDetectMagic(head[:4])
	if !ok {
		return nil, ErrInvalidPCAP
	}
	linkType := order.Uint32(head[20:24])
	switch linkType {
	case pcapLinkTypeNull, pcapLinkTypeEthernet, pcapLinkTypeRaw, pcapLinkTypeLoop:
	default:
		return nil, ErrInvalidPCAP
	}

	arc := &CaptureArchive{
		Name:      name,
		CreatedAt: time.Now(),
		LinkType:  linkType,
		Exchanges: make(map[uint64]*HTTPExchange),
	}
	flows := make(map[pcapFlowKey]*pcapFlow)
	packets := make([]PacketRecord, 0, 32)
	truncated := false
	readPackets := 0
	for {
		ph, err := pr.readFull(pcapPacketHeaderLen)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if errors.Is(err, errPCAPBudget) {
				truncated = true
				break
			}
			return nil, ErrInvalidPCAP
		}
		readPackets++
		if readPackets > MaxPCAPImportPackets {
			truncated = true
			break
		}
		inclLen := order.Uint32(ph[8:12])
		if inclLen > pcapMaxRecordLen {
			return nil, ErrInvalidPCAP
		}
		capLen := inclLen
		if capLen > MaxPacketCaptureBytes {
			capLen = MaxPacketCaptureBytes
			truncated = true
		}
		data, err := pr.readFull(int(capLen))
		if err != nil {
			if errors.Is(err, errPCAPBudget) {
				truncated = true
				break
			}
			return nil, ErrInvalidPCAP
		}
		if skip := inclLen - capLen; skip > 0 {
			if err := pr.discard(int64(skip)); err != nil {
				if errors.Is(err, errPCAPBudget) {
					truncated = true
					break
				}
				return nil, ErrInvalidPCAP
			}
		}
		arc.TotalBytes += int64(inclLen)
		ts := pcapDecodeTime(order, nano, ph[0:4], ph[4:8])
		if pkt, decoded, ok := pcapDecodePacket(linkType, data, ts); ok {
			pkt.Seq = uint64(len(packets) + 1)
			pcapAttachFlow(flows, decoded, ts, &pkt)
			packets = append(packets, pkt)
		}
	}

	records := make([]Record, 0, len(flows))
	appByFlow := make(map[uint64]AppProto, len(flows))
	for _, f := range flows {
		rec := Record{
			ID:          f.id,
			Started:     f.started,
			Protocol:    f.protocol,
			Target:      f.server.String(),
			UpBytes:     f.upBytes,
			DownBytes:   f.downBytes,
			PacketCount: f.packetCount,
		}
		if !f.started.IsZero() && f.last.After(f.started) {
			rec.Duration = f.last.Sub(f.started)
		}
		f.finalizeHTTP()
		if f.exchange != nil {
			rec.HasHTTP = true
			rec.StatusCode = f.exchange.StatusCode
			arc.Exchanges[f.id] = f.exchange
		}
		if f.sniff != nil {
			rec.Sniff = f.sniff.Clone()
			rec.AppProto = f.sniff.Proto
		}
		if rec.AppProto == AppUnknown && rec.HasHTTP {
			rec.AppProto = AppHTTP
		}
		appByFlow[f.id] = rec.AppProto
		records = append(records, rec)
	}
	slices.SortFunc(records, func(a, b Record) int {
		if c := a.Started.Compare(b.Started); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	for i := range packets {
		if packets[i].AppProto == AppUnknown {
			packets[i].AppProto = appByFlow[packets[i].FlowID]
		}
	}
	arc.Records = records
	arc.Packets = packets
	arc.Truncated = truncated
	return arc, nil
}

func pcapDetectMagic(b []byte) (binary.ByteOrder, bool, bool) {
	if len(b) < 4 {
		return nil, false, false
	}
	switch binary.LittleEndian.Uint32(b) {
	case pcapMagicMicro:
		return binary.LittleEndian, false, true
	case 0xd4c3b2a1:
		return binary.BigEndian, false, true
	case pcapMagicNano:
		return binary.LittleEndian, true, true
	case 0x4d3cb2a1:
		return binary.BigEndian, true, true
	}
	return nil, false, false
}

func pcapDecodeTime(order binary.ByteOrder, nano bool, secBuf, fracBuf []byte) time.Time {
	sec := order.Uint32(secBuf)
	frac := order.Uint32(fracBuf)
	if nano {
		if frac >= 1_000_000_000 {
			frac = 999_999_999
		}
		return time.Unix(int64(sec), int64(frac)).UTC()
	}
	if frac >= 1_000_000 {
		frac = 999_999
	}
	return time.Unix(int64(sec), int64(frac)*1000).UTC()
}

// pcapDecoded carries the parsed IPv4/L4 fields of one captured frame.
type pcapDecoded struct {
	raw        []byte
	ipTotal    int
	src, dst   netip.AddrPort
	proto      Protocol
	payload    []byte
	payloadOff int
	tcpFlags   uint8
	tcpSeq     uint32
	tcpAck     uint32
	tcpWindow  uint16
}

func pcapDecodePacket(linkType uint32, data []byte, ts time.Time) (PacketRecord, pcapDecoded, bool) {
	ip, ok := pcapLinkIPv4(linkType, data)
	if !ok {
		return PacketRecord{}, pcapDecoded{}, false
	}
	decoded, ok := pcapParseIPv4(ip)
	if !ok {
		return PacketRecord{}, pcapDecoded{}, false
	}
	pkt := PacketRecord{
		Timestamp:     ts,
		Src:           decoded.src.String(),
		Dst:           decoded.dst.String(),
		L4Proto:       decoded.proto,
		TotalLen:      decoded.ipTotal,
		CapturedLen:   len(decoded.raw),
		TCPFlags:      decoded.tcpFlags,
		TCPSeq:        decoded.tcpSeq,
		TCPAck:        decoded.tcpAck,
		TCPWindow:     decoded.tcpWindow,
		PayloadOffset: decoded.payloadOff,
		Raw:           decoded.raw,
	}
	return pkt, decoded, true
}

// pcapLinkIPv4 strips the link-layer header for the supported link types and
// returns the IPv4 bytes. Non-IPv4 frames are reported as not decodable.
func pcapLinkIPv4(linkType uint32, data []byte) ([]byte, bool) {
	switch linkType {
	case pcapLinkTypeRaw:
		return data, true
	case pcapLinkTypeEthernet:
		if len(data) < pcapEthernetHdrLen {
			return nil, false
		}
		etherType := binary.BigEndian.Uint16(data[12:14])
		offset := pcapEthernetHdrLen
		if etherType == 0x8100 {
			if len(data) < pcapEthernetHdrLen+pcapVLANHdrLen {
				return nil, false
			}
			etherType = binary.BigEndian.Uint16(data[16:18])
			offset += pcapVLANHdrLen
		}
		if etherType != 0x0800 {
			return nil, false
		}
		return data[offset:], true
	case pcapLinkTypeNull, pcapLinkTypeLoop:
		// NULL stores the address family in host order and LOOP in network
		// order; accept both so files from either stack reopen.
		if len(data) < pcapFamilyHdrLen {
			return nil, false
		}
		if binary.LittleEndian.Uint32(data[:4]) != 2 && binary.BigEndian.Uint32(data[:4]) != 2 {
			return nil, false
		}
		return data[pcapFamilyHdrLen:], true
	}
	return nil, false
}

func pcapParseIPv4(ip []byte) (pcapDecoded, bool) {
	var d pcapDecoded
	if len(ip) < pcapIPv4MinHeaderLen || ip[0]>>4 != 4 {
		return d, false
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < pcapIPv4MinHeaderLen || ihl > len(ip) {
		return d, false
	}
	totalLen := int(binary.BigEndian.Uint16(ip[2:4]))
	if totalLen < ihl {
		totalLen = len(ip)
	}
	ipLen := min(totalLen, len(ip))
	if ipLen < ihl {
		return d, false
	}
	// Skip non-initial fragments; there is no reassembly for offline import.
	if binary.BigEndian.Uint16(ip[6:8])&0x3fff != 0 {
		return d, false
	}
	var proto Protocol
	switch ip[9] {
	case 6:
		proto = TCP
	case 17:
		proto = UDP
	default:
		return d, false
	}
	srcIP := netip.AddrFrom4([4]byte(ip[12:16]))
	dstIP := netip.AddrFrom4([4]byte(ip[16:20]))
	l4 := ip[ihl:ipLen]
	d.proto = proto
	d.ipTotal = totalLen
	d.raw = ip[:ipLen]
	if proto == TCP {
		if len(l4) < pcapTCPMinHeaderLen {
			return d, false
		}
		offset := int(l4[12]>>4) * 4
		if offset < pcapTCPMinHeaderLen || offset > len(l4) {
			return d, false
		}
		d.src = netip.AddrPortFrom(srcIP, binary.BigEndian.Uint16(l4[0:2]))
		d.dst = netip.AddrPortFrom(dstIP, binary.BigEndian.Uint16(l4[2:4]))
		d.tcpSeq = binary.BigEndian.Uint32(l4[4:8])
		d.tcpAck = binary.BigEndian.Uint32(l4[8:12])
		d.tcpFlags = l4[13]
		d.tcpWindow = binary.BigEndian.Uint16(l4[14:16])
		d.payload = l4[offset:]
		d.payloadOff = ihl + offset
	} else {
		if len(l4) < pcapUDPMinHeaderLen {
			return d, false
		}
		length := int(binary.BigEndian.Uint16(l4[4:6]))
		end := len(l4)
		if length != 0 {
			if length < pcapUDPMinHeaderLen {
				return d, false
			}
			end = min(length, len(l4))
		}
		d.src = netip.AddrPortFrom(srcIP, binary.BigEndian.Uint16(l4[0:2]))
		d.dst = netip.AddrPortFrom(dstIP, binary.BigEndian.Uint16(l4[2:4]))
		d.payload = l4[pcapUDPMinHeaderLen:end]
		d.payloadOff = ihl + pcapUDPMinHeaderLen
	}
	return d, true
}

// pcapFlowKey is the canonical undirected proto + endpoint-pair identity.
type pcapFlowKey struct {
	proto        uint8
	ipA, ipB     [4]byte
	portA, portB uint16
}

func pcapFlowKeyOf(proto Protocol, src, dst netip.AddrPort) pcapFlowKey {
	protoNum := uint8(6)
	if proto == UDP {
		protoNum = 17
	}
	ipA, ipB := src.Addr().As4(), dst.Addr().As4()
	portA, portB := src.Port(), dst.Port()
	if ipOrder := bytes.Compare(ipA[:], ipB[:]); ipOrder > 0 || (ipOrder == 0 && portA > portB) {
		ipA, ipB = ipB, ipA
		portA, portB = portB, portA
	}
	return pcapFlowKey{proto: protoNum, ipA: ipA, ipB: ipB, portA: portA, portB: portB}
}

type pcapFlow struct {
	id          uint64
	client      netip.AddrPort
	server      netip.AddrPort
	protocol    Protocol
	started     time.Time
	last        time.Time
	upBytes     int64
	downBytes   int64
	packetCount int
	upBuf       []byte
	downBuf     []byte
	upTrunc     bool
	downTrunc   bool
	sniff       *SniffInfo
	exchange    *HTTPExchange
}

func pcapAttachFlow(flows map[pcapFlowKey]*pcapFlow, d pcapDecoded, ts time.Time, pkt *PacketRecord) {
	key := pcapFlowKeyOf(d.proto, d.src, d.dst)
	f := flows[key]
	if f == nil {
		f = &pcapFlow{
			id:       uint64(len(flows) + 1),
			client:   d.src, // first sender is the client by contract
			server:   d.dst,
			protocol: d.proto,
			started:  ts,
			last:     ts,
		}
		flows[key] = f
	}
	dir := DirDown
	if d.src == f.client {
		dir = DirUp
	}
	pkt.FlowID = f.id
	pkt.Direction = dir
	f.packetCount++
	if f.last.Before(ts) {
		f.last = ts
	}
	if len(d.payload) == 0 {
		return
	}
	if dir == DirUp {
		f.upBytes += int64(len(d.payload))
	} else {
		f.downBytes += int64(len(d.payload))
	}
	if sniff := SniffPayload(d.proto, dir, d.payload); sniff != nil {
		if pkt.AppProto == AppUnknown && sniff.Proto != AppUnknown {
			pkt.AppProto = sniff.Proto
		}
		pcapKeepSniff(f, sniff)
	}
	if d.proto != TCP {
		return
	}
	if dir == DirUp {
		var truncated bool
		f.upBuf, truncated = pcapAppendBounded(f.upBuf, d.payload, pcapHTTPBufferBytes)
		f.upTrunc = f.upTrunc || truncated
	} else {
		var truncated bool
		f.downBuf, truncated = pcapAppendBounded(f.downBuf, d.payload, pcapHTTPBufferBytes)
		f.downTrunc = f.downTrunc || truncated
	}
}

func pcapKeepSniff(f *pcapFlow, sniff *SniffInfo) {
	if f.sniff == nil || (f.sniff.Proto == AppUnknown && sniff.Proto != AppUnknown) {
		f.sniff = sniff.Clone()
	}
}

func pcapAppendBounded(buf, data []byte, limit int) ([]byte, bool) {
	if len(buf) >= limit {
		return buf, len(data) > 0
	}
	room := limit - len(buf)
	if len(data) <= room {
		return append(buf, data...), false
	}
	return append(buf, data[:room]...), true
}

// finalizeHTTP runs the built-in bounded plain-HTTP/1.x fallback parser, fills
// CaptureArchive.Exchanges material and synthesizes SniffInfo when an external
// sniffer is not registered.
func (f *pcapFlow) finalizeHTTP() {
	if f.protocol != TCP {
		return
	}
	req, reqOK := pcapParseHTTPRequest(f.upBuf)
	reqFromUp := reqOK
	if !reqOK {
		req, reqOK = pcapParseHTTPRequest(f.downBuf)
	}
	resp, respOK := pcapParseHTTPResponse(f.downBuf)
	respFromDown := respOK
	if !respOK {
		resp, respOK = pcapParseHTTPResponse(f.upBuf)
	}
	if !req.ok && !resp.ok {
		return
	}
	ex := &HTTPExchange{FlowID: f.id, Scheme: "http"}
	if req.ok {
		ex.Method = req.method
		ex.Host = req.host
		ex.Path = req.path
		ex.URL = req.url
		ex.Proto = req.proto
		ex.RequestHeaders = req.headers
		ex.RequestBody = req.body
		ex.RequestTruncated = req.truncated || (reqFromUp && f.upTrunc) || (!reqFromUp && f.downTrunc)
	}
	if resp.ok {
		ex.StatusCode = resp.status
		ex.StatusText = resp.statusText
		ex.ResponseHeaders = resp.headers
		ex.ResponseBody = resp.body
		ex.ResponseTruncated = resp.truncated || (respFromDown && f.downTrunc) || (!respFromDown && f.upTrunc)
		if ex.Proto == "" {
			ex.Proto = resp.proto
		}
	}
	f.exchange = ex
	if f.sniff == nil {
		f.sniff = &SniffInfo{}
	}
	if f.sniff.Proto == AppUnknown {
		f.sniff.Proto = AppHTTP
	}
	if f.sniff.Version == "" {
		f.sniff.Version = ex.Proto
	}
	if f.sniff.Host == "" {
		f.sniff.Host = ex.Host
	}
	if f.sniff.Method == "" {
		f.sniff.Method = ex.Method
	}
	if f.sniff.Path == "" {
		f.sniff.Path = ex.Path
	}
	if f.sniff.Summary == "" {
		f.sniff.Summary = pcapHTTPSummary(ex)
	}
}

type pcapHTTPMessage struct {
	ok         bool
	proto      string
	method     string
	target     string
	host       string
	path       string
	url        string
	status     int
	statusText string
	headers    []HTTPHeader
	body       []byte
	truncated  bool
}

func pcapParseHTTPRequest(buf []byte) (pcapHTTPMessage, bool) {
	var msg pcapHTTPMessage
	head, rest, ok := pcapHTTPHead(buf)
	if !ok {
		return msg, false
	}
	lines := pcapHTTPLines(head)
	if len(lines) == 0 {
		return msg, false
	}
	parts := strings.SplitN(lines[0], " ", 3)
	if len(parts) != 3 || !pcapHTTPToken(parts[0]) || !strings.HasPrefix(parts[2], "HTTP/1.") {
		return msg, false
	}
	msg.method = pcapLimitString(parts[0], 32)
	msg.target = pcapLimitString(parts[1], pcapHTTPMaxStringLen)
	msg.proto = pcapLimitString(parts[2], 16)
	msg.headers = pcapHTTPHeaders(lines[1:])
	msg.body, msg.truncated = pcapHTTPBody(msg.headers, rest)
	msg.host = pcapHTTPHeaderValue(msg.headers, "Host")
	msg.path = msg.target
	if u, err := url.Parse(msg.target); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		if msg.host == "" {
			msg.host = u.Host
		}
		msg.path = u.RequestURI()
		msg.url = msg.target
	}
	if msg.url == "" && msg.host != "" {
		msg.url = pcapLimitString("http://"+msg.host+msg.path, pcapHTTPMaxStringLen)
	}
	msg.host = pcapLimitString(msg.host, 512)
	msg.path = pcapLimitString(msg.path, pcapHTTPMaxStringLen)
	msg.ok = true
	return msg, true
}

func pcapParseHTTPResponse(buf []byte) (pcapHTTPMessage, bool) {
	var msg pcapHTTPMessage
	head, rest, ok := pcapHTTPHead(buf)
	if !ok {
		return msg, false
	}
	lines := pcapHTTPLines(head)
	if len(lines) == 0 {
		return msg, false
	}
	parts := strings.SplitN(lines[0], " ", 3)
	if len(parts) < 2 || !strings.HasPrefix(parts[0], "HTTP/1.") || len(parts[1]) != 3 {
		return msg, false
	}
	status, err := strconv.Atoi(parts[1])
	if err != nil || status < 100 || status > 599 {
		return msg, false
	}
	msg.proto = pcapLimitString(parts[0], 16)
	msg.status = status
	if len(parts) == 3 {
		msg.statusText = pcapLimitString(parts[2], 256)
	}
	msg.headers = pcapHTTPHeaders(lines[1:])
	msg.body, msg.truncated = pcapHTTPBody(msg.headers, rest)
	msg.ok = true
	return msg, true
}

func pcapHTTPHead(buf []byte) (head, rest []byte, ok bool) {
	if i := bytes.Index(buf, []byte("\r\n\r\n")); i >= 0 {
		return buf[:i], buf[i+4:], true
	}
	if i := bytes.Index(buf, []byte("\n\n")); i >= 0 {
		return buf[:i], buf[i+2:], true
	}
	return nil, nil, false
}

func pcapHTTPLines(head []byte) []string {
	raw := strings.Split(string(head), "\n")
	if len(raw) > pcapHTTPMaxHeaders+1 {
		raw = raw[:pcapHTTPMaxHeaders+1]
	}
	for i := range raw {
		raw[i] = pcapLimitString(strings.TrimSuffix(raw[i], "\r"), pcapHTTPMaxLineBytes)
	}
	return raw
}

func pcapHTTPToken(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func pcapHTTPHeaders(lines []string) []HTTPHeader {
	headers := make([]HTTPHeader, 0, min(len(lines), pcapHTTPMaxHeaders))
	for _, line := range lines {
		if len(headers) >= pcapHTTPMaxHeaders {
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		headers = append(headers, HTTPHeader{
			Name:  pcapLimitString(name, 256),
			Value: pcapLimitString(strings.TrimSpace(value), pcapHTTPMaxLineBytes),
		})
	}
	return headers
}

func pcapHTTPHeaderValue(headers []HTTPHeader, name string) string {
	for _, h := range headers {
		if strings.EqualFold(h.Name, name) {
			return h.Value
		}
	}
	return ""
}

func pcapHTTPBody(headers []HTTPHeader, rest []byte) ([]byte, bool) {
	contentLength := -1
	chunked := false
	for _, h := range headers {
		switch strings.ToLower(h.Name) {
		case "content-length":
			if n, err := strconv.Atoi(strings.TrimSpace(h.Value)); err == nil && n >= 0 {
				contentLength = n
			}
		case "transfer-encoding":
			if strings.Contains(strings.ToLower(h.Value), "chunked") {
				chunked = true
			}
		}
	}
	if chunked {
		body, ok := pcapDecodeChunked(rest)
		truncated := !ok
		if len(body) > MaxHTTPBodyCaptureBytes {
			body = body[:MaxHTTPBodyCaptureBytes]
			truncated = true
		}
		return body, truncated
	}
	want := contentLength
	if want < 0 {
		want = len(rest)
	}
	take := want
	truncated := false
	if take > len(rest) {
		take = len(rest)
		truncated = true
	}
	if take > MaxHTTPBodyCaptureBytes {
		take = MaxHTTPBodyCaptureBytes
		truncated = true
	}
	body := make([]byte, take)
	copy(body, rest[:take])
	return body, truncated
}

func pcapDecodeChunked(buf []byte) ([]byte, bool) {
	var out []byte
	for {
		lineEnd := bytes.IndexByte(buf, '\n')
		if lineEnd < 0 {
			return out, false
		}
		sizeText := strings.TrimSpace(string(buf[:lineEnd]))
		if i := strings.IndexByte(sizeText, ';'); i >= 0 {
			sizeText = strings.TrimSpace(sizeText[:i])
		}
		size, err := strconv.ParseUint(sizeText, 16, 31)
		if err != nil {
			return out, false
		}
		buf = buf[lineEnd+1:]
		if size == 0 {
			return out, true
		}
		if uint64(len(buf)) < size {
			return append(out, buf...), false
		}
		out = append(out, buf[:size]...)
		buf = buf[size:]
		if len(buf) >= 2 && buf[0] == '\r' && buf[1] == '\n' {
			buf = buf[2:]
		} else if len(buf) >= 1 && buf[0] == '\n' {
			buf = buf[1:]
		}
	}
}

func pcapHTTPSummary(ex *HTTPExchange) string {
	if ex.Method != "" {
		target := ex.Path
		if ex.Host != "" {
			target = ex.Host + ex.Path
		}
		line := strings.TrimSpace(ex.Method + " " + target)
		if ex.Proto != "" {
			line += " " + ex.Proto
		}
		return pcapLimitString(line, 200)
	}
	if ex.StatusCode > 0 {
		return pcapLimitString(strings.TrimSpace(strconv.Itoa(ex.StatusCode)+" "+ex.StatusText), 200)
	}
	return ""
}

func pcapLimitString(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	s = s[:limit]
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if r != utf8.RuneError || size > 1 {
			break
		}
		s = s[:len(s)-1]
	}
	return s
}
