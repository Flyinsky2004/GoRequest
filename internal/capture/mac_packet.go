//go:build darwin

package capture

import (
	"encoding/binary"
	"errors"
	"io"
	"os"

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
			d.recordDiagError(StageDeviceRead, ErrService, "mac_read_eof")
			return 0, ErrDeviceUnavailable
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
