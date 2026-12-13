package capture

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/http/httptrace"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var proxyBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32<<10)
		return &buf
	},
}

func (p *proxyService) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !p.enterHandler() {
		proxyWriteError(w, r.Method, http.StatusServiceUnavailable, "capture proxy unavailable\n", true)
		return
	}
	defer p.leaveHandler()

	reqCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopCancel := context.AfterFunc(p.ctx, cancel)
	defer stopCancel()

	if r.Method == http.MethodConnect {
		p.handleConnect(reqCtx, w, r)
		return
	}
	p.handleHTTP(reqCtx, w, r)
}

func (p *proxyService) handleConnect(reqCtx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 1 {
		proxyWriteError(w, r.Method, http.StatusHTTPVersionNotSupported, "unsupported http version\n", true)
		return
	}

	target, ok := proxyConnectTarget(r)
	if !ok {
		_, _ = p.session.Begin(CONNECT, "")
		proxyWriteError(w, r.Method, http.StatusBadRequest, "invalid capture target\n", true)
		return
	}

	f, err := p.session.Begin(CONNECT, target)
	if err != nil {
		status, msg, _ := proxyErrorResponse(err)
		proxyWriteError(w, r.Method, status, msg, true)
		return
	}

	var (
		upBytes   int64
		downBytes int64
		finishErr error
	)
	defer func() {
		// Tunnel records keep StatusCode 0 to distinguish tunnel establishment
		// from plain HTTP business responses.
		f.Finish(upBytes, downBytes, 0, finishErr)
	}()

	dialCtx := reqCtx
	var dialCancel context.CancelFunc
	if p.dialTimeout > 0 {
		dialCtx, dialCancel = context.WithTimeout(reqCtx, p.dialTimeout)
	}
	remote, err := f.DialContext(dialCtx)
	if dialCancel != nil {
		dialCancel()
	}
	if err != nil {
		finishErr = err
		status, msg, _ := proxyErrorResponse(err)
		proxyWriteError(w, r.Method, status, msg, true)
		return
	}

	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = remote.Close()
		finishErr = ErrTransfer
		proxyWriteError(w, r.Method, http.StatusBadGateway, "capture transfer failed\n", true)
		return
	}

	if p.connectFlushTimeout > 0 {
		_ = client.SetWriteDeadline(time.Now().Add(p.connectFlushTimeout))
	}
	if _, err := io.WriteString(rw.Writer, proxyConnectStatusLine(r.ProtoMajor, r.ProtoMinor)); err != nil {
		_ = client.Close()
		_ = remote.Close()
		finishErr = transferError(err, ErrTransfer)
		return
	}
	if err := rw.Writer.Flush(); err != nil {
		_ = client.Close()
		_ = remote.Close()
		finishErr = transferError(err, ErrTransfer)
		return
	}
	if p.connectFlushTimeout > 0 {
		_ = client.SetWriteDeadline(time.Time{})
	}

	// After Hijack, EOF on the HTTP reader can cancel r.Context() even
	// when the client only half-closed its write side. Let Relay drain the
	// reply, while keeping shutdown tied to the owning proxy.
	upBytes, downBytes, finishErr = relayObserved(p.ctx, client, remote, rw.Reader, f.AddBytes,
		f.observeTCP(DirUp, r.RemoteAddr), f.observeTCP(DirDown, r.RemoteAddr))
}

