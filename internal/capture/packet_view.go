package capture

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Wire-format bounds and caps used by the GR59 packet view implementation.
const (
	ipv4MinHeaderLen = 20
	tcpMinHeaderLen  = 20
	udpHeaderLen     = 8
	ipProtoICMP      = 1
	ipProtoTCP       = 6
	ipProtoUDP       = 17
	hexDumpLineBytes = 16
	payloadTextLimit = 8192

	hexDigits = "0123456789abcdef"
)

// init wires the packet inspection implementation into the frozen inspection
// API. Registration runs once at package load.
func init() {
	registerPacketView(parsePacketView, formatHexDump, filterPackets)
}

// parsePacketView breaks one captured packet into IPv4/TCP/UDP header fields,
// payload bytes, a protocol sniff, and Hex+ASCII dumps. It never panics on
// truncated or malformed input: unusable headers simply leave their fields
// zeroed.
func parsePacketView(pkt PacketRecord) PacketView {
	view := PacketView{
		Seq:         pkt.Seq,
		Timestamp:   pkt.Timestamp,
		Direction:   pkt.Direction,
		Src:         pkt.Src,
		Dst:         pkt.Dst,
		L4Proto:     pkt.L4Proto,
		AppProto:    pkt.AppProto,
		TotalLen:    pkt.TotalLen,
		CapturedLen: pkt.CapturedLen,
	}

	raw := pkt.Raw
	var payload []byte
	if len(raw) >= ipv4MinHeaderLen && raw[0]>>4 == 4 {
		ihl := int(raw[0]&0x0f) * 4
		if ihl >= ipv4MinHeaderLen && ihl <= len(raw) && looksLikeIPv4(pkt, raw, ihl) {
			payload = parseIPv4View(&view, raw, ihl)
		}
	}
	if !view.HasIPv4 {
		// Not an IPv4 datagram (for example a local proxy plaintext HTTP
		// segment): the record's payload offset is authoritative.
		offset := pkt.PayloadOffset
		if offset < 0 || offset > len(raw) {
			offset = 0
		}
		view.PayloadOffset = offset
		payload = raw[offset:]
	}

	view.PayloadLen = len(payload)
	view.Sniff = SniffPayload(view.L4Proto, view.Direction, payload)
	if view.AppProto == AppUnknown && view.Sniff != nil {
		view.AppProto = view.Sniff.Proto
	}
	view.RawHex = formatHexDump(raw)
	view.PayloadHex = formatHexDump(payload)
	view.PayloadText = formatPrintablePayload(payload, payloadTextLimit)
	return view
}

// looksLikeIPv4 guards the version-nibble check against plaintext L4 payloads
// captured in proxy mode: HTTP segments such as "GET ..." ('G' = 0x47, IHL 28)
// or "HTTP/1.1 ..." ('H' = 0x48, IHL 32) share the IPv4 nibble once long
// enough. Records explicitly marked HTTP/CONNECT never parse as IPv4, and a
// transport hint must agree with the IP protocol byte.
func looksLikeIPv4(pkt PacketRecord, raw []byte, ihl int) bool {
	switch pkt.L4Proto {
	case HTTP, CONNECT:
		return false
	case TCP:
		if raw[9] != ipProtoTCP {
			return false
		}
	case UDP:
		if raw[9] != ipProtoUDP {
			return false
		}
	default:
		// No transport hint (or an unknown one): accept only the control-byte
		// protocols used by wire captures; ASCII letters never match.
		switch raw[9] {
		case ipProtoICMP, ipProtoTCP, ipProtoUDP:
		default:
			return false
		}
	}
	return int(binary.BigEndian.Uint16(raw[2:4])) >= ihl
}

