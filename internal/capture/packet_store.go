package capture

import (
	"bufio"
	"bytes"
	"container/list"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Session.mu protects the store together with activeFlows and recordLog.
// Each circular list node belongs to one group, so the per-flow limit can
// unlink an interior packet in O(1) without leaving holes in the global ring.
type packetStore struct {
	ring   list.List
	seq    uint64
	bytes  int
	flows  map[uint64]*packetGroup
	tuples map[packetTuple]*packetGroup
	http   map[uint64]*HTTPExchange
}

type packetTuple struct {
	proto          Protocol
	client, server string
}

type packetGroup struct {
	id        uint64
	tuple     packetTuple
	nodes     []*list.Element
	app       AppProto
	summary   string
	ended     bool
	forgotten bool
}

type storedPacket struct {
	record PacketRecord
	group  *packetGroup
}

func (ps *packetStore) group(id uint64) *packetGroup {
	if ps.flows == nil {
		ps.flows = make(map[uint64]*packetGroup)
	}
	if ps.flows[id] == nil {
		ps.flows[id] = &packetGroup{id: id}
	}
	return ps.flows[id]
}

func (ps *packetStore) unlink(node *list.Element) {
	p := ps.ring.Remove(node).(*storedPacket)
	ps.bytes -= len(p.record.Raw)
	g := p.group
	// Both eviction policies always remove the oldest packet of its group.
	g.nodes[0] = nil
	g.nodes = g.nodes[1:]
	if len(g.nodes) == 0 && g.id == 0 && ps.tuples[g.tuple] == g {
		delete(ps.tuples, g.tuple)
	}
	if len(g.nodes) == 0 && g.forgotten {
		delete(ps.flows, g.id)
	}
}

func (ps *packetStore) add(g *packetGroup, p PacketRecord) {
	p.TotalLen = max(p.TotalLen, len(p.Raw))
	p.CapturedLen = min(len(p.Raw), MaxPacketCaptureBytes)
	p.Raw = bytes.Clone(p.Raw[:p.CapturedLen])
	if len(g.nodes) == MaxFlowPackets {
		ps.unlink(g.nodes[0])
	}
	for ps.ring.Len() >= MaxSessionPackets || ps.bytes+p.CapturedLen > MaxSessionPacketBytes {
		ps.unlink(ps.ring.Front())
	}
	ps.seq++
	p.Seq, p.FlowID = ps.seq, g.id
	if p.Timestamp.IsZero() {
		p.Timestamp = time.Now()
	}
	if g.app != AppUnknown {
		p.AppProto = g.app
	}
	if p.Summary == "" {
		p.Summary = g.summary
	}
	ps.bytes += p.CapturedLen
	g.nodes = append(g.nodes, ps.ring.PushBack(&storedPacket{record: p, group: g}))
}

func (ps *packetStore) setInfo(id uint64, info *SniffInfo) {
	g := ps.group(id)
	g.app, g.summary = info.Proto, info.Summary
	for _, node := range g.nodes {
		p := &node.Value.(*storedPacket).record
		p.AppProto = info.Proto
		if p.Summary == "" {
			p.Summary = info.Summary
		}
	}
}

func (ps *packetStore) forget(id uint64) {
	g := ps.flows[id]
	if g != nil {
		if ps.tuples[g.tuple] == g {
			delete(ps.tuples, g.tuple)
		}
		g.forgotten = true
		if len(g.nodes) == 0 {
			delete(ps.flows, id)
		}
	}
	delete(ps.http, id)
}

func (ps *packetStore) count(id uint64) int {
	if g := ps.flows[id]; g != nil {
		return len(g.nodes)
	}
	return 0
}

// A SYN or the first UDP datagram normally precedes Begin. Promote its
// pending group in place, keeping timestamps and the global sequence order.
func (f *Flow) bindTuple(client string) {
	s := f.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if !f.currentLocked() {
		return
	}
	ps := &s.packets
	key := packetTuple{f.record.Protocol, client, f.address}
	if ps.tuples == nil {
		ps.tuples = make(map[packetTuple]*packetGroup)
	}
	g := ps.tuples[key]
	if g == nil || g.id != 0 {
		g = ps.group(f.id)
		g.tuple = key
		ps.tuples[key] = g
	} else {
		if ps.flows == nil {
			ps.flows = make(map[uint64]*packetGroup)
		}
		ps.flows[f.id] = g
		g.id = f.id
		for _, node := range g.nodes {
			node.Value.(*storedPacket).record.FlowID = f.id
		}
	}
}

func (s *Session) captureIP(p PacketRecord) {
	key := packetTuple{p.L4Proto, p.Src, p.Dst}
	if p.Direction == DirDown {
		key.client, key.server = key.server, key.client
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ps := &s.packets
	if ps.tuples == nil {
		ps.tuples = make(map[packetTuple]*packetGroup)
	}
	g := ps.tuples[key]
	if g != nil && g.id != 0 {
		if active := s.activeFlows[g.id]; active != nil && active.generation != s.log.generation {
			return
		}
	}
	// A queued reply or final TCP ACK can arrive after Finish. A new
	// opening packet on a reused tuple starts a different pending group.
	if g == nil || (g.ended && p.Direction == DirUp && (p.L4Proto == UDP || p.TCPFlags&0x12 == 2)) {
		g = &packetGroup{tuple: key}
	}
	ps.add(g, p)
	ps.tuples[key] = g
}

func (f *Flow) currentLocked() bool {
	s := f.session
	return s.activeFlows[f.id] == f && s.log.generation == f.generation
}

func (f *Flow) publishLocked(info *SniffInfo) {
	if f.record.Sniff == nil && info != nil {
		f.record.AppProto = info.Proto
		f.record.Sniff = info
		f.session.packets.setInfo(f.id, info)
	}
}

func (s *Session) packetSnapshot(id uint64) []PacketRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Raw is immutable after insertion. Copy it outside the session lock.
	if id != 0 {
		g := s.packets.flows[id]
		if g == nil {
			return nil
		}
		out := make([]PacketRecord, len(g.nodes))
		for i, node := range g.nodes {
			out[i] = node.Value.(*storedPacket).record
		}
		return out
	}
	out := make([]PacketRecord, 0, s.packets.ring.Len())
	for n := s.packets.ring.Front(); n != nil; n = n.Next() {
		out = append(out, n.Value.(*storedPacket).record)
	}
	return out
}

func filterSessionPackets(packets []PacketRecord, f PacketFilter) []PacketRecord {
	endpoint := strings.ToLower(strings.TrimSpace(f.Endpoint))
	query := strings.ToLower(strings.TrimSpace(f.Query))
	out := packets[:0]
	for _, p := range packets {
		if f.FlowID != 0 && p.FlowID != f.FlowID || f.Direction != "" && p.Direction != f.Direction || f.AppProto != "" && p.AppProto != f.AppProto {
			continue
		}
		if endpoint != "" && !strings.Contains(strings.ToLower(p.Src), endpoint) && !strings.Contains(strings.ToLower(p.Dst), endpoint) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(strings.Join([]string{p.Src, p.Dst, string(p.L4Proto), string(p.AppProto), string(p.Direction), p.Summary}, " ")), query) && !bytes.Contains(bytes.ToLower(p.Raw), []byte(query)) {
			continue
		}
		out = append(out, p)
		if f.Limit > 0 && len(out) >= f.Limit {
			break
		}
	}
	return out
}

