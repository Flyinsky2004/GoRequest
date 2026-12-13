package capture

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"testing"
)

func TestGR59SniffText(t *testing.T) {
	for _, method := range strings.Fields("GET POST PUT DELETE PATCH HEAD OPTIONS CONNECT TRACE") {
		req := method + " /api/items HTTP/1.1\r\nhOsT: api.example.com\r\n\r\n"
		got := SniffPayload(TCP, DirUp, []byte(req))
		if got == nil || got.Proto != AppHTTP || got.Method != method || got.Path != "/api/items" || got.Host != "api.example.com" || got.Version != "HTTP/1.1" || got.Summary != method+" /api/items" {
			t.Fatalf("%s: %+v", method, got)
		}
	}
	if got := SniffPayload(TCP, DirUp, []byte("GET /"+strings.Repeat("x", 400)+" HTTP/1.0\r\n\r\n")); got == nil || len(got.Path) != 256 {
		t.Fatalf("long target: %+v", got)
	}
	if got := SniffPayload(TCP, DirDown, []byte("HTTP/1.0 201 Created\r\n\r\n")); got == nil || got.Version != "HTTP/1.0" || got.Summary != "HTTP/1.0 201 Created" {
		t.Fatalf("response: %+v", got)
	}
	if got := SniffPayload(TCP, DirDown, []byte("SSH-2.0-OpenSSH_9.0\r\n")); got == nil || got.Proto != AppSSH || got.Version != "SSH-2.0" || got.Summary != "SSH-2.0-OpenSSH_9.0" {
		t.Fatalf("ssh: %+v", got)
	}
}

func TestGR59SniffDNS(t *testing.T) {
	head := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for typ, name := range map[byte]string{1: "A", 28: "AAAA", 5: "CNAME", 16: "TXT", 15: "MX", 33: "SRV", 65: "HTTPS", 64: "SVCB", 12: "PTR"} {
		q := append(bytes.Clone(head), "\x03api\x07example\x03com\x00"...)
		q = append(q, 0, typ, 0, 1)
		tcp := append(binary.BigEndian.AppendUint16(nil, uint16(len(q))), q...)
		for _, got := range []*SniffInfo{SniffPayload(UDP, DirUp, q), SniffPayload(TCP, DirDown, tcp)} {
			if got == nil || got.Proto != AppDNS || got.DNSQuery != "api.example.com" || got.DNSType != name || got.Summary != "DNS "+name+" api.example.com" {
				t.Fatalf("type %d: %+v", typ, got)
			}
		}
		if SniffPayload(TCP, DirUp, tcp[:len(tcp)-1]) != nil {
			t.Fatal("short DNS frame")
		}
	}
	// The first question uses a pointer to a name following its class.
	msg := append(bytes.Clone(head), 0xc0, 18, 0, 1, 0, 1)
	msg = append(msg, "\x07example\x03com\x00"...)
	if got := SniffPayload(UDP, DirDown, msg); got == nil || got.DNSQuery != "example.com" {
		t.Fatalf("compressed: %+v", got)
	}
	for _, pos := range []byte{12, 255} {
		msg[13] = pos
		if got := SniffPayload(UDP, DirUp, msg); got != nil {
			t.Fatalf("bad pointer: %+v", got)
		}
	}
}

func gr59Vector(v []byte) []byte {
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(v))), v...)
}

func gr59Hello(client, tls13 bool, alpn string) []byte {
	body := append([]byte{3, 3}, make([]byte, 33)...) // random and empty session ID
	var ext []byte
	kind := byte(2)
	if client {
		kind = 1
		body = append(body, 0, 2, 0x13, 1, 1, 0)
		name := append([]byte{0}, gr59Vector([]byte("api.example.com"))...)
		ext = append([]byte{0, 0}, gr59Vector(gr59Vector(name))...)
	} else {
		body = append(body, 0x13, 1, 0)
	}
	ext = append(ext, 0, 16)
	ext = append(ext, gr59Vector(gr59Vector(append([]byte{byte(len(alpn))}, alpn...)))...)
	if tls13 {
		if client {
			ext = append(ext, 0, 43, 0, 5, 4, 3, 4, 3, 3)
		} else {
			ext = append(ext, 0, 43, 0, 2, 3, 4)
		}
	}
	body = append(body, gr59Vector(ext)...)
	return append([]byte{kind, 0}, gr59Vector(body)...)
}

func gr59TLS(hello []byte) []byte { return append([]byte{22, 3, 1}, gr59Vector(hello)...) }

