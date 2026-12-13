package capture

import (
	"context"
	"errors"
	"io"
	"math"
	"net/netip"
	"sync"
	"time"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	"gorequest/internal/tunroute"
)

func init() { registerStack(openStack) }

const stackNIC tcpip.NICID = 1

// channel may report (0, nil) when full. Propagate that loss to the
// network layer, whose single-packet queue discipline only checks err.
type stackLink struct{ *channel.Endpoint }

func (l stackLink) WritePackets(pkts stack.PacketBufferList) (int, tcpip.Error) {
	n, err := l.Endpoint.WritePackets(pkts)
	if n < pkts.Len() && err == nil {
		err = &tcpip.ErrNoBufferSpace{}
	}
	return n, err
}

type stackService struct {
	session     *Session
	device      Device
	allPublic   bool
	target      tcpip.Address
	hasUpstream bool
	upstream    tcpip.Address
	mtu         int
	link        stackLink
	net         *stack.Stack

	ctx     context.Context
	cancel  context.CancelCauseFunc
	owner   sync.Once
	workers sync.WaitGroup

	mu      sync.Mutex
	pending map[stack.TransportEndpointID]*Flow
	streams map[stack.TransportEndpointID]*stackUDP
}

func openStack(ctx context.Context, s *Session, dev Device) (Service, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	mtu := dev.MTU()
	if mtu < header.IPv4MinimumMTU || mtu > math.MaxUint16 {
		return nil, ErrStackUnavailable
	}
	cfg := s.Config()
	if cfg.Mode != ModeTUN || cfg.Validate() != nil {
		return nil, ErrTarget
	}
	allPublic := cfg.EffectiveScope() == ScopeAllPublicIPv4
	var target tcpip.Address
	if !allPublic {
		target = tcpip.AddrFrom4(netip.MustParseAddr(cfg.TargetIPv4).As4())
	}
	var hasUpstream bool
	var upstream tcpip.Address
	if up, ok := cfg.UpstreamIPv4(); ok {
		hasUpstream = true
		upstream = tcpip.AddrFrom4(up)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	c := &stackService{
		session: s, device: dev, allPublic: allPublic, target: target,
		hasUpstream: hasUpstream, upstream: upstream, mtu: mtu, ctx: ctx, cancel: cancel,
		link: stackLink{channel.New(128, uint32(mtu), "")},
		net: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
		}),
		pending: make(map[stack.TransportEndpointID]*Flow),
		streams: make(map[stack.TransportEndpointID]*stackUDP),
	}
	c.installTCP()
	c.net.SetTransportProtocolHandler(udp.ProtocolNumber, c.handleUDP)
	send := tcpip.TCPSendBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: 64 << 10, Max: 256 << 10}
	recv := tcpip.TCPReceiveBufferSizeRangeOption{Min: tcp.MinBufferSize, Default: 64 << 10, Max: 256 << 10}
	if c.net.SetTransportProtocolOption(tcp.ProtocolNumber, &send) != nil ||
		c.net.SetTransportProtocolOption(tcp.ProtocolNumber, &recv) != nil ||
		c.net.CreateNIC(stackNIC, c.link) != nil {
		c.Close()
		return nil, ErrStackUnavailable
	}
	if allPublic {
		// Promiscuous + spoofing lets this private stack terminate TCP/UDP for
		// any in-scope public IPv4 destination without binding every address.
		if c.net.SetPromiscuousMode(stackNIC, true) != nil ||
			c.net.SetSpoofing(stackNIC, true) != nil {
			c.Close()
			return nil, ErrStackUnavailable
		}
	} else {
		// Only the selected /32 is local to this private stack. Its return
		// route goes to the in-memory channel, never to a system interface.
		addr := tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: target.WithPrefix()}
		if c.net.AddProtocolAddress(stackNIC, addr, stack.AddressProperties{}) != nil {
			c.Close()
			return nil, ErrStackUnavailable
		}
	}
	c.net.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: stackNIC}})
	if err := ctx.Err(); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *stackService) Close() error {
	c.cancel(context.Canceled)
	// If Serve never started, there is nobody else to destroy the stack.
	// Otherwise do not wait here: K still needs to interrupt device I/O.
	c.owner.Do(c.destroy)
	return nil
}

func (c *stackService) destroy() {
	c.link.Close()
	c.net.Destroy()
}

