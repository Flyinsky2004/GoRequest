//go:build darwin

package capture

import (
	"encoding/binary"
	"io"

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

func (d *macDevice) ReadPacket(dst []byte) (int, error) {
	if len(dst) < d.MTU() {
		return 0, io.ErrShortBuffer
	}
	// One extra byte detects an oversized datagram even on a truncated read.
	frame := make([]byte, 4+d.MTU()+1)
	for {
		n, err := d.file.Read(frame)
		if err != nil || d.ctx.Err() != nil {
			return 0, ErrDeviceUnavailable
		}
		if n < 4 || binary.BigEndian.Uint32(frame[:4]) != unix.AF_INET {
			continue
		}
		p := frame[4:n]
		if macIPv4(p, d.MTU()) && [4]byte(p[12:16]) == d.source && [4]byte(p[16:20]) == d.target {
			return copy(dst, p), nil
		}
	}
}

func (d *macDevice) WritePacket(p []byte) error {
	if !macIPv4(p, d.MTU()) || [4]byte(p[12:16]) != d.target || [4]byte(p[16:20]) != d.source {
		return ErrTarget
	}
	raw, err := d.file.SyscallConn()
	if err != nil || d.ctx.Err() != nil {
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
				return writeErr != unix.EAGAIN
			}
		}
	})
	if err != nil || writeErr != nil {
		return ErrDeviceUnavailable
	}
	if n != len(frame) {
		return io.ErrShortWrite
	}
	return nil
}
