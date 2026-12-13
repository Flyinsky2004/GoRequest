package capture

import (
	"net/netip"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// The stack terminates connections on the target's behalf. LocalPort is
// therefore the destination, RemotePort the originating application's port.
func stackAddress(id stack.TransportEndpointID) string {
	return netip.AddrPortFrom(netip.AddrFrom4(id.LocalAddress.As4()), id.LocalPort).String()
}

func stackClientAddress(id stack.TransportEndpointID) string {
	return netip.AddrPortFrom(netip.AddrFrom4(id.RemoteAddress.As4()), id.RemotePort).String()
}

func (c *stackService) installTCP() {
	forward := tcp.NewForwarder(c.net, 64<<10, MaxFlows, c.forwardTCP)
	c.net.SetTransportProtocolHandler(tcp.ProtocolNumber, func(id stack.TransportEndpointID, pkt *stack.PacketBuffer) bool {
		h := header.TCP(pkt.TransportHeader().Slice())
		if c.ctx.Err() != nil || id.RemotePort == 0 || len(h) < header.TCPMinimumSize {
			return true
		}
		if !h.Flags().Contains(header.TCPFlagSyn) || h.Flags().Intersects(header.TCPFlagAck|header.TCPFlagFin|header.TCPFlagRst) {
			return false // let TCP handle segments with no matching endpoint
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.pending[id] != nil {
			return true
		}
		// Reserve before HandlePacket can launch its goroutine. No duplicate
		// tuple or in-flight overflow can reach the forwarder's silent drops:
		// each request stays in pending and owns a K slot through Complete.
		f, err := c.session.Begin(TCP, stackAddress(id))
		if err != nil {
			return false
		}
		f.bindTuple(stackClientAddress(id))
		// Include lingering endpoints (e.g. TIME_WAIT) in a separate cap.
		if len(c.net.RegisteredEndpoints())+len(c.pending) >= 2*MaxFlows {
			f.Finish(0, 0, 0, ErrTransfer)
			return false
		}
		c.pending[id] = f
		c.workers.Add(1)
		if !forward.HandlePacket(id, pkt) {
			delete(c.pending, id)
			f.Finish(0, 0, 0, ErrTransfer)
			c.workers.Done()
		}
		return true
	})
}

func (c *stackService) forwardTCP(req *tcp.ForwarderRequest) {
	defer c.workers.Done()
	id := req.ID()
	var q waiter.Queue
	var ep tcpip.Endpoint
	if c.ctx.Err() == nil {
		ep, _ = req.CreateEndpoint(&q)
	}
	req.Complete(ep == nil && c.ctx.Err() == nil)
	c.mu.Lock()
	f := c.pending[id]
	delete(c.pending, id)
	c.mu.Unlock()

	var up, down int64
	err := c.ctx.Err()
	defer func() { f.Finish(up, down, 0, err) }()
	if ep == nil {
		if err == nil {
			err = ErrTransfer
		}
		return
	}
	if err != nil {
		ep.Close()
		return
	}
	remote, err := f.DialContext(c.ctx)
	if err != nil {
		ep.Close()
		return
	}
	// Relay owns both ends, including CloseWrite on EOF and cancellation.
	up, down, err = relayObserved(c.ctx, gonet.NewTCPConn(&q, ep), remote, nil, f.AddBytes,
		f.observeTCP(DirUp, ""), f.observeTCP(DirDown, ""))
}