func (p *proxyService) handleHTTP(reqCtx context.Context, w http.ResponseWriter, r *http.Request) {
	if r.ProtoMajor != 1 {
		proxyWriteError(w, r.Method, http.StatusHTTPVersionNotSupported, "unsupported http version\n", true)
		return
	}

	target, ok := proxyHTTPTarget(r)
	if !ok {
		// Record an invalid-target refusal without forwarding raw URL input.
		_, _ = p.session.Begin(HTTP, "")
		proxyWriteError(w, r.Method, http.StatusBadRequest, "invalid capture target\n", r.ContentLength != 0)
		return
	}

	f, err := p.session.Begin(HTTP, target)
	if err != nil {
		status, msg, closeConn := proxyErrorResponse(err)
		proxyWriteError(w, r.Method, status, msg, closeConn)
		return
	}

	var (
		upBytes   atomic.Int64
		downBytes int64
		status    int
		finishErr error
	)
	defer func() {
		f.Finish(upBytes.Load(), downBytes, status, finishErr)
	}()

	if proxyHasUpgrade(r.Header) {
		finishErr = ErrTransfer
		proxyWriteError(w, r.Method, http.StatusNotImplemented, "unsupported upgrade\n", true)
		return
	}

	rtCtx, rtCancel := context.WithCancel(reqCtx)
	defer rtCancel()

	var (
		headerMu       sync.Mutex
		headersDone    bool
		headerTimedOut bool
		headerTimer    *time.Timer
	)
	armHeaderTimer := func() {
		if p.responseHeaderTimeout <= 0 {
			return
		}
		headerMu.Lock()
		defer headerMu.Unlock()
		if headersDone || headerTimer != nil {
			return
		}
		headerTimer = time.AfterFunc(p.responseHeaderTimeout, func() {
			headerMu.Lock()
			if !headersDone {
				headerTimedOut = true
				rtCancel()
			}
			headerMu.Unlock()
		})
	}
	stopHeaderTimer := func() bool {
		headerMu.Lock()
		headersDone = true
		timedOut := headerTimedOut
		t := headerTimer
		headerMu.Unlock()
		if t != nil {
			t.Stop()
		}
		return timedOut
	}
	defer stopHeaderTimer()

	outURL := *r.URL
	outURL.Scheme = "http"
	outURL.User = nil
	outURL.Opaque = ""
	outURL.Fragment = ""
	outURL.RawFragment = ""

	out := &http.Request{
		Method:           r.Method,
		URL:              &outURL,
		Proto:            "HTTP/1.1",
		ProtoMajor:       1,
		ProtoMinor:       1,
		Header:           proxyCloneHeader(r.Header),
		Host:             outURL.Host,
		ContentLength:    r.ContentLength,
		TransferEncoding: slices.Clone(r.TransferEncoding),
		Trailer:          proxyCloneHeader(r.Trailer),
	}
	proxyStripHopByHop(out.Header)
	proxyStripHopByHop(out.Trailer)
	f.captureRequest(out, r.RemoteAddr)

	// Advertise TE: trailers only when requested by the client.
	if proxyHeaderHasToken(r.Header, "Te", "trailers") {
		out.Header.Set("Te", "trailers")
	}
	// Do not let http.Transport inject a default Go-http-client User-Agent.
	if _, hasUA := out.Header["User-Agent"]; !hasUA {
		out.Header.Set("User-Agent", "")
	}

	if r.Body != nil && r.Body != http.NoBody && (r.ContentLength != 0 || len(r.TransferEncoding) > 0) {
		body := &proxyCountReadCloser{
			rc:       r.Body,
			count:    &upBytes,
			expected: r.ContentLength,
			onEOF:    armHeaderTimer,
			onData:   f.bodyObserver(DirUp),
		}
		out.Body = body
		defer body.Close()
	} else {
		out.Body = nil
		if out.ContentLength < 0 {
			out.ContentLength = 0
		}
		armHeaderTimer()
	}

	var (
		traceMu       sync.Mutex
		roundTripDone bool
	)
	if r.ProtoAtLeast(1, 1) {
		trace := &httptrace.ClientTrace{
			Got1xxResponse: func(code int, header textproto.MIMEHeader) error {
				if code == http.StatusContinue || code == http.StatusSwitchingProtocols {
					return nil
				}
				traceMu.Lock()
				defer traceMu.Unlock()
				if roundTripDone {
					return nil
				}
				h := proxyCloneHeader(http.Header(header))
				proxyStripHopByHop(h)
				dst := w.Header()
				proxyCopyHeader(dst, h)
				w.WriteHeader(code)
				clear(dst)
				return nil
			},
		}
		out = out.WithContext(httptrace.WithClientTrace(rtCtx, trace))
	} else {
		out = out.WithContext(rtCtx)
	}

	resp, err := f.RoundTrip(out)
	traceMu.Lock()
	roundTripDone = true
	traceMu.Unlock()
	timedOut := stopHeaderTimer()
	if err != nil || timedOut {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if timedOut {
			err = context.DeadlineExceeded
		} else if rtCtx.Err() != nil && !errors.Is(err, ErrDial) && !errors.Is(err, context.DeadlineExceeded) {
			err = rtCtx.Err()
		}
		finishErr = err
		respStatus, msg, closeConn := proxyErrorResponse(err)
		proxyWriteError(w, r.Method, respStatus, msg, closeConn)
		return
	}

	if resp.StatusCode == http.StatusSwitchingProtocols {
		_ = resp.Body.Close()
		finishErr = ErrTransfer
		proxyWriteError(w, r.Method, http.StatusBadGateway, "capture transfer failed\n", true)
		return
	}

	status = resp.StatusCode
	proxyStripHopByHop(resp.Header)
	proxyStripHopByHop(resp.Trailer)
	f.captureResponse(resp, r.RemoteAddr)

	dstHeader := w.Header()
	proxyCopyHeader(dstHeader, resp.Header)
	if _, hasCT := resp.Header["Content-Type"]; !hasCT {
		// Prevent net/http from sniffing and synthesizing a Content-Type header.
		dstHeader["Content-Type"] = nil
	}

	var announced map[string]struct{}
	if len(resp.Trailer) > 0 {
		announced = make(map[string]struct{}, len(resp.Trailer))
		keys := make([]string, 0, len(resp.Trailer))
		for k := range resp.Trailer {
			announced[k] = struct{}{}
			keys = append(keys, k)
		}
		slices.Sort(keys)
		dstHeader.Add("Trailer", strings.Join(keys, ", "))
	}

	w.WriteHeader(resp.StatusCode)

	flushEach := proxyShouldFlushImmediately(resp)
	src := &relayProgressReader{r: resp.Body, inspect: f.bodyObserver(DirDown)}
	n, copyErr := proxyCopyResponse(rtCtx, w, src, flushEach, p.writeDeadline)
	downBytes = n
	closeBodyErr := resp.Body.Close()

	if copyErr != nil {
		if rtCtx.Err() != nil {
			copyErr = rtCtx.Err()
		}
		finishErr = copyErr
		if r.Context().Value(http.ServerContextKey) != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}
	if closeBodyErr != nil {
		if rtCtx.Err() != nil {
			closeBodyErr = rtCtx.Err()
		}
		finishErr = closeBodyErr
		if r.Context().Value(http.ServerContextKey) != nil {
			panic(http.ErrAbortHandler)
		}
		return
	}

	proxyStripHopByHop(resp.Trailer)
	if len(resp.Trailer) > 0 {
		_ = http.NewResponseController(w).Flush()
		for k, vv := range resp.Trailer {
			if len(vv) == 0 {
				continue
			}
			if _, ok := announced[k]; ok {
				dstHeader[k] = slices.Clone(vv)
				continue
			}
			for _, v := range vv {
				dstHeader.Add(http.TrailerPrefix+k, v)
			}
		}
	}
}

