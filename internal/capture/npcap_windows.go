//go:build windows

package capture

import (
	"encoding/binary"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// Largest IPv4 datagram (65535) plus the 14-byte Ethernet header and a
	// 4-byte VLAN tag. A smaller snaplen would truncate a legal maximum frame,
	// which the frame length check in passive_windows.go then drops.
	npcapSnaplen      = 65535 + 18
	npcapTimeoutMS    = 100
	npcapErrBufSize   = 256
	npcapLinkEthernet = 1  // DLT_EN10MB
	npcapEthernetMin  = 14 // Ethernet II header without VLAN payload
	npcapVersionMax   = 256

	// struct pcap_pkthdr on Windows uses the LLP64 C long: int32 tv_sec,
	// int32 tv_usec, uint32 caplen, uint32 len. It is 16 bytes on both
	// windows/amd64 and windows/arm64 and is read by explicit offsets.
	npcapHeaderSize = 16

	// CP_ACP asks MultiByteToWideChar to use the same system ANSI code page
	// that Npcap's FormatMessage-based errbuf uses.
	npcapCPACP = 0
)

type npcapPacket struct {
	sec, usec int32
	caplen    uint32
	wireLen   uint32
	data      []byte // session scratch; valid only until the next call
}

// npcapSession is one bound pcap handle. next and close are serialized by the
// passive source and must not run concurrently.
type npcapSession interface {
	datalink() (int, error)
	setNonblock() error
	next() (int32, npcapPacket)
	close()
}

type npcapBackend interface {
	open(device string) (npcapSession, error)
	unload() error
}

var (
	npcapKernel32 = windows.NewLazySystemDLL("kernel32.dll")
	npcapMove     = npcapKernel32.NewProc("RtlMoveMemory")
)

type winNpcapBackend struct {
	lib         windows.Handle
	version     uintptr
	openLive    uintptr
	datalink    uintptr
	setNonblock uintptr
	nextEx      uintptr
	pclose      uintptr
}

// openNpcapBackend loads the installed Npcap library from the trusted system
// directory only. Dependency search is restricted to the DLL's own directory
// and System32; PATH, the working directory and user-provided paths are never
// consulted.
func openNpcapBackend() (npcapBackend, error) {
	if npcapMove.Find() != nil {
		return nil, ErrComponent
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, ErrComponent
	}
	path := filepath.Join(system, "Npcap", "wpcap.dll")
	if !filepath.IsAbs(path) {
		return nil, ErrComponent
	}
	lib, err := windows.LoadLibraryEx(path, 0,
		windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil, ErrComponent
	}
	b := &winNpcapBackend{lib: lib}
	for name, dst := range map[string]*uintptr{
		"pcap_lib_version": &b.version,
		"pcap_open_live":   &b.openLive,
		"pcap_datalink":    &b.datalink,
		"pcap_setnonblock": &b.setNonblock,
		"pcap_next_ex":     &b.nextEx,
		"pcap_close":       &b.pclose,
	} {
		*dst, err = windows.GetProcAddress(lib, name)
		if err != nil {
			windows.FreeLibrary(lib)
			return nil, ErrComponent
		}
	}
	if !npcapVersionSupported(b.libVersion()) {
		windows.FreeLibrary(lib)
		return nil, ErrComponent
	}
	return b, nil
}

// libVersion calls pcap_lib_version and copies the C string it returns. The
// GetProcAddress result is the function entry point, not the version text.
func (b *winNpcapBackend) libVersion() string {
	if b.version == 0 {
		return ""
	}
	addr, _, _ := syscall.SyscallN(b.version)
	return npcapReadString(addr, npcapVersionMax)
}

// npcapReadString copies a bounded NUL-terminated C string without converting
// a driver-owned uintptr back into an unsafe.Pointer.
func npcapReadString(addr uintptr, max int) string {
	if addr == 0 || max <= 0 {
		return ""
	}
	out := make([]byte, 0, max)
	var c byte
	for i := 0; i < max; i++ {
		npcapMove.Call(uintptr(unsafe.Pointer(&c)), addr+uintptr(i), 1)
		if c == 0 {
			return string(out)
		}
		out = append(out, c)
	}
	return ""
}

// npcapVersionSupported accepts the Npcap product identity and a parseable
// major.minor version. WinPcap, renamed libraries and garbage are rejected.
func npcapVersionSupported(version string) bool {
	const prefix = "Npcap version "
	if !strings.HasPrefix(version, prefix) {
		return false
	}
	rest := version[len(prefix):]
	for field := 0; field < 2; field++ {
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		if n == 0 {
			return false
		}
		rest = rest[n:]
		if field == 0 {
			if len(rest) == 0 || rest[0] != '.' {
				return false
			}
			rest = rest[1:]
		}
	}
	return true
}