const sniffAttempts = 8

// Each observer is called by exactly one pump. Only publication touches
// session state. Parsing and Initial authentication run outside the lock.
func (f *Flow) observeUDP(dir PacketDirection) func([]byte) {
	var initial quicInitial
	remaining := sniffAttempts
	return func(b []byte) {
		if remaining == 0 || len(b) == 0 {
			return
		}
		remaining--
		var info *SniffInfo
		if dir == DirUp {
			info = initial.inspect(b)
		}
		if info == nil {
			info = sniffDNS(b)
		}
		if info != nil {
			s := f.session
			s.mu.Lock()
			if f.currentLocked() {
				f.publishLocked(info)
			}
			s.mu.Unlock()
			remaining = 0
		}
		if remaining == 0 {
			initial = quicInitial{}
		}
	}
}

func (f *Flow) proxyPacketLocked(dir PacketDirection, client string, raw []byte, summary string) {
	src, dst := client, f.address
	if dir == DirDown {
		src, dst = dst, src
	}
	ps := &f.session.packets
	ps.add(ps.group(f.id), PacketRecord{Direction: dir, Src: src, Dst: dst, L4Proto: TCP, Raw: raw, Summary: summary})
}

func (f *Flow) observeTCP(dir PacketDirection, client string) func([]byte) {
	tunnel := f.record.Protocol == CONNECT
	var prefix []byte
	var stream *httpCaptureStream
	attempts := 0
	done := false
	return func(b []byte) {
		if done || len(b) == 0 {
			return
		}
		if stream != nil {
			done = stream.feed(b)
			return
		}
		first := attempts == 0
		attempts++
		n := min(len(b), sniffLimit-len(prefix))
		prefix = append(prefix, b[:n]...)
		var info *SniffInfo
		if tunnel {
			if dir == DirUp && len(prefix) > 5 && prefix[0] == 22 && prefix[5] == 1 {
				info = sniffTLS(prefix)
			}
		} else {
			info = sniffPayload(TCP, dir, prefix)
		}
		s := f.session
		s.mu.Lock()
		if !f.currentLocked() {
			s.mu.Unlock()
			done = true
			prefix = nil
			return
		}
		f.publishLocked(info)
		if tunnel && first {
			f.proxyPacketLocked(dir, client, b, "")
		}
		app := f.record.AppProto
		s.mu.Unlock()

		if !tunnel && app == AppHTTP {
			stream = &httpCaptureStream{flow: f, dir: dir}
			done = stream.feed(prefix)
			if !done && n < len(b) {
				done = stream.feed(b[n:])
			}
			prefix = nil
			return
		}
		if app != AppUnknown || attempts >= sniffAttempts || len(prefix) == sniffLimit || tunnel && (dir == DirDown || prefix[0] != 22) {
			done = true
			prefix = nil
		}
	}
}