func (c *stackService) Serve(ctx context.Context) error {
	started := false
	c.owner.Do(func() { started = true })
	if !started {
		return context.Canceled
	}
	defer c.destroy()
	stop := context.AfterFunc(ctx, func() { c.cancel(ctx.Err()) })
	defer stop()
	if err := ctx.Err(); err != nil {
		c.cancel(err)
	}
	if c.ctx.Err() != nil {
		return context.Cause(c.ctx)
	}

	// Only K can close Device. If one call fails while the other blocks,
	// Serve must return the failure BEFORE K can wake that call. Put both
	// pumps in K's join set (waited after Device.Close and before Done).
	in := make(chan *stack.PacketBuffer)
	var pumps sync.WaitGroup
	pumps.Add(2)
	c.session.workers.Go(func() {
		defer pumps.Done()
		c.readDevice(in)
	})
	c.session.workers.Go(func() {
		defer pumps.Done()
		c.writeDevice()
	})
	for c.ctx.Err() == nil {
		select {
		case pkt := <-in:
			if c.ctx.Err() == nil {
				c.link.InjectInbound(ipv4.ProtocolNumber, pkt)
			}
			pkt.DecRef()
		case <-c.ctx.Done():
		}
	}
	// Transport admission is synchronous with InjectInbound. No new
	// workers can be added after the injection loop exits.
	c.joinFlows()
	if c.session.ctx.Err() != nil {
		// Normal stop: K is already closing the device. Join here as well.
		pumps.Wait()
	}
	return context.Cause(c.ctx)
}

func (c *stackService) joinFlows() {
	done := make(chan struct{})
	go func() {
		c.workers.Wait()
		close(done)
	}()
	// CreateEndpoint blocks in a passive handshake without a context.
	// A request already dispatched may register just after a snapshot.
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		for _, ep := range c.net.RegisteredEndpoints() {
			ep.Abort()
		}
		select {
		case <-done:
			return
		case <-tick.C:
		}
	}
}

func (c *stackService) readDevice(in chan<- *stack.PacketBuffer) {
	b := make([]byte, c.mtu)
	fragments := make(stackFragments)
	for c.ctx.Err() == nil {
		n, err := c.device.ReadPacket(b)
		if err != nil || n <= 0 || n > len(b) {
			if c.ctx.Err() == nil && c.session != nil && (c.session.ctx == nil || c.session.ctx.Err() == nil) {
				detail := "stack_read_err"
				switch {
				case err == nil && n <= 0:
					detail = "stack_read_short"
				case err == nil && n > len(b):
					detail = "stack_read_oversize"
				case errors.Is(err, io.EOF):
					detail = "stack_read_eof"
				case errors.Is(err, io.ErrShortBuffer):
					detail = "stack_read_short_buffer"
				case errors.Is(err, ErrDeviceUnavailable):
					detail = "stack_read_device_unavailable"
				}
				c.session.recordPrimary(StageStackRead, ErrService, detail)
			}
			c.cancel(ErrService)
			return
		}
		if !c.acceptIP(b[:n]) {
			continue
		}
		if p, ok := fragments.parse(b[:n], DirUp); ok {
			c.session.captureIP(p)
		}
		// MakeWithData copies out of the reusable device buffer.
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b[:n])})
		select {
		case in <- pkt:
		case <-c.ctx.Done():
			pkt.DecRef()
			return
		}
	}
}

func (c *stackService) inScopeAddr(addr tcpip.Address) bool {
	if addr.Len() != 4 {
		return false
	}
	if !c.allPublic {
		return addr == c.target
	}
	if c.hasUpstream && addr == c.upstream {
		return false
	}
	return tunroute.IsPublicUnicastIPv4Bytes(addr.As4())
}

func (c *stackService) acceptIP(b []byte) bool {
	ip := header.IPv4(b)
	if !ip.IsValid(len(b)) || int(ip.TotalLength()) != len(b) {
		return false
	}
	dst := ip.DestinationAddress()
	if !ip.IsChecksumValid() ||
		!c.inScopeAddr(dst) || ip.TTL() == 0 ||
		ip.Flags() & ^uint8(header.IPv4FlagDontFragment|header.IPv4FlagMoreFragments) != 0 {
		return false
	}
	src := netip.AddrFrom4(ip.SourceAddress().As4())
	if (!src.IsGlobalUnicast() && !src.IsLinkLocalUnicast()) || src.As4()[0] == 0 || src.As4()[0] >= 240 || ip.SourceAddress() == dst {
		return false
	}
	if ip.More() || ip.FragmentOffset() != 0 {
		// Bound reassembly before handing fragments to IPv4's capped cache.
		size := len(b) - int(ip.HeaderLength())
		if ip.Flags()&header.IPv4FlagDontFragment != 0 || size == 0 || ip.HeaderLength() != header.IPv4MinimumSize ||
			(ip.More() && size%8 != 0) || int(ip.FragmentOffset())+size > math.MaxUint16-header.IPv4MinimumSize {
			return false
		}
	}
	return ip.TransportProtocol() == tcp.ProtocolNumber || ip.TransportProtocol() == udp.ProtocolNumber
}

