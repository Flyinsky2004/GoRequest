package capture

import (
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"time"
)

// Passive observation bounds. The table holds at most 2*MaxFlows entries
// (live flows plus short-lived tombstones), so memory stays bounded even when
// a host keeps opening and closing connections.
const (
	passiveSweepInterval = 2 * time.Second
	passiveTCPIdle       = 120 * time.Second
	passiveUDPIdle       = 30 * time.Second
	passiveTombstone     = 8 * time.Second
	passiveMaxEntries    = 2 * MaxFlows
)

// passiveKey identifies one captured connection: protocol plus the local and
// remote endpoints. Direction is derived from which endpoint is local, so both
// directions of a connection resolve to the same key.
type passiveKey struct {
	proto         Protocol
	local, remote netip.AddrPort
}

type passiveFlow struct {
	flow    *Flow
	proto   Protocol
	up      int64
	down    int64
	last    time.Time
	ended   bool
	endedAt time.Time

	// sawNonSyn records that the flow is past its opening SYN. A later
	// unacknowledged SYN on the same tuple is a reconnect, not a retransmit.
	sawNonSyn      bool
	finUp, finDown bool

	upObs, downObs func([]byte)
}

// passiveRunner turns borrowed Ethernet frames into Session flows and packet
// records. emit runs on the source's single goroutine during Serve; the sweep
// goroutine and Close share mu, and Session.mu is only ever taken after mu.
type passiveRunner struct {
	session   *Session
	local     map[netip.Addr]struct{}
	target    netip.Addr
	hasTarget bool

	mu          sync.Mutex
	closed      bool
	active      int
	flows       map[passiveKey]*passiveFlow
	sweepStop   chan struct{}
	sweepDone   chan struct{}
	sweepClosed bool
}

func newPassiveRunner(s *Session, local []netip.Addr, target netip.Addr, hasTarget bool) *passiveRunner {
	set := make(map[netip.Addr]struct{}, len(local))
	for _, addr := range local {
		set[addr.Unmap()] = struct{}{}
	}
	return &passiveRunner{
		session:   s,
		local:     set,
		target:    target.Unmap(),
		hasTarget: hasTarget,
		flows:     make(map[passiveKey]*passiveFlow),
	}
}

// passiveStale reports whether Session.Clear advanced the log generation
// after this entry was created. A cleared flow can no longer publish packets
// or records; the runner retires it on the next observed frame.
func (e *passiveFlow) passiveStale() bool {
	if e == nil || e.flow == nil {
		return false
	}
	s := e.flow.session
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.log.generation != e.flow.generation
}

// passiveFrameIP returns the IPv4 bytes of one Ethernet frame after strict
// length checks. The offline decoder deliberately tolerates truncated or
// inconsistent lengths for best-effort imports; live passive capture must not
// create records from such frames.
func passiveFrameIP(frame []byte) ([]byte, bool) {
	if len(frame) < pcapEthernetHdrLen {
		return nil, false
	}
	etherType := binary.BigEndian.Uint16(frame[12:14])
	offset := pcapEthernetHdrLen
	if etherType == 0x8100 {
		if len(frame) < offset+pcapVLANHdrLen {
			return nil, false
		}
		etherType = binary.BigEndian.Uint16(frame[16:18])
		offset += pcapVLANHdrLen
	}
	if etherType != 0x0800 {
		return nil, false
	}
	ip := frame[offset:]
	if len(ip) < pcapIPv4MinHeaderLen || ip[0]>>4 != 4 {
		return nil, false
	}
	ihl := int(ip[0]&0x0f) * 4
	if ihl < pcapIPv4MinHeaderLen || ihl > len(ip) {
		return nil, false
	}
	total := int(binary.BigEndian.Uint16(ip[2:4]))
	if total < ihl || total > len(ip) {
		return nil, false
	}
	ip = ip[:total]
	switch ip[9] {
	case 6:
		if total < ihl+pcapTCPMinHeaderLen {
			return nil, false
		}
	case 17:
		if total < ihl+pcapUDPMinHeaderLen {
			return nil, false
		}
		udpLen := int(binary.BigEndian.Uint16(ip[ihl+4 : ihl+6]))
		if udpLen < pcapUDPMinHeaderLen || udpLen != total-ihl {
			return nil, false
		}
	default:
		return nil, false
	}
	return ip, true
}