// Keep header storage independent of net/http's backing buffers. A limit
// on field count also bounds the overhead of very short header lines.
func captureHeaders(h http.Header) []HTTPHeader {
	keys := make([]string, 0, len(h))
	for name := range h {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	var fields []HTTPHeader
	left := sniffLimit
	for _, name := range keys {
		for _, v := range h[name] {
			left -= len(name) + len(v) + 4
			if left < 0 || len(fields) >= 512 {
				return fields
			}
			fields = append(fields, HTTPHeader{strings.Clone(name), strings.Clone(v)})
		}
	}
	return fields
}

func (f *Flow) captureRequest(req *http.Request, client string) {
	path := sniffShort(req.URL.RequestURI(), sniffLimit)
	host := sniffShort(req.Host, 512)
	if host == "" {
		host = f.address
	}
	method := sniffShort(req.Method, 64)
	if req.Method == "CONNECT" {
		path = sniffShort(req.RequestURI, sniffLimit)
	}
	info := httpRequestInfo(method, path, req.Proto, host)
	e := &HTTPExchange{FlowID: f.id, Scheme: "http", Method: method, Host: host, Path: path,
		URL: "http://" + host + path, Proto: req.Proto, RequestHeaders: captureHeaders(req.Header)}
	if req.Method == "CONNECT" {
		e.URL = e.Path
	}
	s := f.session
	s.mu.Lock()
	defer s.mu.Unlock()
	if !f.currentLocked() || f.record.AppProto != AppUnknown && f.record.AppProto != AppHTTP {
		return
	}
	if f.record.Sniff == nil {
		f.publishLocked(info)
	} else {
		// A previously sniffed start line can precede the complete Host.
		f.record.Sniff = info
	}
	if s.packets.http == nil {
		s.packets.http = make(map[uint64]*HTTPExchange)
	}
	s.packets.http[f.id] = e
	f.record.HasHTTP = true
	if f.record.Protocol == HTTP {
		line := method + " " + path + " " + req.Proto + "\r\nHost: " + host + "\r\n\r\n"
		f.proxyPacketLocked(DirUp, client, []byte(line), info.Summary)
	}
}

func (f *Flow) captureResponse(resp *http.Response, client string) {
	headers := captureHeaders(resp.Header)
	status := sniffShort(resp.Status, 256)
	_, reason, _ := strings.Cut(status, " ")
	s := f.session
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.packets.http[f.id]
	if e == nil || !f.currentLocked() {
		return
	}
	e.StatusCode, e.StatusText, e.ResponseHeaders = resp.StatusCode, reason, headers
	if f.record.Protocol == HTTP {
		line := resp.Proto + " " + status
		f.proxyPacketLocked(DirDown, client, []byte(line+"\r\n\r\n"), line)
	}
}

func (f *Flow) bodyObserver(dir PacketDirection) func([]byte) {
	full := false
	return func(b []byte) {
		if !full && len(b) > 0 {
			full = f.captureBody(dir, b)
		}
	}
}

func (f *Flow) captureBody(dir PacketDirection, b []byte) bool {
	s := f.session
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.packets.http[f.id]
	if e == nil || !f.currentLocked() {
		return true
	}
	body, truncated := &e.RequestBody, &e.RequestTruncated
	if dir == DirDown {
		body, truncated = &e.ResponseBody, &e.ResponseTruncated
	}
	n := min(len(b), MaxHTTPBodyCaptureBytes-len(*body))
	*body = append(*body, b[:n]...)
	*truncated = *truncated || n < len(b)
	return *truncated
}

// httpCaptureStream observes only the first message in a reassembled TCP
// direction. Parse headers from a private copy, never read ahead on the relay.
type httpCaptureStream struct {
	flow           *Flow
	dir            PacketDirection
	header         []byte
	ready, chunked bool
	remaining      int64
	chunkLine      []byte
	needCRLF       bool
}

func (c *httpCaptureStream) feed(b []byte) bool {
	for !c.ready {
		prev := len(c.header)
		c.header = append(c.header, b[:min(len(b), sniffLimit-prev)]...)
		from := max(0, prev-3)
		at := bytes.Index(c.header[from:], []byte("\r\n\r\n"))
		if at < 0 {
			return len(c.header) >= sniffLimit
		}
		end := from + at + 4
		b = b[end-prev:]
		reader := bufio.NewReader(bytes.NewReader(c.header[:end]))
		c.header = nil
		if c.dir == DirUp {
			req, err := http.ReadRequest(reader)
			if err != nil {
				return true
			}
			c.flow.captureRequest(req, "")
			c.chunked, c.remaining = len(req.TransferEncoding) > 0, req.ContentLength
		} else {
			s := c.flow.session
			s.mu.Lock()
			e := s.packets.http[c.flow.id]
			s.mu.Unlock()
			if e == nil {
				return true
			}
			resp, err := http.ReadResponse(reader, &http.Request{Method: e.Method})
			if err != nil {
				return true
			}
			if resp.StatusCode < 200 && resp.StatusCode != 101 {
				continue
			}
			c.flow.captureResponse(resp, "")
			if e.Method == "HEAD" || e.Method == "CONNECT" || resp.StatusCode == 101 {
				return true
			}
			c.chunked, c.remaining = len(resp.TransferEncoding) > 0, resp.ContentLength
		}
		c.ready = true
		if c.chunked {
			c.remaining = 0
		}
	}
	if c.chunked {
		return c.chunks(b)
	}
	if c.remaining >= 0 {
		b = b[:min(int64(len(b)), c.remaining)]
		c.remaining -= int64(len(b))
	}
	return c.flow.captureBody(c.dir, b) || c.remaining == 0
}

// Strip chunk framing incrementally. A split size line is the only
// additional buffer needed, including when a chunk is larger than our cap.
func (c *httpCaptureStream) chunks(b []byte) bool {
	for len(b) > 0 {
		if c.remaining > 0 {
			n := min(int64(len(b)), c.remaining)
			if c.flow.captureBody(c.dir, b[:n]) {
				return true
			}
			b = b[n:]
			c.remaining -= n
			if c.remaining == 0 {
				c.needCRLF = true
			}
			continue
		}
		c.chunkLine = append(c.chunkLine, b[0])
		b = b[1:]
		if len(c.chunkLine) > 4096 {
			return true
		}
		if !bytes.HasSuffix(c.chunkLine, []byte("\r\n")) {
			continue
		}
		line := c.chunkLine[:len(c.chunkLine)-2]
		c.chunkLine = c.chunkLine[:0]
		if c.needCRLF {
			if len(line) != 0 {
				return true
			}
			c.needCRLF = false
			continue
		}
		size, _, _ := bytes.Cut(line, []byte(";"))
		n, err := strconv.ParseUint(string(size), 16, 63)
		if err != nil || n == 0 {
			return true
		}
		c.remaining = int64(n)
	}
	return false
}
