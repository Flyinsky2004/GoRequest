package capture

import (
	"context"
	"io"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
)

// Only the memory device translates the synthetic target to a loopback
// socket. An unexpected transport, address or port is never dialed.
func stackLoopbackDial(network, target string, local net.Addr) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, gotNetwork, gotTarget string) (net.Conn, error) {
		if gotNetwork != network || gotTarget != target {
			return nil, ErrTarget
		}
		var d net.Dialer
		return d.DialContext(ctx, network, local.String())
	}
}

func TestStackLoopbackUDP(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal("loopback UDP unavailable")
	}
	defer server.Close()
	server.SetDeadline(time.Now().Add(5 * time.Second))
	d := stackNewDevice()
	d.dial = stackLoopbackDial("udp4", stackTestTarget+":1234", server.LocalAddr())
	s := d.start(t, Direct)

	var buf [64]byte
	var up, down int64
	for _, msg := range []string{"one", "", "longer"} {
		d.in <- stackTestDatagram(msg)
		n, peer, err := server.ReadFromUDP(buf[:])
		if err != nil || string(buf[:n]) != msg {
			t.Fatal("upload changed datagram boundary")
		}
		up += int64(n)
		answer := "reply-" + msg
		if n, err := server.WriteToUDP([]byte(answer), peer); err != nil || n != len(answer) {
			t.Fatal("loopback reply failed")
		}
		h := header.UDP(d.packet(t, header.UDPProtocolNumber))
		if h.SourcePort() != 1234 || h.DestinationPort() != 50000 || int(h.Length()) != len(h) ||
			string(h.Payload()) != answer || !h.IsChecksumValid(stackTestDest, stackTestLocal, checksum.Checksum(h.Payload(), 0)) {
			t.Fatal("invalid UDP reply")
		}
		down += int64(len(answer))
	}
	if s.Stop() != nil {
		t.Fatal("UDP cancellation failed")
	}
	v := s.Snapshot()
	if v.Active != 0 || d.dials.Load() != 1 || len(v.Records) != 1 ||
		v.Records[0].UpBytes != up || v.Records[0].DownBytes != down || v.Records[0].Protocol != UDP {
		t.Fatal("UDP accounting or tuple reuse failed")
	}
}

func TestStackLoopbackTCPHalfClose(t *testing.T) {
	server, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal("loopback TCP unavailable")
	}
	defer server.Close()
	server.SetDeadline(time.Now().Add(5 * time.Second))
	d := stackNewDevice()
	d.dial = stackLoopbackDial("tcp4", stackTestTarget+":4321", server.Addr())
	s := d.start(t, Direct)
	d.in <- stackTestSegment(1, 0, header.TCPFlagSyn, "")
	first := header.TCP(d.packet(t, header.TCPProtocolNumber))
	if !first.Flags().Contains(header.TCPFlagSyn|header.TCPFlagAck) || first.AckNumber() != 2 ||
		first.SourcePort() != 4321 || first.DestinationPort() != 50000 {
		t.Fatal("invalid SYN-ACK")
	}
	ack := first.SequenceNumber() + 1
	d.in <- stackTestSegment(2, ack, header.TCPFlagAck, "")
	conn, err := server.AcceptTCP()
	if err != nil {
		t.Fatal("missing TCP dial")
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	const request, reply = "upload", "download"
	d.in <- stackTestSegment(2, ack, header.TCPFlagAck|header.TCPFlagFin, request)
	data, err := io.ReadAll(io.LimitReader(conn, 64))
	if err != nil || string(data) != request {
		t.Fatal("upstream missing data or half-close")
	}
	if n, err := io.WriteString(conn, reply); err != nil || n != len(reply) || conn.CloseWrite() != nil {
		t.Fatal("reply after EOF failed")
	}
	var received string
	for {
		h := header.TCP(d.packet(t, header.TCPProtocolNumber))
		if h.Flags().Contains(header.TCPFlagRst) || h.SequenceNumber() != ack {
			t.Fatal("unexpected reset or sequence")
		}
		received += string(h.Payload())
		ack += uint32(len(h.Payload()))
		fin := h.Flags().Contains(header.TCPFlagFin)
		if fin {
			ack++
		}
		if fin || len(h.Payload()) != 0 {
			d.in <- stackTestSegment(3+uint32(len(request)), ack, header.TCPFlagAck, "")
		}
		if fin {
			break
		}
	}
	if received != reply || s.Stop() != nil {
		t.Fatal("incomplete return stream or shutdown")
	}
	v := s.Snapshot()
	if v.Active != 0 || d.dials.Load() != 1 || len(v.Records) != 1 || v.Records[0].Protocol != TCP ||
		v.Records[0].UpBytes != int64(len(request)) || v.Records[0].DownBytes != int64(len(reply)) {
		t.Fatal("TCP accounting failed")
	}
}

func TestStackFlowBudgetAndDialCancellation(t *testing.T) {
	d := stackNewDevice()
	entered := make(chan struct{}, 1)
	d.dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s := d.start(t, Direct)
	d.in <- stackTestDatagram("first")
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("missing UDP dial")
	}
	var reserved []*Flow
	for range MaxFlows - 1 {
		f, err := s.Begin(TCP, stackTestTarget+":80")
		if err != nil {
			t.Fatal("could not reserve remaining slots")
		}
		reserved = append(reserved, f)
		t.Cleanup(func() { f.Finish(0, 0, 0, nil) })
	}
	other := stackTestDatagram("other")
	header.UDP(other.Payload()).SetSourcePort(50001)
	d.in <- other
	deadline := time.After(3 * time.Second)
	for {
		v := s.Snapshot()
		if len(v.Records) > 0 {
			if v.Records[0].Error != ErrBusy || d.dials.Load() != 1 {
				t.Fatal("flow budget exceeded")
			}
			break
		}
		select {
		case <-deadline:
			t.Fatal("missing busy record")
		case <-time.After(time.Millisecond):
		}
	}
	for _, f := range reserved {
		f.Finish(0, 0, 0, nil)
	}
	if s.Stop() != nil || s.Snapshot().Active != 0 {
		t.Fatal("blocked UDP dial survived cancellation")
	}
}

type stackShortConn struct{ net.Conn }

func (c stackShortConn) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestStackUDPIdleAndShortWrite(t *testing.T) {
	for _, short := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			local, peer := net.Pipe()
			defer peer.Close()
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(context.Canceled)
			u := stackUDP{ctx: ctx, cancel: cancel, queue: make(chan []byte, 1)}
			if short {
				local = stackShortConn{local}
				u.queue <- []byte("short")
			}
			start := time.Now()
			up, down, err := u.relay(local, func([]byte) error { return ErrTransfer })
			if up != 0 || down != 0 {
				t.Fatal("counted a partial datagram")
			}
			if short {
				if err != ErrTransfer {
					t.Fatal("missed short write")
				}
			} else if err != nil || time.Since(start) != stackUDPIdle {
				t.Fatal("unexpected idle expiration")
			}
		})
	}
}
