//go:build darwin

package capture

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func (d *macDevice) MTU() int { return d.tun.MTU }

func macIPv4(p []byte, mtu int) bool {
	if len(p) < 20 || len(p) > mtu || p[0]>>4 != 4 {
		return false
	}
	header := int(p[0]&15) * 4
	return header >= 20 && header <= len(p) && int(binary.BigEndian.Uint16(p[2:4])) == len(p)
}

func macPollDetail(prefix string, err error) string {
	switch {
	case errors.Is(err, os.ErrClosed):
		return prefix + "_closed"
	case errors.Is(err, os.ErrDeadlineExceeded):
		return prefix + "_deadline"
	default:
		return prefix + "_poll_err"
	}
}

func macErrnoDetail(prefix string, err error) string {
	switch {
	case errors.Is(err, unix.EBADF):
		return prefix + "_ebadf"
	case errors.Is(err, unix.EIO):
		return prefix + "_eio"
	case errors.Is(err, unix.ENXIO):
		return prefix + "_enxio"
	case errors.Is(err, unix.ENETDOWN):
		return prefix + "_enetdown"
	case errors.Is(err, unix.EHOSTUNREACH):
		return prefix + "_ehostunreach"
	case errors.Is(err, unix.ENOTCONN):
		return prefix + "_enotconn"
	case errors.Is(err, unix.EPIPE):
		return prefix + "_epipe"
	case errors.Is(err, unix.EINVAL):
		return prefix + "_einval"
	case errors.Is(err, unix.ENOBUFS):
		return prefix + "_enobufs"
	case errors.Is(err, unix.EMSGSIZE):
		return prefix + "_emsgsize"
	case errors.Is(err, unix.EAGAIN), errors.Is(err, unix.EWOULDBLOCK):
		return prefix + "_eagain"
	default:
		return prefix + "_errno_other"
	}
}

const (
	macMaxConsecutiveZeroReads = 8
	macMaxInlineZeroProbes     = 2
)

