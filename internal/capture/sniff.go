package capture

import (
	"bytes"
	"encoding/binary"
	"strconv"
	"strings"

	"golang.org/x/net/dns/dnsmessage"
)

func init() { registerSniffer(sniffPayload) }

const sniffLimit = 64 << 10

func sniffPayload(l4 Protocol, dir PacketDirection, payload []byte) *SniffInfo {
	b := payload[:min(len(payload), sniffLimit+2)]
	switch l4 {
	case TCP:
		if len(b) < 2 {
			return nil
		}
		if b[0] == 22 {
			if info := sniffTLS(b); info != nil {
				return info
			}
		}
		if bytes.HasPrefix(b, []byte("SSH-2.0-")) {
			line, _, _ := bytes.Cut(b[:min(len(b), 255)], []byte("\n"))
			banner := strings.TrimSuffix(string(line), "\r")
			if len(banner) > 8 && sniffPrintable(banner) {
				return &SniffInfo{Proto: AppSSH, Version: "SSH-2.0", Summary: banner}
			}
		}
		if b[0] >= 'A' && b[0] <= 'Z' {
			if info := sniffHTTP(b); info != nil {
				return info
			}
		}
		if n := int(binary.BigEndian.Uint16(b)); n >= 17 && n <= len(b)-2 {
			return sniffDNS(b[2 : 2+n])
		}
	case UDP:
		if dir != DirDown {
			var initial quicInitial
			if info := initial.inspect(b); info != nil {
				return info
			}
		}
		return sniffDNS(b)
	}
	return nil
}

func sniffPrintable(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] > 126 {
			return false
		}
	}
	return true
}

func sniffShort(s string, limit int) string {
	return strings.Clone(s[:min(len(s), limit)])
}

func httpRequestInfo(method, path, version, host string) *SniffInfo {
	path = sniffShort(path, 256)
	return &SniffInfo{Proto: AppHTTP, Version: version, Method: method, Path: path, Host: sniffShort(host, 256), Summary: method + " " + path}
}

func sniffHTTP(b []byte) *SniffInfo {
	line, rest, _ := bytes.Cut(b, []byte("\n"))
	start := strings.TrimSuffix(string(line), "\r")
	if !sniffPrintable(start) {
		return nil
	}
	first, tail, ok := strings.Cut(start, " ")
	if !ok {
		return nil
	}
	if first == "HTTP/1.1" || first == "HTTP/1.0" {
		code, _, _ := strings.Cut(tail, " ")
		n, err := strconv.Atoi(code)
		if len(code) != 3 || err != nil || n < 100 || n > 599 {
			return nil
		}
		return &SniffInfo{Proto: AppHTTP, Version: strings.Clone(first), Summary: sniffShort(start, 256)}
	}
	switch first {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "HEAD", "OPTIONS", "CONNECT", "TRACE":
	default:
		return nil
	}
	path, version, ok := strings.Cut(tail, " ")
	if !ok || path == "" || (version != "HTTP/1.1" && version != "HTTP/1.0") {
		return nil
	}
	info := httpRequestInfo(strings.Clone(first), path, strings.Clone(version), "")
	for len(rest) > 0 {
		line, rest, ok = bytes.Cut(rest, []byte("\n"))
		if !ok || len(line) == 0 || bytes.Equal(line, []byte("\r")) {
			break
		}
		name, value, ok := bytes.Cut(line, []byte(":"))
		if ok && bytes.EqualFold(name, []byte("Host")) {
			host := string(bytes.TrimSpace(value))
			if sniffPrintable(host) {
				info.Host = sniffShort(host, 256)
			}
			break
		}
	}
	return info
}

var sniffDNSTypes = map[dnsmessage.Type]string{
	1: "A", 2: "NS", 5: "CNAME", 6: "SOA", 12: "PTR", 15: "MX", 16: "TXT", 28: "AAAA",
	33: "SRV", 35: "NAPTR", 43: "DS", 46: "RRSIG", 47: "NSEC", 48: "DNSKEY",
	64: "SVCB", 65: "HTTPS", 255: "ANY", 257: "CAA",
}

func sniffDNS(b []byte) *SniffInfo {
	// Parser.Question bounds both expanded names and compression pointer hops.
	if len(b) < 17 || b[2]&0x78 != 0 || b[3]&0x40 != 0 {
		return nil
	}
	if questions := int(binary.BigEndian.Uint16(b[4:])); questions == 0 || questions > (len(b)-12)/5 {
		return nil
	}
	var p dnsmessage.Parser
	if _, err := p.Start(b); err != nil {
		return nil
	}
	q, err := p.Question()
	if err != nil || q.Type == 0 || q.Class&0x7fff != 1 {
		return nil
	}
	name := q.Name.String()
	if name != "." {
		name = strings.TrimSuffix(name, ".")
	}
	if !sniffPrintable(name) {
		return nil
	}
	kind := sniffDNSTypes[q.Type]
	if kind == "" {
		kind = "TYPE" + strconv.Itoa(int(q.Type))
	}
	return &SniffInfo{Proto: AppDNS, Version: "DNS", DNSQuery: name, DNSType: kind, Summary: "DNS " + kind + " " + name}
}