// parseIPv4View fills IPv4 and transport fields for a datagram whose IPv4
// header was validated. It returns the L4 payload slice.
func parseIPv4View(view *PacketView, raw []byte, ihl int) []byte {
	view.HasIPv4 = true
	view.IPVersion = 4
	view.IPIHL = uint8(ihl)
	view.IPTotalLen = binary.BigEndian.Uint16(raw[2:4])
	view.IPID = binary.BigEndian.Uint16(raw[4:6])
	view.IPTTL = raw[8]
	view.IPProto = raw[9]
	view.IPSrc = net.IP(raw[12:16]).String()
	view.IPDst = net.IP(raw[16:20]).String()
	if view.Src == "" {
		view.Src = view.IPSrc
	}
	if view.Dst == "" {
		view.Dst = view.IPDst
	}

	switch view.IPProto {
	case ipProtoTCP:
		if view.L4Proto == "" {
			view.L4Proto = TCP
		}
		if len(raw) < ihl+tcpMinHeaderLen {
			return nil
		}
		seg := raw[ihl:]
		view.HasTCP = true
		view.TCPSrcPort = binary.BigEndian.Uint16(seg[0:2])
		view.TCPDstPort = binary.BigEndian.Uint16(seg[2:4])
		view.TCPSeq = binary.BigEndian.Uint32(seg[4:8])
		view.TCPAck = binary.BigEndian.Uint32(seg[8:12])
		view.TCPFlags = seg[13]
		view.TCPFlagsText = tcpFlagsText(seg[13])
		view.TCPWindow = binary.BigEndian.Uint16(seg[14:16])

		offset := ihl + int(seg[12]>>4)*4
		if offset < ihl+tcpMinHeaderLen {
			offset = ihl + tcpMinHeaderLen
		}
		if offset > len(raw) {
			offset = len(raw)
		}
		view.PayloadOffset = offset
		return raw[offset:]
	case ipProtoUDP:
		if view.L4Proto == "" {
			view.L4Proto = UDP
		}
		if len(raw) < ihl+udpHeaderLen {
			return nil
		}
		seg := raw[ihl:]
		view.HasUDP = true
		view.UDPSrcPort = binary.BigEndian.Uint16(seg[0:2])
		view.UDPDstPort = binary.BigEndian.Uint16(seg[2:4])
		view.UDPLen = binary.BigEndian.Uint16(seg[4:6])
		view.PayloadOffset = ihl + udpHeaderLen
		return raw[ihl+udpHeaderLen:]
	}
	return nil
}

// tcpFlagsText renders TCP control flags as a comma-separated uppercase list
// in wire-bit order, e.g. "SYN,ACK".
func tcpFlagsText(flags uint8) string {
	names := make([]string, 0, 8)
	for _, flag := range [...]struct {
		bit  uint8
		name string
	}{
		{0x01, "FIN"},
		{0x02, "SYN"},
		{0x04, "RST"},
		{0x08, "PSH"},
		{0x10, "ACK"},
		{0x20, "URG"},
		{0x40, "ECE"},
		{0x80, "CWR"},
	} {
		if flags&flag.bit != 0 {
			names = append(names, flag.name)
		}
	}
	return strings.Join(names, ",")
}

// formatHexDump renders data as a Wireshark-style 16-byte Hex+ASCII dump with
// an 8-byte grouping gap and a padded ASCII column. It returns "" for no data.
func formatHexDump(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var b strings.Builder
	b.Grow((len(data)/hexDumpLineBytes + 1) * 80)
	for offset := 0; offset < len(data); offset += hexDumpLineBytes {
		if offset > 0 {
			b.WriteByte('\n')
		}
		end := offset + hexDumpLineBytes
		if end > len(data) {
			end = len(data)
		}
		row := data[offset:end]

		writeHexOffset(&b, offset)
		for i := 0; i < 8; i++ {
			writeHexCell(&b, row, i)
		}
		b.WriteByte(' ')
		for i := 8; i < hexDumpLineBytes; i++ {
			writeHexCell(&b, row, i)
		}
		b.WriteByte(' ')

		b.WriteByte('|')
		for _, c := range row {
			if c >= 0x20 && c <= 0x7e {
				b.WriteByte(c)
			} else {
				b.WriteByte('.')
			}
		}
		b.WriteByte('|')
	}
	return b.String()
}

func writeHexOffset(b *strings.Builder, offset int) {
	// %04x matches Wireshark's four-digit minimum and widens naturally for
	// dumps larger than 64 KiB.
	fmt.Fprintf(b, "%04x  ", offset)
}