// probeZeroRead inspects a Darwin datagram utun descriptor immediately after
// unix.Read returns (0, nil). A datagram socket can either deliver a zero-byte
// record while still alive or return persistent 0/EOF after kernel disconnect.
// Recovery is only allowed when non-blocking flags, socket state, utun
// identity/health, and an immediate MSG_DONTWAIT recvfrom probe confirm the
// descriptor is still alive (returning EAGAIN or a non-empty packet).
func (d *macDevice) probeZeroRead(raw syscall.RawConn, frame []byte) (recovered int, skipped uint64, detail string, alive bool) {
	var (
		hasNonblock   bool
		fcntlErr      error
		soErr         int
		pollErr       error
		revents       int16
		checkUTun     = strings.HasPrefix(d.tun.Name, "utun")
		ifnameErr     error
		ifnameChanged bool
		probeN        int
		probeErr      error
		probed        bool
		extraZero     uint64
	)
	ctrlErr := raw.Control(func(fd uintptr) {
		flags, err := unix.FcntlInt(fd, unix.F_GETFL, 0)
		if err != nil {
			fcntlErr = err
			return
		}
		hasNonblock = flags&unix.O_NONBLOCK != 0
		if !hasNonblock {
			return
		}
		if v, err := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_ERROR); err == nil && v != 0 {
			soErr = v
			return
		}
		pfds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			_, pollErr = unix.Poll(pfds, 0)
			if pollErr != unix.EINTR {
				break
			}
		}
		if pollErr != nil {
			return
		}
		revents = pfds[0].Revents
		if revents&(unix.POLLNVAL|unix.POLLERR) != 0 {
			return
		}
		if checkUTun {
			name, err := unix.GetsockoptString(int(fd), 2, 2)
			if err != nil {
				ifnameErr = err
			} else if name != d.tun.Name {
				ifnameChanged = true
			}
		}
		if revents&unix.POLLHUP != 0 || ifnameErr != nil || ifnameChanged {
			return
		}
		probed = true
		for i := range macMaxInlineZeroProbes {
			for {
				probeN, _, probeErr = unix.Recvfrom(int(fd), frame, unix.MSG_DONTWAIT)
				if probeErr != unix.EINTR {
					break
				}
			}
			if probeErr != nil || probeN != 0 {
				break
			}
			if i+1 < macMaxInlineZeroProbes {
				extraZero++
			}
		}
	})
	if ctrlErr != nil {
		return 0, 0, macPollDetail("mac_read_eof_ctrl", ctrlErr), false
	}
	if fcntlErr != nil {
		return 0, 0, macErrnoDetail("mac_read_eof_fcntl", fcntlErr), false
	}
	if !hasNonblock {
		return 0, 0, "mac_read_eof_nonblock_lost", false
	}
	if soErr != 0 {
		return 0, 0, macErrnoDetail("mac_read_eof_soerr", unix.Errno(soErr)), false
	}
	if pollErr != nil {
		return 0, 0, macErrnoDetail("mac_read_eof_poll", pollErr), false
	}
	if revents&unix.POLLNVAL != 0 {
		return 0, 0, "mac_read_eof_nval", false
	}
	if revents&unix.POLLERR != 0 {
		return 0, 0, "mac_read_eof_pollerr", false
	}

	var healthDetail string
	if d.healthFn != nil || checkUTun {
		probe := d.checkHealthOnce
		if d.healthFn != nil {
			probe = d.healthFn
		}
		healthDetail, _ = probe()
		if healthDetail != "" && healthDetail != "ok" {
			d.setHealth(healthDetail)
		}
	}

	if revents&unix.POLLHUP != 0 {
		switch {
		case ifnameErr != nil:
			return 0, 0, "mac_read_eof_hup_ifname_err", false
		case ifnameChanged:
			return 0, 0, "mac_read_eof_hup_ifname_changed", false
		case healthDetail != "" && healthDetail != "ok":
			return 0, 0, "mac_read_eof_hup_" + healthDetail, false
		default:
			return 0, 0, "mac_read_eof_hup_healthy", false
		}
	}
	if ifnameErr != nil {
		return 0, 0, macErrnoDetail("mac_read_eof_ifname", ifnameErr), false
	}
	if ifnameChanged {
		return 0, 0, "mac_read_eof_ifname_changed", false
	}
	if healthDetail != "" && healthDetail != "ok" {
		return 0, 0, "mac_read_eof_health_" + healthDetail, false
	}
	if !probed {
		return 0, 0, "mac_read_eof", false
	}
	if probeErr == unix.EAGAIN || probeErr == unix.EWOULDBLOCK {
		return 0, 1 + extraZero, "", true
	}
	if probeErr == nil && probeN > 0 {
		return probeN, 1 + extraZero, "", true
	}
	if probeErr == nil && probeN == 0 {
		if revents&unix.POLLIN != 0 {
			return 0, 0, "mac_read_eof_sticky_pollin", false
		}
		return 0, 0, "mac_read_eof_sticky", false
	}
	return 0, 0, macErrnoDetail("mac_read_eof_probe", probeErr), false
}