func proxyHTTPTarget(r *http.Request) (string, bool) {
	if r == nil || r.URL == nil || !r.URL.IsAbs() || !strings.EqualFold(r.URL.Scheme, "http") ||
		r.URL.Host == "" || r.URL.User != nil || r.URL.Opaque != "" {
		return "", false
	}
	hostport := r.URL.Host
	if !proxyHasPort(hostport) {
		hostport += ":80"
	}
	if _, _, ok := endpoint(hostport); !ok {
		return "", false
	}
	return hostport, true
}

func proxyConnectTarget(r *http.Request) (string, bool) {
	if r == nil || r.URL == nil {
		return "", false
	}
	if r.ContentLength > 0 || len(r.TransferEncoding) > 0 {
		return "", false
	}
	if r.URL.Scheme != "" || r.URL.User != nil || r.URL.Opaque != "" ||
		r.URL.Path != "" || r.URL.RawQuery != "" || r.URL.Fragment != "" {
		return "", false
	}
	target := r.RequestURI
	if target == "" {
		target = r.URL.Host
		if target == "" {
			target = r.Host
		}
	}
	if _, _, ok := endpoint(target); !ok {
		return "", false
	}
	if r.URL.Host != "" && r.URL.Host != target {
		return "", false
	}
	if r.Host != "" && !strings.EqualFold(r.Host, target) {
		return "", false
	}
	return target, true
}

func proxyHasPort(hostport string) bool {
	colon := strings.LastIndexByte(hostport, ':')
	if colon < 0 {
		return false
	}
	if strings.HasPrefix(hostport, "[") {
		bracket := strings.LastIndexByte(hostport, ']')
		return bracket >= 0 && colon > bracket
	}
	return true
}

func proxyHasUpgrade(h http.Header) bool {
	for k, vv := range h {
		if strings.EqualFold(k, "Upgrade") {
			for _, v := range vv {
				if textproto.TrimString(v) != "" {
					return true
				}
			}
		}
		if strings.EqualFold(k, "Connection") {
			for _, v := range vv {
				for token := range strings.SplitSeq(v, ",") {
					if strings.EqualFold(textproto.TrimString(token), "upgrade") {
						return true
					}
				}
			}
		}
	}
	return false
}

func proxyHeaderHasToken(h http.Header, key, want string) bool {
	for k, vv := range h {
		if !strings.EqualFold(k, key) {
			continue
		}
		for _, v := range vv {
			for token := range strings.SplitSeq(v, ",") {
				if strings.EqualFold(textproto.TrimString(token), want) {
					return true
				}
			}
		}
	}
	return false
}

func proxyIsHopByHopHeader(name string) bool {
	switch {
	case strings.EqualFold(name, "Connection"),
		strings.EqualFold(name, "Proxy-Connection"),
		strings.EqualFold(name, "Keep-Alive"),
		strings.EqualFold(name, "Proxy-Authenticate"),
		strings.EqualFold(name, "Proxy-Authorization"),
		strings.EqualFold(name, "TE"),
		strings.EqualFold(name, "Trailer"),
		strings.EqualFold(name, "Transfer-Encoding"),
		strings.EqualFold(name, "Upgrade"):
		return true
	default:
		return false
	}
}

