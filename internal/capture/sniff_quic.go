package capture

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
)

const (
	quicVersion1 = 0x00000001
	quicVersion2 = 0x6b3343cf
)

// Only client Initial packets have the public key material needed here.
// No session traffic keys, Handshake, 0-RTT or 1-RTT payloads are processed.
type quicInitial struct {
	version    uint32
	dcid       []byte
	data       []byte
	present    []bool
	contiguous int
}

func (b *wireBytes) quicInt() (uint64, bool) {
	if len(*b) == 0 {
		return 0, false
	}
	v := b.take(1 << ((*b)[0] >> 6))
	if v == nil {
		return 0, false
	}
	n := uint64(v[0] & 63)
	for _, c := range v[1:] {
		n = n<<8 | uint64(c)
	}
	return n, true
}

// HKDF-Expand-Label with empty context. All Initial outputs fit one
// SHA-256 expansion block (RFC 9001 §5.2, RFC 9369 §3.3).
func initialLabel(secret []byte, label string, n byte) []byte {
	label = "tls13 " + label
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte{0, n, byte(len(label))})
	mac.Write([]byte(label))
	mac.Write([]byte{0, 1})
	return mac.Sum(nil)[:n]
}

func openInitial(packet []byte, pos int, dcid []byte, version uint32) []byte {
	salt := []byte{0x38, 0x76, 0x2c, 0xf7, 0xf5, 0x59, 0x34, 0xb3, 0x4d, 0x17, 0x9a, 0xe6, 0xa4, 0xc8, 0x0c, 0xad, 0xcc, 0xbb, 0x7f, 0x0a}
	label := "quic"
	if version == quicVersion2 {
		salt = []byte{0x0d, 0xed, 0xe3, 0xde, 0xf7, 0x00, 0xa6, 0xdb, 0x81, 0x93, 0x81, 0xbe, 0x6e, 0x26, 0x9d, 0xcb, 0xf9, 0xbd, 0x2e, 0xd9}
		label = "quicv2"
	}
	extract := hmac.New(sha256.New, salt)
	extract.Write(dcid)
	secret := initialLabel(extract.Sum(nil), "client in", 32)
	hp, err := aes.NewCipher(initialLabel(secret, label+" hp", 16))
	if err != nil || pos <= 0 || pos > len(packet)-4-aes.BlockSize {
		return nil
	}
	var mask [aes.BlockSize]byte
	hp.Encrypt(mask[:], packet[pos+4:pos+4+aes.BlockSize])
	first := packet[0] ^ (mask[0] & 15)
	if first&0x0c != 0 {
		return nil
	}
	n := int(first&3) + 1
	header := bytes.Clone(packet[:pos+n])
	header[0] = first
	iv := initialLabel(secret, label+" iv", 12)
	// The initial flight starts at packet number zero. XOR its encoded
	// low bytes into the right-aligned nonce, without changing input.
	for i := 0; i < n; i++ {
		header[pos+i] ^= mask[i+1]
		iv[len(iv)-n+i] ^= header[pos+i]
	}
	key, err := aes.NewCipher(initialLabel(secret, label+" key", 16))
	if err != nil {
		return nil
	}
	aead, err := cipher.NewGCM(key)
	if err != nil {
		return nil
	}
	plain, err := aead.Open(nil, iv, packet[pos+n:], header)
	if err != nil {
		return nil
	}
	return plain
}

func (q *quicInitial) inspect(datagram wireBytes) *SniffInfo {
	for len(datagram) >= 7 && datagram[0]&0xc0 == 0xc0 {
		start := datagram
		version := binary.BigEndian.Uint32(start[1:])
		packetType := start[0] & 0x30
		if !(version == quicVersion1 && packetType == 0 || version == quicVersion2 && packetType == 0x10) {
			break
		}
		datagram = datagram[5:]
		dcid := datagram.vector(1)
		scid := datagram.vector(1)
		if len(dcid) == 0 || len(dcid) > 20 || scid == nil || len(scid) > 20 {
			break
		}
		token, ok := datagram.quicInt()
		if !ok || datagram.take(token) == nil {
			break
		}
		size, ok := datagram.quicInt()
		pos := len(start) - len(datagram)
		if !ok || size < 20 || datagram.take(size) == nil {
			break
		}
		plain := openInitial(start[:pos+int(size)], pos, dcid, version)
		if plain == nil {
			break
		}
		if q.version != version || !bytes.Equal(q.dcid, dcid) {
			*q = quicInitial{version: version, dcid: bytes.Clone(dcid)}
		}
		if !q.frames(plain) {
			*q = quicInitial{}
			break
		}
		if q.contiguous >= 4 && q.data[0] == 1 {
			if info := sniffHello(q.data[:q.contiguous]); info != nil {
				info.Proto = AppQUIC
				info.Version = "QUIC v1"
				if version == quicVersion2 {
					info.Version = "QUIC v2"
				}
				info.Summary = helloSummary(info)
				return info
			}
		}
	}
	return nil
}

func (q *quicInitial) frames(b wireBytes) bool {
	for len(b) > 0 {
		kind, ok := b.quicInt()
		if !ok {
			return false
		}
		switch kind {
		case 0, 1: // PADDING, PING
		case 2, 3: // ACK, ACK_ECN
			if _, ok = b.quicInt(); !ok {
				return false
			}
			if _, ok = b.quicInt(); !ok {
				return false
			}
			ranges, ok := b.quicInt()
			if !ok || ranges > uint64(len(b)/2) {
				return false
			}
			fields := 1 + 2*ranges
			if kind == 3 {
				fields += 3
			}
			for range fields {
				if _, ok = b.quicInt(); !ok {
					return false
				}
			}
		case 6: // CRYPTO offsets may arrive out of order or overlap.
			offset, ok := b.quicInt()
			if !ok || offset > sniffLimit {
				return false
			}
			size, ok := b.quicInt()
			if !ok || size > sniffLimit-offset {
				return false
			}
			data := b.take(size)
			if data == nil {
				return false
			}
			if extra := int(offset+size) - len(q.data); extra > 0 {
				q.data = append(q.data, make([]byte, extra)...)
				q.present = append(q.present, make([]bool, extra)...)
			}
			for i, c := range data {
				j := int(offset) + i
				if q.present[j] && q.data[j] != c {
					return false
				}
				q.data[j], q.present[j] = c, true
			}
			for q.contiguous < len(q.present) && q.present[q.contiguous] {
				q.contiguous++
			}
		default:
			return false
		}
	}
	return true
}
