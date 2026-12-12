package capture

import (
	"bytes"
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

const stackTestTarget = "192.0.2.10"

var (
	stackTestLocal = tcpip.AddrFrom4([4]byte{192, 0, 2, 20})
	stackTestDest  = tcpip.AddrFrom4([4]byte{192, 0, 2, 10})
)

type stackTestDevice struct {
	in, out  chan []byte
	closed   chan struct{}
	dials    atomic.Int32
	dial     func(context.Context, string, string) (net.Conn, error)
	writeErr error
	writing  chan struct{}
}

func stackNewDevice() *stackTestDevice {
	return &stackTestDevice{in: make(chan []byte, 16), out: make(chan []byte, 16), closed: make(chan struct{})}
}

func (*stackTestDevice) MTU() int { return 1500 }

func (d *stackTestDevice) ReadPacket(b []byte) (int, error) {
	select {
	case p := <-d.in:
		if p == nil {
			return 0, io.EOF
		}
		if len(p) > len(b) {
			return 0, io.ErrShortBuffer
		}
		return copy(b, p), nil
	case <-d.closed:
		return 0, net.ErrClosed
	}
}

func (d *stackTestDevice) WritePacket(b []byte) error {
	if d.writing != nil {
		close(d.writing)
		<-d.closed
		return net.ErrClosed
	}
	if d.writeErr != nil {
		return d.writeErr
	}
	select {
	case d.out <- bytes.Clone(b):
		return nil
	case <-d.closed:
		return net.ErrClosed
	}
}

func (d *stackTestDevice) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	d.dials.Add(1)
	if d.dial == nil {
		return nil, ErrDial
	}
	return d.dial(ctx, network, address)
}

func (d *stackTestDevice) Close() error {
	close(d.closed)
	return nil
}

func (d *stackTestDevice) start(t *testing.T, exit Exit) *Session {
	t.Helper()
	cfg := Config{Mode: ModeTUN, TargetIPv4: stackTestTarget, Exit: exit}
	if exit != Direct {
		cfg.Upstream = "127.0.0.1:1080"
	}
	b := backends{stack: installed.stack, device: func(context.Context, Config) (Device, error) { return d, nil }}
	s, err := b.start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.Stop() == ErrStopTimeout {
			t.Error("stack teardown stalled")
		}
	})
	return s
}

func (d *stackTestDevice) packet(t *testing.T, protocol tcpip.TransportProtocolNumber) []byte {
	t.Helper()
	select {
	case b := <-d.out:
		ip := header.IPv4(b)
		if len(b) > d.MTU() || !ip.IsValid(len(b)) || int(ip.TotalLength()) != len(b) ||
			!ip.IsChecksumValid() || ip.TransportProtocol() != protocol ||
			ip.SourceAddress() != stackTestDest || ip.DestinationAddress() != stackTestLocal {
			t.Fatal("invalid return packet")
		}
		return ip.Payload()
	case <-time.After(3 * time.Second):
		t.Fatal("missing return packet")
	}
	return nil
}

func stackTestIP(proto tcpip.TransportProtocolNumber, n int) header.IPv4 {
	ip := make(header.IPv4, header.IPv4MinimumSize+n)
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(len(ip)), TTL: 64, Protocol: uint8(proto),
		SrcAddr: stackTestLocal, DstAddr: stackTestDest,
	})
	ip.SetChecksum(^ip.CalculateChecksum())
	return ip
}

func stackTestDatagram(data string) header.IPv4 {
	ip := stackTestIP(header.UDPProtocolNumber, header.UDPMinimumSize+len(data))
	h := header.UDP(ip.Payload())
	h.Encode(&header.UDPFields{SrcPort: 50000, DstPort: 1234, Length: uint16(len(h))})
	copy(h.Payload(), data)
	return ip
}

func stackTestSegment(seq, ack uint32, flags header.TCPFlags, data string) header.IPv4 {
	ip := stackTestIP(header.TCPProtocolNumber, header.TCPMinimumSize+len(data))
	h := header.TCP(ip.Payload())
	h.Encode(&header.TCPFields{SrcPort: 50000, DstPort: 4321, SeqNum: seq, AckNum: ack,
		DataOffset: header.TCPMinimumSize, WindowSize: 32768, Flags: flags})
	copy(h.Payload(), data)
	sum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, stackTestLocal, stackTestDest, uint16(len(h)))
	h.SetChecksum(^checksum.Checksum(h, sum))
	return ip
}

func TestStackSourceAndTarget(t *testing.T) {
	c := &stackService{target: stackTestDest}
	ip := stackTestDatagram("local")
	local := tcpip.AddrFrom4([4]byte{169, 254, 1, 2})
	ip.SetSourceAddressWithChecksumUpdate(local)
	if !c.acceptIP(ip) {
		t.Fatal("dropped unicast link-local source for selected target")
	}
	ip.SetSourceAddressWithChecksumUpdate(stackTestLocal)
	ip.SetDestinationAddressWithChecksumUpdate(local)
	if c.acceptIP(ip) {
		t.Fatal("accepted non-target destination")
	}
}