func (d *macDevice) ReadPacket(dst []byte) (int, error) {
	if len(dst) < d.MTU() {
		return 0, io.ErrShortBuffer
	}
	if d.ctx != nil && d.ctx.Err() != nil {
		return 0, ErrDeviceUnavailable
	}
	raw, err := d.file.SyscallConn()
	if err != nil {
		if d.ctx == nil || d.ctx.Err() == nil {
			d.recordDiagError(StageDeviceRead, ErrService, macPollDetail("mac_read", err))
		}
		return 0, ErrDeviceUnavailable
	}
	// One extra byte detects an oversized datagram even on a truncated read.
	frame := make([]byte, 4+d.MTU()+1)
	consecutiveZero := 0
	for {
		var n int
		var readErr error
		pollErr := raw.Read(func(fd uintptr) bool {
			for {
				n, readErr = unix.Read(int(fd), frame)
				if readErr != unix.EINTR {
					return readErr != unix.EAGAIN && readErr != unix.EWOULDBLOCK
				}
			}
		})
		if d.ctx != nil && d.ctx.Err() != nil {
			return 0, ErrDeviceUnavailable
		}
		if pollErr != nil {
			d.recordDiagError(StageDeviceRead, ErrService, macPollDetail("mac_read", pollErr))
			return 0, ErrDeviceUnavailable
		}
		if readErr != nil {
			d.recordDiagError(StageDeviceRead, ErrService, macErrnoDetail("mac_read", readErr))
			return 0, ErrDeviceUnavailable
		}
		if n == 0 {
			recovered, skipped, detail, alive := d.probeZeroRead(raw, frame)
			if d.ctx != nil && d.ctx.Err() != nil {
				return 0, ErrDeviceUnavailable
			}
			if !alive {
				d.recordDiagError(StageDeviceRead, ErrService, detail)
				return 0, ErrDeviceUnavailable
			}
			d.readZeroIgnored.Add(skipped)
			if recovered == 0 {
				consecutiveZero += int(skipped)
				if consecutiveZero >= macMaxConsecutiveZeroReads {
					d.recordDiagError(StageDeviceRead, ErrService, "mac_read_eof_zero_burst")
					return 0, ErrDeviceUnavailable
				}
				continue
			}
			n = recovered
			consecutiveZero = 0
		} else {
			consecutiveZero = 0
		}
		if n < 4 || binary.BigEndian.Uint32(frame[:4]) != unix.AF_INET {
			d.packetsNonIPv4.Add(1)
			continue
		}
		p := frame[4:n]
		if macIPv4(p, d.MTU()) && [4]byte(p[12:16]) == d.source && d.acceptsRemote([4]byte(p[16:20])) {
			d.packetsRead.Add(1)
			return copy(dst, p), nil
		}
		d.packetsFiltered.Add(1)
	}
}

func (d *macDevice) WritePacket(p []byte) error {
	if !macIPv4(p, d.MTU()) || !d.acceptsRemote([4]byte(p[12:16])) || [4]byte(p[16:20]) != d.source {
		if d.ctx == nil || d.ctx.Err() == nil {
			d.recordDiagError(StageDeviceWrite, ErrService, "mac_write_target")
		}
		return ErrTarget
	}
	if d.ctx != nil && d.ctx.Err() != nil {
		return ErrDeviceUnavailable
	}
	raw, err := d.file.SyscallConn()
	if err != nil {
		if d.ctx == nil || d.ctx.Err() == nil {
			d.recordDiagError(StageDeviceWrite, ErrService, macPollDetail("mac_write", err))
		}
		return ErrDeviceUnavailable
	}
	frame := make([]byte, 4+len(p))
	binary.BigEndian.PutUint32(frame, unix.AF_INET)
	copy(frame[4:], p)
	// os.File.Write can retry a short write as a second packet. Retry
	// only when the kernel consumed nothing and wait via the Go poller.
	var n int
	var writeErr error
	err = raw.Write(func(fd uintptr) bool {
		for {
			n, writeErr = unix.Write(int(fd), frame)
			if writeErr != unix.EINTR {
				return writeErr != unix.EAGAIN && writeErr != unix.EWOULDBLOCK
			}
		}
	})
	if err == nil && writeErr == unix.ENOBUFS {
		// Transient kernel queue pressure on a datagram utun socket: drop
		// this IP datagram (TCP/UDP handles loss) instead of killing TUN.
		d.writeDropNoBufs.Add(1)
		return nil
	}
	if d.ctx != nil && d.ctx.Err() != nil {
		return ErrDeviceUnavailable
	}
	if err != nil {
		d.recordDiagError(StageDeviceWrite, ErrService, macPollDetail("mac_write", err))
		return ErrDeviceUnavailable
	}
	if writeErr != nil {
		d.recordDiagError(StageDeviceWrite, ErrService, macErrnoDetail("mac_write", writeErr))
		return ErrDeviceUnavailable
	}
	if n != len(frame) {
		d.recordDiagError(StageDeviceWrite, ErrService, "mac_write_short")
		return io.ErrShortWrite
	}
	d.packetsWritten.Add(1)
	return nil
}