// wireBytes only advances on success. Lengths read from the network are
// checked against the remaining input before converting to a slice index.
type wireBytes []byte

func (b *wireBytes) take(n uint64) []byte {
	if n > uint64(len(*b)) {
		return nil
	}
	v := (*b)[:n]
	*b = (*b)[n:]
	return v
}

func (b *wireBytes) vector(width int) wireBytes {
	size := b.take(uint64(width))
	if size == nil {
		return nil
	}
	var n uint64
	for _, v := range size {
		n = n<<8 | uint64(v)
	}
	return b.take(n)
}

func sniffTLS(data wireBytes) *SniffInfo {
	var hello []byte
	for len(data) >= 5 && data[0] == 22 && data[1] == 3 && data[2] <= 4 {
		data = data[3:]
		record := data.vector(2)
		if len(record) == 0 || len(record) > 1<<14 {
			return nil
		}
		hello = append(hello, record...)
		if len(hello) >= 4 && len(hello)-4 >= int(binary.BigEndian.Uint32(hello)&0xffffff) {
			return sniffHello(hello)
		}
	}
	return nil
}

func sniffHello(handshake wireBytes) *SniffInfo {
	if len(handshake) < 4 || (handshake[0] != 1 && handshake[0] != 2) {
		return nil
	}
	client := handshake[0] == 1
	handshake = handshake[1:]
	body := handshake.vector(3)
	fixed := body.take(34) // legacy_version, random
	session := body.vector(1)
	if fixed == nil || session == nil || len(session) > 32 {
		return nil
	}
	version := binary.BigEndian.Uint16(fixed)
	if client {
		suites := body.vector(2)
		if len(suites) == 0 || len(suites)%2 != 0 || len(body.vector(1)) == 0 {
			return nil
		}
	} else if body.take(3) == nil { // cipher suite, compression
		return nil
	}
	info := &SniffInfo{Proto: AppHTTPS}
	if len(body) > 0 {
		extensions := body.vector(2)
		if extensions == nil || len(body) != 0 {
			return nil
		}
		for len(extensions) > 0 {
			kind := extensions.take(2)
			ext := extensions.vector(2)
			if kind == nil || ext == nil {
				return nil
			}
			switch binary.BigEndian.Uint16(kind) {
			case 0:
				if !client {
					continue
				}
				names := ext.vector(2)
				if len(names) == 0 || len(ext) != 0 {
					return nil
				}
				for len(names) > 0 {
					typ := names[0]
					names = names[1:]
					value := names.vector(2)
					if len(value) == 0 {
						return nil
					}
					if typ == 0 && len(value) <= 253 && sniffPrintable(string(value)) && !bytes.ContainsAny(value, " /\\") {
						info.SNI = string(value)
					}
				}
			case 16:
				list := ext.vector(2)
				if len(list) == 0 || len(ext) != 0 {
					return nil
				}
				for len(list) > 0 {
					proto := list.vector(1)
					if len(proto) == 0 {
						return nil
					}
					if info.ALPN == "" && sniffPrintable(string(proto)) {
						info.ALPN = string(proto)
					}
				}
			case 43:
				versions := ext
				if client {
					versions = ext.vector(1)
					if len(ext) != 0 {
						return nil
					}
				} else if len(ext) != 2 {
					return nil
				}
				if len(versions) == 0 || len(versions)%2 != 0 {
					return nil
				}
				var best uint16
				for len(versions) > 0 {
					v := binary.BigEndian.Uint16(versions)
					versions = versions[2:]
					if v >= 0x0301 && v <= 0x0304 {
						best = max(v, best)
					}
				}
				if best != 0 {
					version = best
				}
			}
		}
	}
	if version < 0x0301 || version > 0x0304 {
		return nil
	}
	info.Version = "TLS 1." + strconv.Itoa(int(version-0x0301))
	info.Summary = helloSummary(info)
	return info
}

func helloSummary(info *SniffInfo) string {
	s := info.Version
	if info.SNI != "" {
		s += " · " + info.SNI
	}
	if info.ALPN != "" {
		s += " (" + info.ALPN + ")"
	}
	return s
}