func TestStackScopeAndUDPRefusal(t *testing.T) {
	for _, exit := range []Exit{HTTPProxy, SOCKS5} {
		t.Run(string(exit), func(t *testing.T) {
			d := stackNewDevice()
			s := d.start(t, exit)
			wrong := stackTestDatagram("wrong")
			wrong.SetDestinationAddressWithChecksumUpdate(tcpip.AddrFrom4([4]byte{192, 0, 2, 11}))
			d.in <- wrong
			d.in <- []byte{0x45}
			badIP := stackTestDatagram("bad")
			badIP.SetTTL(1) // stale checksum
			d.in <- badIP
			badUDP := stackTestDatagram("bad")
			header.UDP(badUDP.Payload()).SetLength(header.UDPMinimumSize)
			d.in <- badUDP
			d.in <- stackTestDatagram("valid")
			// The next synchronous injection follows all preceding handlers.
			// Use a distinct port as the barrier so an early refusal cannot pass.
			last := stackTestDatagram("last")
			header.UDP(last.Payload()).SetDestinationPort(5678)
			d.in <- last
			deadline := time.After(3 * time.Second)
			for {
				v := s.Snapshot()
				if n := len(v.Records); n > 0 && v.Records[n-1].Target == stackTestTarget+":5678" {
					if n != 2 || v.Active != 0 || d.dials.Load() != 0 ||
						v.Records[0].Target != stackTestTarget+":1234" ||
						v.Records[0].Error != ErrUDPBlocked || v.Records[1].Error != ErrUDPBlocked {
						t.Fatal("unexpected admission or UDP refusal count")
					}
					break
				}
				select {
				case <-deadline:
					t.Fatal("missing UDP refusal")
				case <-time.After(time.Millisecond):
				}
			}
		})
	}
}

