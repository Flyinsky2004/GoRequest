package capture

import (
	"context"
	"errors"
	"math"
	"net"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip/checksum"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

const (
	stackUDPIdle = 30 * time.Second
	stackUDPMax  = math.MaxUint16 - header.IPv4MinimumSize - header.UDPMinimumSize
)

var errStackIdle = errors.New("UDP idle")

type stackUDP struct {
	ctx                    context.Context
	cancel                 context.CancelCauseFunc
	queue                  chan []byte
	onBytes                func(up, down int64)
	inspectUp, inspectDown func([]byte)
}

// Handle complete, reassembled datagrams directly. A packet-count limit
// bounds even empty datagrams, and no borrowed PacketBuffer escapes.
func (c *stackService) handleUDP(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
	h := header.UDP(pkt.TransportHeader().Slice())
	n := pkt.Data().Size()
	if c.ctx.Err() != nil || id.RemotePort == 0 || len(h) != header.UDPMinimumSize ||
		n > stackUDPMax || int(h.Length()) != n+len(h) {
		return true
	}
	valid, sum := header.UDPValid(h, pkt.Data().Checksum, uint16(n), ipv4.ProtocolNumber,
		id.RemoteAddress, id.LocalAddress, false)
	if !valid || !sum {
		return true
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	u := c.streams[id]
	if u == nil {
		f, err := c.session.Begin(UDP, stackAddress(id))
		if err != nil {
			// K records ErrUDPBlocked for either proxy. No dial or fallback.
			return true
		}
		f.bindTuple(stackClientAddress(id))
		ctx, cancel := context.WithCancelCause(c.ctx)
		u = &stackUDP{ctx: ctx, cancel: cancel, queue: make(chan []byte, 8), onBytes: f.AddBytes,
			inspectUp: f.observeUDP(DirUp), inspectDown: f.observeUDP(DirDown)}
		c.streams[id] = u
		c.workers.Go(func() { c.forwardUDP(id, u, f) })
	}
	select {
	case u.queue <- pkt.Data().AsRange().ToSlice():
	default:
		u.cancel(ErrTransfer)
	}
	return true
}

func (c *stackService) forwardUDP(id stack.TransportEndpointID, u *stackUDP, f *Flow) {
	var up, down int64
	var err error
	defer func() {
		u.cancel(context.Canceled)
		c.mu.Lock()
		delete(c.streams, id)
		c.mu.Unlock()
		f.Finish(up, down, 0, err)
	}()

	route, fail := c.net.FindRoute(stackNIC, id.LocalAddress, id.RemoteAddress, ipv4.ProtocolNumber, false)
	if fail != nil {
		err = ErrTransfer
		return
	}
	defer route.Release()
	if u.ctx.Err() != nil {
		err = context.Cause(u.ctx)
		return
	}
	remote, err := f.DialContext(u.ctx)
	if err != nil {
		if u.ctx.Err() != nil {
			err = context.Cause(u.ctx)
		}
		return
	}
	up, down, err = u.relay(remote, func(b []byte) error { return stackReplyUDP(route, id, b) })
}

func (u *stackUDP) relay(remote net.Conn, reply func([]byte) error) (up, down int64, err error) {
	closeConn := sync.OnceFunc(func() { remote.Close() })
	stop := context.AfterFunc(u.ctx, closeConn)
	defer stop()
	idle := time.AfterFunc(stackUDPIdle, func() { u.cancel(errStackIdle) })
	defer idle.Stop()

	done := make(chan struct{})
	go func() {
		defer close(done)
		b := make([]byte, stackUDPMax+1)
		for u.ctx.Err() == nil {
			n, err := remote.Read(b)
			if err != nil || n < 0 || n > stackUDPMax || u.ctx.Err() != nil {
				u.cancel(ErrTransfer)
				return
			}
			if u.inspectDown != nil {
				u.inspectDown(b[:n])
			}
			if reply(b[:n]) != nil {
				u.cancel(ErrTransfer)
				return
			}
			down += int64(n)
			if u.onBytes != nil && n > 0 {
				u.onBytes(0, int64(n))
			}
			idle.Reset(stackUDPIdle)
		}
	}()
	for u.ctx.Err() == nil {
		select {
		case b := <-u.queue:
			if u.ctx.Err() != nil {
				break
			}
			if u.inspectUp != nil {
				u.inspectUp(b)
			}
			n, writeErr := remote.Write(b)
			if writeErr != nil || n != len(b) {
				// Never send a short write's remainder as another datagram.
				u.cancel(ErrTransfer)
				break
			}
			up += int64(n)
			if u.onBytes != nil && n > 0 {
				u.onBytes(int64(n), 0)
			}
			idle.Reset(stackUDPIdle)
		case <-u.ctx.Done():
		}
	}
	closeConn()
	<-done
	if err = context.Cause(u.ctx); err == errStackIdle {
		err = nil
	}
	return
}

// Use the same netstack route and link as TCP. IPv4 owns fragmentation
// for replies larger than the device MTU.
func stackReplyUDP(route *stack.Route, id stack.TransportEndpointID, b []byte) error {
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{
		ReserveHeaderBytes: int(route.MaxHeaderLength()) + header.UDPMinimumSize,
		Payload:            buffer.MakeWithData(b),
	})
	defer pkt.DecRef()
	pkt.TransportProtocolNumber = udp.ProtocolNumber
	h := header.UDP(pkt.TransportHeader().Push(header.UDPMinimumSize))
	length := uint16(pkt.Size())
	h.Encode(&header.UDPFields{SrcPort: id.LocalPort, DstPort: id.RemotePort, Length: length})
	sum := ^h.CalculateChecksum(checksum.Combine(route.PseudoHeaderChecksum(udp.ProtocolNumber, length), pkt.Data().Checksum()))
	if sum == 0 {
		sum = math.MaxUint16
	}
	h.SetChecksum(sum)
	if route.WritePacket(stack.NetworkHeaderParams{Protocol: udp.ProtocolNumber, TTL: route.DefaultTTL()}, pkt) != nil {
		return ErrTransfer
	}
	return nil
}