// npcapErrText converts the ANSI errbuf to UTF-8 before matching so localized
// Windows messages are classified correctly. Raw bytes are kept when the
// conversion fails; ASCII keywords still match in that fallback.
func npcapErrText(errbuf []byte) string {
	raw := windows.ByteSliceToString(errbuf)
	if raw == "" {
		return ""
	}
	p, err := windows.BytePtrFromString(raw)
	if err != nil {
		return raw
	}
	n, err := windows.MultiByteToWideChar(npcapCPACP, 0, p, -1, nil, 0)
	if err != nil || n <= 0 {
		return raw
	}
	wide := make([]uint16, n)
	if n2, err := windows.MultiByteToWideChar(npcapCPACP, 0, p, -1, &wide[0], n); err != nil || n2 <= 0 {
		return raw
	}
	return windows.UTF16ToString(wide)
}

// npcapPermissionText covers English plus Simplified and Traditional Chinese
// Windows messages. Npcap builds its errbuf from FormatMessage, so the system
// ANSI code page must be decoded before these tokens are matched.
func npcapPermissionText(text string) bool {
	text = strings.ToLower(text)
	for _, token := range []string{
		"access is denied", "access denied", "not available to the current user",
		"permission", "privilege", "elevation",
		"拒绝访问", "访问被拒绝", "权限", "特权", "提升",
		"存取被拒", "存取遭拒", "權限", "特權", "提高",
	} {
		if strings.Contains(text, token) {
			return true
		}
	}
	return false
}

// npcapOpenError maps the errbuf text to a coarse safe error. The message
// itself is never returned or logged because it can name the device.
func npcapOpenError(errbuf []byte) error {
	if npcapPermissionText(npcapErrText(errbuf)) {
		return ErrPermission
	}
	return ErrDeviceUnavailable
}

func (b *winNpcapBackend) open(device string) (npcapSession, error) {
	dev, err := windows.ByteSliceFromString(device)
	if err != nil || len(dev) == 0 {
		return nil, ErrDeviceUnavailable
	}
	var errbuf [npcapErrBufSize]byte
	handle, _, _ := syscall.SyscallN(b.openLive,
		uintptr(unsafe.Pointer(&dev[0])), npcapSnaplen, 0, npcapTimeoutMS,
		uintptr(unsafe.Pointer(&errbuf[0])))
	if handle == 0 {
		return nil, npcapOpenError(errbuf[:])
	}
	return &winNpcapSession{backend: b, handle: handle, buf: make([]byte, npcapSnaplen)}, nil
}

func (b *winNpcapBackend) unload() error {
	if b.lib == 0 {
		return nil
	}
	lib := b.lib
	b.lib = 0
	if windows.FreeLibrary(lib) != nil {
		return ErrCleanup
	}
	return nil
}

type winNpcapSession struct {
	backend *winNpcapBackend
	handle  uintptr
	buf     []byte
}

func (s *winNpcapSession) datalink() (int, error) {
	if s.handle == 0 {
		return 0, ErrDeviceUnavailable
	}
	r, _, _ := syscall.SyscallN(s.backend.datalink, s.handle)
	link := int32(uint32(r))
	if link < 0 {
		return 0, ErrDeviceUnavailable
	}
	return int(link), nil
}

func (s *winNpcapSession) setNonblock() error {
	if s.handle == 0 {
		return ErrDeviceUnavailable
	}
	var errbuf [npcapErrBufSize]byte
	r, _, _ := syscall.SyscallN(s.backend.setNonblock, s.handle, 1, uintptr(unsafe.Pointer(&errbuf[0])))
	if int32(uint32(r)) != 0 {
		return ErrDeviceUnavailable
	}
	return nil
}

func (s *winNpcapSession) next() (int32, npcapPacket) {
	if s.handle == 0 {
		return -1, npcapPacket{}
	}
	var hdr, data uintptr
	r, _, _ := syscall.SyscallN(s.backend.nextEx, s.handle,
		uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data)))
	ret := int32(uint32(r))
	if ret != 1 {
		return ret, npcapPacket{}
	}
	if hdr == 0 || data == 0 {
		return -1, npcapPacket{}
	}
	var raw [npcapHeaderSize]byte
	npcapMove.Call(uintptr(unsafe.Pointer(&raw[0])), hdr, npcapHeaderSize)
	pkt, ok := npcapParseHeader(raw)
	if !ok {
		return -1, npcapPacket{}
	}
	if pkt.caplen > 0 {
		npcapMove.Call(uintptr(unsafe.Pointer(&s.buf[0])), data, uintptr(pkt.caplen))
	}
	pkt.data = s.buf[:pkt.caplen]
	return 1, pkt
}

func npcapParseHeader(raw [npcapHeaderSize]byte) (npcapPacket, bool) {
	pkt := npcapPacket{
		sec:     int32(binary.LittleEndian.Uint32(raw[0:4])),
		usec:    int32(binary.LittleEndian.Uint32(raw[4:8])),
		caplen:  binary.LittleEndian.Uint32(raw[8:12]),
		wireLen: binary.LittleEndian.Uint32(raw[12:16]),
	}
	if pkt.caplen > npcapSnaplen {
		return npcapPacket{}, false
	}
	return pkt, true
}

func (s *winNpcapSession) close() {
	if s.handle == 0 {
		return
	}
	handle := s.handle
	s.handle = 0
	syscall.SyscallN(s.backend.pclose, handle)
}