func TestStackDeviceFailure(t *testing.T) {
	for _, op := range []string{"read", "write", "read-during-write"} {
		t.Run(op, func(t *testing.T) {
			d := stackNewDevice()
			switch op {
			case "read-during-write":
				d.writing = make(chan struct{})
				d.in <- stackTestSegment(1, 0, header.TCPFlagSyn, "")
			case "write":
				d.writeErr = io.ErrShortWrite
				d.in <- stackTestSegment(1, 0, header.TCPFlagSyn, "")
			case "read":
				d.in <- nil
			}
			s := d.start(t, Direct)
			if d.writing != nil {
				select {
				case <-d.writing:
					d.in <- nil
				case <-time.After(3 * time.Second):
					t.Fatal("device write did not start")
				}
			}
			select {
			case <-s.Done():
				if s.Stop() != ErrService || s.Snapshot().Active != 0 {
					t.Fatal("lost device failure or outstanding worker")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("device failure did not release opposite pump")
			}
		})
	}
}

func TestStackCancelHandshakeAndCloseBeforeServe(t *testing.T) {
	d := stackNewDevice()
	s := d.start(t, Direct)
	d.in <- stackTestSegment(1, 0, header.TCPFlagSyn, "")
	synack := header.TCP(d.packet(t, header.TCPProtocolNumber))
	if !synack.Flags().Contains(header.TCPFlagSyn|header.TCPFlagAck) || s.Snapshot().Active != 1 {
		t.Fatal("expected a pending handshake")
	}
	if s.Stop() != nil || s.Snapshot().Active != 0 || d.dials.Load() != 0 {
		t.Fatal("pending handshake survived cancellation or dialed")
	}
	d = stackNewDevice()
	svc, err := openStack(t.Context(), &Session{cfg: s.Config()}, d)
	if err != nil {
		t.Fatal(err)
	}
	if svc.Close() != nil || svc.Serve(t.Context()) != context.Canceled {
		t.Fatal("closed stack accepted Serve")
	}
	select {
	case <-d.closed:
		t.Fatal("stack took ownership of device")
	default:
		d.Close()
	}
}

func stackTestIPTo(proto tcpip.TransportProtocolNumber, src, dst tcpip.Address, n int) header.IPv4 {
	ip := make(header.IPv4, header.IPv4MinimumSize+n)
	ip.Encode(&header.IPv4Fields{
		TotalLength: uint16(len(ip)), TTL: 64, Protocol: uint8(proto),
		SrcAddr: src, DstAddr: dst,
	})
	ip.SetChecksum(^ip.CalculateChecksum())
	return ip
}

func stackTestSynTo(dst tcpip.Address, srcPort, dstPort uint16) header.IPv4 {
	ip := stackTestIPTo(header.TCPProtocolNumber, stackTestLocal, dst, header.TCPMinimumSize)
	h := header.TCP(ip.Payload())
	h.Encode(&header.TCPFields{
		SrcPort: srcPort, DstPort: dstPort, SeqNum: 1,
		DataOffset: header.TCPMinimumSize, WindowSize: 32768, Flags: header.TCPFlagSyn,
	})
	sum := header.PseudoHeaderChecksum(header.TCPProtocolNumber, stackTestLocal, dst, uint16(len(h)))
	h.SetChecksum(^checksum.Checksum(h, sum))
	return ip
}

func stackTestUDPTo(dst tcpip.Address, srcPort, dstPort uint16, data string) header.IPv4 {
	ip := stackTestIPTo(header.UDPProtocolNumber, stackTestLocal, dst, header.UDPMinimumSize+len(data))
	h := header.UDP(ip.Payload())
	h.Encode(&header.UDPFields{SrcPort: srcPort, DstPort: dstPort, Length: uint16(len(h))})
	copy(h.Payload(), data)
	return ip
}

func TestStackAllPublicIPv4MultiTarget(t *testing.T) {
	d := stackNewDevice()
	cfg := Config{Mode: ModeTUN, Scope: ScopeAllPublicIPv4, Exit: Direct}
	b := backends{stack: installed.stack, device: func(context.Context, Config) (Device, error) { return d, nil }}
	s, err := b.start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.Stop() == ErrStopTimeout {
			t.Error("stack teardown stalled")
		}
	})

	dstA := tcpip.AddrFrom4([4]byte{192, 0, 2, 10})
	dstB := tcpip.AddrFrom4([4]byte{198, 51, 100, 20})
	lan := tcpip.AddrFrom4([4]byte{192, 168, 1, 1})

	// LAN target must be silently dropped; both public targets must receive SYN-ACK.
	d.in <- stackTestSynTo(lan, 50001, 80)
	d.in <- stackTestSynTo(dstA, 50002, 443)
	d.in <- stackTestSynTo(dstB, 50003, 8443)

	seen := map[tcpip.Address]bool{}
	for range 2 {
		select {
		case raw := <-d.out:
			ip := header.IPv4(raw)
			if !ip.IsValid(len(raw)) || ip.DestinationAddress() != stackTestLocal || ip.TransportProtocol() != header.TCPProtocolNumber {
				t.Fatalf("invalid SYN-ACK reply: src=%v dst=%v", ip.SourceAddress(), ip.DestinationAddress())
			}
			tcpHdr := header.TCP(ip.Payload())
			if !tcpHdr.Flags().Contains(header.TCPFlagSyn | header.TCPFlagAck) {
				t.Fatalf("expected SYN-ACK, got flags=%v", tcpHdr.Flags())
			}
			seen[ip.SourceAddress()] = true
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for multi-target SYN-ACK")
		}
	}
	if !seen[dstA] || !seen[dstB] || seen[lan] {
		t.Fatalf("unexpected SYN-ACK sources: %+v", seen)
	}

	snap := s.Snapshot()
	if snap.Active != 2 || len(snap.ActiveFlows) != 2 {
		t.Fatalf("expected 2 live multi-target flows, got active=%d activeFlows=%d", snap.Active, len(snap.ActiveFlows))
	}
	if snap.Diagnostics.Scope != string(ScopeAllPublicIPv4) {
		t.Fatalf("diagnostics scope = %q, want %q", snap.Diagnostics.Scope, ScopeAllPublicIPv4)
	}
	if s.Stop() != nil || s.Snapshot().Active != 0 {
		t.Fatal("clean stop failed for all-public-IPv4 stack")
	}
}

func TestStackAllPublicIPv4ProxyExcludesUpstreamAndBlocksUDP(t *testing.T) {
	d := stackNewDevice()
	cfg := Config{Mode: ModeTUN, Scope: ScopeAllPublicIPv4, Exit: HTTPProxy, Upstream: "203.0.113.5:3128"}
	b := backends{stack: installed.stack, device: func(context.Context, Config) (Device, error) { return d, nil }}
	s, err := b.start(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s.Stop() == ErrStopTimeout {
			t.Error("stack teardown stalled")
		}
	})

	// Upstream IPv4 and private LAN must be ignored by stack acceptIP;
	// public non-upstream UDP must be blocked and logged with ErrUDPBlocked.
	d.in <- stackTestUDPTo(tcpip.AddrFrom4([4]byte{203, 0, 113, 5}), 51000, 3128, "up")
	d.in <- stackTestUDPTo(tcpip.AddrFrom4([4]byte{10, 0, 0, 1}), 51001, 53, "lan")
	d.in <- stackTestUDPTo(tcpip.AddrFrom4([4]byte{198, 51, 100, 30}), 51002, 443, "quic")

	deadline := time.After(3 * time.Second)
	for {
		snap := s.Snapshot()
		if len(snap.Records) > 0 {
			if len(snap.Records) != 1 || snap.Records[0].Target != "198.51.100.30:443" || snap.Records[0].Error != ErrUDPBlocked {
				t.Fatalf("unexpected records: %+v", snap.Records)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("missing ErrUDPBlocked record in all-public proxy mode")
		case <-time.After(5 * time.Millisecond):
		}
	}
}