func writeHexCell(b *strings.Builder, row []byte, i int) {
	if i < len(row) {
		b.WriteByte(hexDigits[row[i]>>4])
		b.WriteByte(hexDigits[row[i]&0x0f])
	} else {
		b.WriteString("  ")
	}
	b.WriteByte(' ')
}

// formatPrintablePayload keeps printable UTF-8/ASCII plus CR, LF and TAB,
// replaces every other control or binary byte with '.', and appends a
// truncation notice when data exceeds limit bytes.
func formatPrintablePayload(data []byte, limit int) string {
	if len(data) == 0 {
		return ""
	}
	truncated := 0
	if limit > 0 && len(data) > limit {
		// Back off to a rune boundary so a multi-byte character is never split.
		cut := limit
		for cut > 0 && cut < len(data) && !utf8.RuneStart(data[cut]) {
			cut--
		}
		truncated = len(data) - cut
		data = data[:cut]
	}
	var b strings.Builder
	b.Grow(len(data) + 32)
	for i := 0; i < len(data); {
		c := data[i]
		if c < utf8.RuneSelf {
			switch c {
			case '\r', '\n', '\t':
				b.WriteByte(c)
			default:
				if c >= 0x20 && c <= 0x7e {
					b.WriteByte(c)
				} else {
					b.WriteByte('.')
				}
			}
			i++
			continue
		}
		r, size := utf8.DecodeRune(data[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteByte('.')
			i++
			continue
		}
		if unicode.IsPrint(r) {
			b.Write(data[i : i+size])
		} else {
			b.WriteByte('.')
		}
		i += size
	}
	if truncated > 0 {
		fmt.Fprintf(&b, "\n... truncated %d bytes", truncated)
	}
	return b.String()
}

// filterPackets returns deep copies of packets matching every set filter
// condition, in original order, stopping after Limit matches when set.
func filterPackets(packets []PacketRecord, f PacketFilter) []PacketRecord {
	endpoint := strings.ToLower(f.Endpoint)
	query := strings.ToLower(f.Query)
	var matched []PacketRecord
	for _, pkt := range packets {
		if f.FlowID != 0 && pkt.FlowID != f.FlowID {
			continue
		}
		if endpoint != "" && !containsFold(pkt.Src, endpoint) && !containsFold(pkt.Dst, endpoint) {
			continue
		}
		if f.AppProto != "" && !packetMatchesAppProto(pkt, f.AppProto) {
			continue
		}
		if f.Direction != "" && pkt.Direction != f.Direction {
			continue
		}
		if query != "" && !packetMatchesQuery(pkt, query) {
			continue
		}
		matched = append(matched, pkt.Clone())
		if f.Limit > 0 && len(matched) >= f.Limit {
			break
		}
	}
	return matched
}

// packetMatchesAppProto applies the sniffed-protocol filter, including the
// transport fallbacks for the AppTCP/AppUDP buckets.
func packetMatchesAppProto(pkt PacketRecord, want AppProto) bool {
	if pkt.AppProto == want {
		return true
	}
	switch want {
	case AppTCP:
		return pkt.L4Proto == TCP
	case AppUDP:
		return pkt.L4Proto == UDP
	}
	return false
}

// packetMatchesQuery matches query (already lowercased) against searchable
// packet metadata or printable ASCII runs inside the raw bytes.
func packetMatchesQuery(pkt PacketRecord, query string) bool {
	if containsFold(pkt.Summary, query) || containsFold(pkt.Src, query) ||
		containsFold(pkt.Dst, query) || containsFold(string(pkt.AppProto), query) {
		return true
	}
	return printableRunsMatch(pkt.Raw, query)
}

func containsFold(s, lower string) bool {
	return strings.Contains(strings.ToLower(s), lower)
}

// printableRunsMatch reports whether any contiguous printable-ASCII run in raw
// contains the lowercased query.
func printableRunsMatch(raw []byte, query string) bool {
	start := -1
	for i := 0; i <= len(raw); i++ {
		printable := i < len(raw) && raw[i] >= 0x20 && raw[i] <= 0x7e
		if printable {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			if strings.Contains(strings.ToLower(string(raw[start:i])), query) {
				return true
			}
			start = -1
		}
	}
	return false
}
