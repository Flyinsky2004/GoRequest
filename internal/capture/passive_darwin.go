//go:build darwin

package capture

import (
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// The fixed fields end at bh_hdrlen (offset 16, width 2). XNU omits
	// struct tail padding and aligns the network header, so Ethernet uses
	// bh_hdrlen=18 even though sizeof(struct bpf_hdr) is 20.
	macBPFRecordHeader   = 18
	macBPFEthernetHeader = 14
	macBPFPollTimeoutMS  = 250
	macBPFMaxZeroReads   = 8
)

// openPassiveSource opens a read-only BPF tap bound to the physical interface
// with the given Go interface index. The returned Service is bound and ready;
// Serve delivers complete Ethernet frames captured in both directions. emit is
// called synchronously from the single Serve goroutine only while Serve runs,
// and the frame memory is valid only until the callback returns.
func openPassiveSource(ctx context.Context, index int, emit func([]byte, time.Time)) (Service, error) {
	if ctx == nil || emit == nil || index <= 0 || index > macBPFMaxIndex {
		return nil, ErrComponent
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fd, _, err := macAuthorizeSpec(ctx, macAuthSpec{passive: true, passiveIndex: uint32(index)}, nil)
	if err != nil {
		if fd >= 0 {
			unix.Close(fd)
		}
		return nil, passiveOpenError(err)
	}
	if err := ctx.Err(); err != nil {
		unix.Close(fd)
		return nil, err
	}
	buflen, err := unix.IoctlGetInt(fd, unix.BIOCGBLEN)
	if err != nil || buflen < macBPFMinBuffer || buflen > macBPFMaxBuffer {
		unix.Close(fd)
		return nil, ErrDeviceUnavailable
	}
	return newPassiveService(fd, buflen, emit), nil
}

// passiveOpenError maps helper results onto the shared capture errors. A
// missing or stale interface is reported as an unavailable device; context
// errors pass through unchanged.
func passiveOpenError(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, ErrPermission), errors.Is(err, ErrComponent), errors.Is(err, ErrCleanup),
		errors.Is(err, ErrDeviceUnavailable):
		return err
	default:
		return ErrDeviceUnavailable
	}
}

type passiveService struct {
	fd     int // immutable; closed at most once through fdOnce
	bufLen int
	emit   func([]byte, time.Time)

	closeOnce sync.Once
	closed    atomic.Bool
	fdOnce    sync.Once
	fdErr     error

	mu        sync.Mutex
	started   bool
	serveDone chan struct{}
}

func newPassiveService(fd, bufLen int, emit func([]byte, time.Time)) *passiveService {
	return &passiveService{fd: fd, bufLen: bufLen, emit: emit, serveDone: make(chan struct{})}
}

// macDrainBPFRecords parses one buffer returned by a BPF read. It validates
// every header against the actual hdrlen, caplen, datalen and BPF_WORDALIGN
// padding, delivers only the captured Ethernet bytes (never BPF headers or
// padding) and uses the kernel timestamp. Malformed or truncated records stop
// parsing because caplen can no longer be trusted; short non-Ethernet frames
// and invalid timestamps are skipped and counted.
func macDrainBPFRecords(buf []byte, emit func([]byte, time.Time)) (frames, skipped int) {
	off := 0
	for off+macBPFRecordHeader <= len(buf) {
		sec := int32(binary.LittleEndian.Uint32(buf[off:]))
		usec := int32(binary.LittleEndian.Uint32(buf[off+4:]))
		caplen := int64(binary.LittleEndian.Uint32(buf[off+8:]))
		datalen := int64(binary.LittleEndian.Uint32(buf[off+12:]))
		hdrlen := int64(binary.LittleEndian.Uint16(buf[off+16:]))
		rest := int64(len(buf) - off)
		if hdrlen < macBPFRecordHeader || hdrlen > rest || caplen > datalen || caplen > rest-hdrlen {
			return frames, skipped + 1
		}
		next := macBPFWordAlign(hdrlen + caplen)
		if next <= 0 {
			return frames, skipped + 1
		}
		if next > rest {
			// Complete record whose trailing padding was not captured.
			next = rest
		}
		if caplen != datalen {
			// caplen < datalen is a snapshot-truncated record: it is not a
			// complete Ethernet frame. caplen > datalen already stopped above.
			// Advance by the declared lengths and keep parsing the records
			// that follow.
			skipped++
			off += int(next)
			continue
		}
		if caplen >= macBPFEthernetHeader && sec >= 0 && usec >= 0 && usec < 1_000_000 {
			frame := buf[off+int(hdrlen) : off+int(hdrlen+caplen)]
			emit(frame, time.Unix(int64(sec), int64(usec)*1000))
			frames++
		} else {
			skipped++
		}
		off += int(next)
	}
	return frames, skipped
}

func macBPFWordAlign(n int64) int64 {
	return (n + 3) &^ 3
}

// Serve polls with a bounded timeout and non-blocking reads so an idle NIC
// still stops promptly on cancellation or Close. A single owner (once) closes
// the descriptor only after no read can be in flight.
func (s *passiveService) Serve(ctx context.Context) error {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return ErrComponent
	}
	s.started = true
	s.mu.Unlock()
	defer close(s.serveDone)
	defer s.release()
	if ctx == nil {
		ctx = context.Background()
	}
	stop := context.AfterFunc(ctx, s.markClosed)
	defer stop()
	buf := make([]byte, s.bufLen)
	pfds := []unix.PollFd{{Fd: int32(s.fd), Events: unix.POLLIN}}
	zeroReads := 0
	for {
		if s.closed.Load() || ctx.Err() != nil {
			return nil
		}
		n, err := unix.Poll(pfds, macBPFPollTimeoutMS)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return ErrDeviceUnavailable
		}
		if s.closed.Load() {
			return nil
		}
		if n == 0 {
			continue
		}
		rev := pfds[0].Revents
		if rev&(unix.POLLERR|unix.POLLHUP|unix.POLLNVAL) != 0 {
			return ErrDeviceUnavailable
		}
		if rev&unix.POLLIN == 0 {
			continue
		}
		size, readErr := unix.Read(s.fd, buf)
		if readErr == unix.EINTR || readErr == unix.EAGAIN || readErr == unix.EWOULDBLOCK {
			continue
		}
		if readErr != nil {
			return ErrDeviceUnavailable
		}
		if size <= 0 {
			zeroReads++
			if zeroReads >= macBPFMaxZeroReads {
				return ErrDeviceUnavailable
			}
			continue
		}
		zeroReads = 0
		macDrainBPFRecords(buf[:size], s.emitFrame)
	}
}

// emitFrame suppresses callbacks once Close has begun.
func (s *passiveService) emitFrame(frame []byte, ts time.Time) {
	if s.closed.Load() {
		return
	}
	s.emit(frame, ts)
}

func (s *passiveService) markClosed() {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
	})
}

// Close is idempotent, works before, during or after Serve and returns only
// after the descriptor is no longer used.
func (s *passiveService) Close() error {
	s.markClosed()
	s.mu.Lock()
	started := s.started
	s.mu.Unlock()
	if started {
		<-s.serveDone
	}
	return s.release()
}

func (s *passiveService) release() error {
	s.fdOnce.Do(func() {
		if unix.Close(s.fd) != nil {
			s.fdErr = ErrCleanup
		}
	})
	return s.fdErr
}