// handleFrame is the emit callback. It drops malformed frames, fragments,
// non-IPv4 TCP/UDP packets, packets without a local endpoint and packets
// outside the optional target filter before touching Session state. Every
// retained record is deep-copied inside the packet store.
func (r *passiveRunner) handleFrame(frame []byte, ts time.Time) {
	if r == nil || r.session == nil || len(frame) == 0 {
		return
	}
	// Live passive capture is stricter than offline import: a frame whose
	// IPv4 total length is short, truncated or inconsistent with its UDP
	// length must never become a session record.
	if _, ok := passiveFrameIP(frame); !ok {
		return
	}
	pkt, _, ok := pcapDecodePacket(pcapLinkTypeEthernet, frame, ts)
	if !ok || (pkt.L4Proto != TCP && pkt.L4Proto != UDP) || len(pkt.Raw) == 0 {
		return
	}
	src, err := netip.ParseAddrPort(pkt.Src)
	if err != nil {
		return
	}
	dst, err := netip.ParseAddrPort(pkt.Dst)
	if err != nil {
		return
	}
	srcIP, dstIP := src.Addr().Unmap(), dst.Addr().Unmap()
	if !srcIP.Is4() || !dstIP.Is4() {
		return
	}
	_, srcLocal := r.local[srcIP]
	_, dstLocal := r.local[dstIP]
	var (
		dir           PacketDirection
		local, remote netip.AddrPort
	)
	switch {
	case srcLocal && !dstLocal:
		dir, local, remote = DirUp, src, dst
	case dstLocal && !srcLocal:
		dir, local, remote = DirDown, dst, src
	default:
		// No local endpoint, or both ends local: not an observed peer link.
		return
	}
	remoteIP := remote.Addr().Unmap()
	if !passivePeerIPv4(remoteIP) {
		return
	}
	if r.hasTarget && remoteIP != r.target {
		return
	}
	if pkt.Timestamp.IsZero() {
		pkt.Timestamp = time.Now()
	}
	pkt.Direction = dir
	key := passiveKey{proto: pkt.L4Proto, local: local, remote: remote}
	now := time.Now()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	syn := pkt.L4Proto == TCP && pkt.TCPFlags&0x02 != 0 && pkt.TCPFlags&0x10 == 0
	entry := r.flows[key]
	if entry != nil && entry.passiveStale() {
		// Clear advanced the session log generation: the old flow can no
		// longer publish packets or records. Retire it (Finish forgets its
		// stale tuple reservation) and start a fresh group from this frame,
		// so a long connection does not stay invisible after Clear.
		r.finishLocked(entry, nil)
		entry = nil
	}
	if entry != nil && entry.ended {
		// Trailing packets of a finished TCP connection stay in its packet
		// group without opening a phantom flow. A new SYN or any UDP packet
		// starts a fresh flow.
		if !syn && pkt.L4Proto == TCP {
			r.session.captureIP(pkt)
			return
		}
		entry = r.beginLocked(key)
		if entry == nil {
			return
		}
	} else if entry != nil && syn && entry.sawNonSyn {
		r.finishLocked(entry, nil)
		entry = r.beginLocked(key)
		if entry == nil {
			return
		}
	} else if entry == nil {
		entry = r.beginLocked(key)
		if entry == nil {
			return
		}
	}
	r.recordLocked(entry, pkt, now)
	if pkt.L4Proto == TCP {
		if !syn {
			entry.sawNonSyn = true
		}
		if pkt.TCPFlags&0x04 != 0 { // RST closes immediately.
			r.finishLocked(entry, nil)
			return
		}
		if pkt.TCPFlags&0x01 != 0 { // FIN: close once both directions saw it.
			if dir == DirUp {
				entry.finUp = true
			} else {
				entry.finDown = true
			}
			if entry.finUp && entry.finDown {
				r.finishLocked(entry, nil)
			}
		}
		return
	}
	entry.sawNonSyn = true
}

// passivePeerIPv4 mirrors the Config target rule: any unicast IPv4 host,
// including private LAN peers and the gateway.
func passivePeerIPv4(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() {
		return false
	}
	return ip.As4()[0] != 0 && ip.As4()[0] < 240
}