func (c *stackService) writeDevice() {
	fragments := make(stackFragments)
	for c.ctx.Err() == nil {
		pkt := c.link.ReadContext(c.ctx)
		if pkt == nil {
			if c.ctx.Err() == nil && c.session != nil && (c.session.ctx == nil || c.session.ctx.Err() == nil) {
				c.session.recordPrimary(StageStackLink, ErrService, "stack_link_closed")
			}
			c.cancel(ErrService)
			return
		}
		view := pkt.ToView()
		pkt.DecRef()
		b := view.AsSlice()
		// Device.WritePacket must report short writes as an error. A
		// partial packet cannot be retried as a separate IP datagram.
		var detail string
		switch {
		case len(b) > c.mtu:
			detail = "stack_write_mtu"
		case !header.IPv4(b).IsValid(len(b)) || int(header.IPv4(b).TotalLength()) != len(b):
			detail = "stack_write_invalid_ipv4"
		case !c.inScopeAddr(header.IPv4(b).SourceAddress()):
			detail = "stack_write_scope"
		}
		if detail == "" && c.ctx.Err() == nil {
			if werr := c.device.WritePacket(b); werr != nil {
				switch {
				case errors.Is(werr, ErrTarget):
					detail = "stack_write_target"
				case errors.Is(werr, io.ErrShortWrite):
					detail = "stack_write_short"
				case errors.Is(werr, ErrDeviceUnavailable):
					detail = "stack_write_device_unavailable"
				default:
					detail = "stack_write_err"
				}
			} else if p, ok := fragments.parse(b, DirDown); ok {
				c.session.captureIP(p)
			}
		}
		view.Release()
		if detail != "" {
			if c.ctx.Err() == nil && c.session != nil && (c.session.ctx == nil || c.session.ctx.Err() == nil) {
				c.session.recordPrimary(StageStackWrite, ErrService, detail)
			}
			c.cancel(ErrService)
			return
		}
	}
}

// Each device pump owns one small cache. Never interpret a continuation
// fragment as a transport header. Retain only addresses, not payloads.
type stackFragmentKey struct {
	src, dst tcpip.Address
	id       uint16
	proto    Protocol
}
type stackFragmentPorts struct {
	src, dst string
	at       time.Time
}
type stackFragments map[stackFragmentKey]stackFragmentPorts

func (fragments stackFragments) parse(b []byte, dir PacketDirection) (PacketRecord, bool) {
	ip := header.IPv4(b)
	if !ip.IsValid(len(b)) || int(ip.TotalLength()) != len(b) {
		return PacketRecord{}, false
	}
	p := PacketRecord{Raw: b, Direction: dir, PayloadOffset: int(ip.HeaderLength()), Timestamp: time.Now()}
	switch ip.TransportProtocol() {
	case tcp.ProtocolNumber:
		p.L4Proto = TCP
	case udp.ProtocolNumber:
		p.L4Proto = UDP
	default:
		return PacketRecord{}, false
	}
	key := stackFragmentKey{ip.SourceAddress(), ip.DestinationAddress(), ip.ID(), p.L4Proto}
	if ip.FragmentOffset() != 0 {
		ports, ok := fragments[key]
		if !ok || p.Timestamp.Sub(ports.at) > 30*time.Second {
			return PacketRecord{}, false
		}
		p.Src, p.Dst = ports.src, ports.dst
		if !ip.More() {
			delete(fragments, key)
		}
		return p, true
	}
	data := ip.Payload()
	var src, dst uint16
	if p.L4Proto == TCP {
		h := header.TCP(data)
		if len(h) < header.TCPMinimumSize || h.DataOffset() < header.TCPMinimumSize || int(h.DataOffset()) > len(h) {
			return PacketRecord{}, false
		}
		src, dst = h.SourcePort(), h.DestinationPort()
		p.TCPFlags, p.TCPSeq, p.TCPAck, p.TCPWindow = uint8(h.Flags()), h.SequenceNumber(), h.AckNumber(), h.WindowSize()
		p.PayloadOffset += int(h.DataOffset())
	} else {
		h := header.UDP(data)
		if len(h) < header.UDPMinimumSize || int(h.Length()) < len(h) || !ip.More() && int(h.Length()) != len(h) {
			return PacketRecord{}, false
		}
		src, dst = h.SourcePort(), h.DestinationPort()
		p.PayloadOffset += header.UDPMinimumSize
	}
	p.Src = netip.AddrPortFrom(netip.AddrFrom4(key.src.As4()), src).String()
	p.Dst = netip.AddrPortFrom(netip.AddrFrom4(key.dst.As4()), dst).String()
	if ip.More() && fragments != nil {
		if len(fragments) >= MaxFlows {
			clear(fragments)
		}
		fragments[key] = stackFragmentPorts{p.Src, p.Dst, p.Timestamp}
	}
	return p, true
}