func proxyStripHopByHop(h http.Header) {
	if len(h) == 0 {
		return
	}
	var nominated []string
	for k, vv := range h {
		if !strings.EqualFold(k, "Connection") {
			continue
		}
		for _, v := range vv {
			for token := range strings.SplitSeq(v, ",") {
				if name := textproto.TrimString(token); name != "" {
					nominated = append(nominated, name)
				}
			}
		}
	}
	for k := range h {
		if proxyIsHopByHopHeader(k) {
			delete(h, k)
			continue
		}
		for _, name := range nominated {
			if strings.EqualFold(k, name) {
				delete(h, k)
				break
			}
		}
	}
}

func proxyCloneHeader(src http.Header) http.Header {
	dst := make(http.Header, len(src))
	for k, vv := range src {
		dst[k] = slices.Clone(vv)
	}
	return dst
}

func proxyCopyHeader(dst, src http.Header) {
	for k, vv := range src {
		dst[k] = append(dst[k], vv...)
	}
}

func proxyShouldFlushImmediately(resp *http.Response) bool {
	if resp.ContentLength == -1 {
		return true
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		if base, _, err := mime.ParseMediaType(ct); err == nil && base == "text/event-stream" {
			return true
		}
	}
	return false
}

func proxyCopyResponse(ctx context.Context, w http.ResponseWriter, src io.Reader, flushEach bool, writeDeadline time.Duration) (int64, error) {
	bufPtr := proxyBufPool.Get().(*[]byte)
	defer proxyBufPool.Put(bufPtr)
	buf := *bufPtr

	rc := http.NewResponseController(w)
	canDeadline := writeDeadline > 0
	if canDeadline {
		defer func() {
			_ = rc.SetWriteDeadline(time.Time{})
		}()
	}

	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		nr, readErr := src.Read(buf)
		if nr > 0 {
			if canDeadline {
				if err := rc.SetWriteDeadline(time.Now().Add(writeDeadline)); errors.Is(err, http.ErrNotSupported) {
					canDeadline = false
				}
			}
			nw, writeErr := w.Write(buf[:nr])
			if nw > 0 {
				total += int64(nw)
			}
			if writeErr != nil {
				return total, writeErr
			}
			if nw != nr {
				return total, io.ErrShortWrite
			}
			if flushEach {
				if err := rc.Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
					return total, err
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}

func proxyConnectStatusLine(protoMajor, protoMinor int) string {
	if protoMajor == 1 && protoMinor == 0 {
		return "HTTP/1.0 200 Connection Established\r\n\r\n"
	}
	return "HTTP/1.1 200 Connection Established\r\n\r\n"
}

func proxyErrorResponse(err error) (status int, msg string, closeConn bool) {
	switch {
	case errors.Is(err, ErrTarget):
		return http.StatusBadRequest, "invalid capture target\n", false
	case errors.Is(err, ErrLoop):
		return http.StatusForbidden, "capture loop blocked\n", false
	case errors.Is(err, ErrBusy):
		return http.StatusServiceUnavailable, "capture flow limit reached\n", false
	case errors.Is(err, ErrDial):
		return http.StatusBadGateway, "capture connection failed\n", false
	case errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout, "capture gateway timeout\n", false
	case errors.Is(err, context.Canceled):
		return http.StatusServiceUnavailable, "capture proxy unavailable\n", true
	default:
		return http.StatusBadGateway, "capture transfer failed\n", false
	}
}

func proxyWriteError(w http.ResponseWriter, method string, status int, msg string, closeConn bool) {
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	if closeConn {
		h.Set("Connection", "close")
	}
	if method == http.MethodHead {
		h.Set("Content-Length", "0")
		w.WriteHeader(status)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(msg)))
	w.WriteHeader(status)
	_, _ = io.WriteString(w, msg)
}

type proxyCountReadCloser struct {
	rc        io.ReadCloser
	count     *atomic.Int64
	expected  int64
	onEOF     func()
	onData    func([]byte)
	eofOnce   sync.Once
	closeOnce sync.Once
	closeErr  error
}

func (c *proxyCountReadCloser) Read(p []byte) (int, error) {
	n, err := c.rc.Read(p)
	var total int64
	if n > 0 {
		total = c.count.Add(int64(n))
		if c.onData != nil && n <= len(p) {
			c.onData(p[:n])
		}
	}
	if c.onEOF != nil && (err == io.EOF || (c.expected > 0 && total >= c.expected)) {
		c.eofOnce.Do(c.onEOF)
	}
	return n, err
}

func (c *proxyCountReadCloser) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.rc.Close()
	})
	return c.closeErr
}