func (r *passiveRunner) beginLocked(key passiveKey) *passiveFlow {
	// Stop before Session.Begin at the flow limit: a busy host must not turn
	// every packet of an unassociated tuple into a rejected record.
	if r.active >= MaxFlows {
		return nil
	}
	r.evictLocked()
	if len(r.flows) >= passiveMaxEntries {
		return nil
	}
	f, err := r.session.Begin(key.proto, key.remote.String())
	if err != nil || f == nil {
		return nil
	}
	f.bindTuple(key.local.String())
	entry := &passiveFlow{flow: f, proto: key.proto, last: time.Now()}
	if key.proto == TCP {
		entry.upObs = f.observeTCP(DirUp, key.local.String())
		entry.downObs = f.observeTCP(DirDown, key.local.String())
	} else {
		entry.upObs = f.observeUDP(DirUp)
		entry.downObs = f.observeUDP(DirDown)
	}
	r.flows[key] = entry
	r.active++
	return entry
}

// recordLocked stores the packet, advances the byte counters and reuses the
// existing bounded sniffers. Feed them only payload bytes; they never rewrite
// or fabricate traffic.
func (r *passiveRunner) recordLocked(entry *passiveFlow, pkt PacketRecord, now time.Time) {
	if entry == nil || entry.flow == nil {
		return
	}
	r.session.captureIP(pkt)
	n := len(pkt.Raw) - pkt.PayloadOffset
	if n < 0 {
		n = 0
	}
	count := int64(n)
	if pkt.Direction == DirUp {
		entry.up += count
		entry.flow.AddBytes(count, 0)
	} else {
		entry.down += count
		entry.flow.AddBytes(0, count)
	}
	if n > 0 {
		obs := entry.upObs
		if pkt.Direction == DirDown {
			obs = entry.downObs
		}
		if obs != nil {
			obs(pkt.Raw[pkt.PayloadOffset:])
		}
	}
	entry.last = now
}

func (r *passiveRunner) finishLocked(entry *passiveFlow, err error) {
	if entry == nil || entry.ended {
		return
	}
	entry.ended = true
	entry.endedAt = time.Now()
	if r.active > 0 {
		r.active--
	}
	if entry.flow != nil {
		entry.flow.Finish(entry.up, entry.down, 0, err)
	}
}

// evictLocked bounds the table by dropping the oldest tombstone first. Live
// flows are additionally capped by Session.Begin (MaxFlows).
func (r *passiveRunner) evictLocked() {
	for len(r.flows) >= passiveMaxEntries {
		var (
			oldestKey passiveKey
			oldest    *passiveFlow
		)
		for key, entry := range r.flows {
			if entry == nil || !entry.ended {
				continue
			}
			if oldest == nil || entry.endedAt.Before(oldest.endedAt) {
				oldestKey, oldest = key, entry
			}
		}
		if oldest == nil {
			return
		}
		delete(r.flows, oldestKey)
	}
}

func (r *passiveRunner) expire(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	for key, entry := range r.flows {
		if entry == nil {
			delete(r.flows, key)
			continue
		}
		if entry.ended {
			if now.Sub(entry.endedAt) > passiveTombstone {
				delete(r.flows, key)
			}
			continue
		}
		idle := passiveTCPIdle
		if entry.proto == UDP {
			idle = passiveUDPIdle
		}
		if now.Sub(entry.last) > idle {
			r.finishLocked(entry, nil)
		}
	}
}

func (r *passiveRunner) startSweep(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sweepStop != nil {
		return
	}
	r.sweepStop = make(chan struct{})
	r.sweepDone = make(chan struct{})
	go r.sweep(ctx, r.sweepStop, r.sweepDone)
}

func (r *passiveRunner) sweep(ctx context.Context, stop <-chan struct{}, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(passiveSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			r.expire(now)
		}
	}
}

func (r *passiveRunner) stopSweep() {
	r.mu.Lock()
	stop := r.sweepStop
	if stop != nil && !r.sweepClosed {
		r.sweepClosed = true
		close(stop)
	}
	done := r.sweepDone
	r.mu.Unlock()
	if done != nil {
		<-done
	}
}

// close stops accepting frames and finishes every live flow so Session's
// worker wait can complete. Idempotent and safe before Serve.
func (r *passiveRunner) close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.closed = true
	for _, entry := range r.flows {
		if entry != nil && !entry.ended {
			r.finishLocked(entry, nil)
		}
	}
	r.flows = nil
	r.active = 0
}