func TestGR59SniffTLS(t *testing.T) {
	for _, client := range []bool{true, false} {
		for tls13, ver := range map[bool]string{false: "TLS 1.2", true: "TLS 1.3"} {
			hello := gr59Hello(client, tls13, "h2")
			input := append(gr59TLS(hello[:19]), gr59TLS(hello[19:])...)
			got := SniffPayload(TCP, DirUp, input)
			if got == nil || got.Proto != AppHTTPS || got.Version != ver || got.ALPN != "h2" || client && got.SNI != "api.example.com" || !client && got.SNI != "" {
				t.Fatalf("%s client=%v: %+v", ver, client, got)
			}
			for i := range input {
				if SniffPayload(TCP, DirUp, input[:i]) != nil {
					t.Fatalf("accepted prefix %d", i)
				}
			}
		}
	}
}

// Construct independently of the sniffer, using crypto/hkdf and the
// reference destination ID and client keys from RFC 9001/9369 Appendix A.
func gr59Initial(t *testing.T, v2 bool, frames []byte, pn byte) []byte {
	t.Helper()
	decode := func(s string) []byte {
		v, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	salt, label, want := "38762cf7f55934b34d179ae6a4c80cadccbb7f0a", "quic", "1f369613dd76d5467730efcbe3b1a22d"
	header := decode("c30000000108")
	if v2 {
		salt, label, want = "0dede3def700a6db819381be6e269dcbf9bd2ed9", "quicv2", "8b1a0bc121284290a29e0971b5cd045d"
		header = decode("d36b3343cf08")
	}
	id := decode("8394c8f03e515708")
	initial, err := hkdf.Extract(sha256.New, id, decode(salt))
	if err != nil {
		t.Fatal(err)
	}
	expand := func(secret []byte, name string, size int) []byte {
		name = "tls13 " + name
		info := string([]byte{0, byte(size), byte(len(name))}) + name + "\x00"
		out, err := hkdf.Expand(sha256.New, secret, info, size)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	client := expand(initial, "client in", 32)
	key := expand(client, label+" key", 16)
	if !bytes.Equal(key, decode(want)) {
		t.Fatalf("fixture key %x", key)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := expand(client, label+" iv", 12)
	nonce[11] ^= pn
	header = append(header, id...)
	header = append(header, 0, 0, 0x44, 0x9e, 0, 0, 0, pn)
	plain := make([]byte, 1162)
	copy(plain, frames)
	packet := append(header, gcm.Seal(nil, nonce, plain, header)...)
	hp, err := aes.NewCipher(expand(client, label+" hp", 16))
	if err != nil {
		t.Fatal(err)
	}
	var mask [16]byte
	hp.Encrypt(mask[:], packet[22:38])
	packet[0] ^= mask[0] & 15
	for i := range 4 {
		packet[18+i] ^= mask[1+i]
	}
	return packet
}

func TestGR59SniffQUIC(t *testing.T) {
	hello := gr59Hello(true, true, "h3")
	tail := append([]byte{6, 40, byte(len(hello) - 40)}, hello[40:]...)
	head := append([]byte{6, 0, 40}, hello[:40]...)
	for v2, ver := range map[bool]string{false: "QUIC v1", true: "QUIC v2"} {
		frames := []byte{0, 1, 2, 0, 0, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0}
		frames = append(append(frames, tail...), head...)
		packet := gr59Initial(t, v2, frames, 2)
		original := bytes.Clone(packet)
		got := SniffPayload(UDP, DirUp, packet)
		if got == nil || got.Proto != AppQUIC || got.Version != ver || got.SNI != "api.example.com" || got.ALPN != "h3" || got.Summary != ver+" · api.example.com (h3)" || !bytes.Equal(original, packet) {
			t.Fatalf("%s: %+v", ver, got)
		}
		for i := range packet {
			if SniffPayload(UDP, DirUp, packet[:i]) != nil {
				t.Fatalf("accepted prefix %d", i)
			}
		}
		packet[len(packet)-1] ^= 1
		if SniffPayload(UDP, DirUp, packet) != nil {
			t.Fatal("accepted modified tag")
		}
		var split quicInitial
		if split.inspect(gr59Initial(t, v2, tail, 1)) != nil {
			t.Fatal("gap accepted")
		}
		if got := split.inspect(gr59Initial(t, v2, head, 0)); got == nil || got.ALPN != "h3" {
			t.Fatalf("split Initial: %+v", got)
		}
	}
}

func FuzzGR59Sniff(f *testing.F) {
	for _, input := range [][]byte{nil, {22, 3, 1, 255, 255}, {0xc0, 0, 0, 0, 1, 0xff}, gr59TLS(gr59Hello(true, true, "h2")), []byte("GET / HTTP/1.1\r\n"), bytes.Repeat([]byte{255}, sniffLimit+10)} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		SniffPayload(TCP, DirUp, b)
		SniffPayload(UDP, DirUp, b)
		var initial quicInitial
		initial.frames(b)
		make(stackFragments).parse(b, DirDown)
		(&stackService{}).acceptIP(b)
	})
}
