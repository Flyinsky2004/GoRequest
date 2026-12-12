//go:build windows

package capture

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type winTun struct {
	dll                                      windows.Handle
	adapter, session                         uintptr
	interfaceID                              uint64
	ready                                    windows.Handle // borrowed from the session
	create, release, luid, start, end, event uintptr
	take, give, allocate, submit             uintptr
}

var winMove = windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")

// WintunCreateAdapter can replace older driver packages and temporarily
// disable other adapters during an upgrade. Check the same compatible-driver
// list on an unregistered device first. Never request an install or uninstall
// through SetupAPI. Only allow an empty store or the exact embedded INF.
func winCheckDrivers(dll windows.Handle) error {
	res, err := windows.FindResource(dll, "wintun.inf", windows.RT_RCDATA)
	if err != nil {
		return ErrComponent
	}
	inf, err := windows.LoadResourceData(dll, res)
	if err != nil || len(inf) == 0 {
		return ErrComponent
	}
	class, err := windows.GUIDFromString("{4d36e972-e325-11ce-bfc1-08002be10318}") // GUID_DEVCLASS_NET
	if err != nil {
		return ErrComponent
	}
	// The DLL also does its own orphan cleanup. Do not enter that path
	// with a pre-existing Wintun device from another application.
	present, err := windows.SetupDiGetClassDevsEx(&class, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return ErrConflict
	}
	defer present.Close()
	for i := 0; ; i++ {
		entry, err := present.EnumDeviceInfo(i)
		if err == windows.ERROR_NO_MORE_ITEMS {
			break
		}
		if err != nil {
			return ErrConflict
		}
		id, err := present.DeviceInstanceID(entry)
		if err != nil || winExistingAdapter(id) {
			return ErrConflict
		}
	}
	set, err := windows.SetupDiCreateDeviceInfoListEx(&class, 0, "")
	if err != nil {
		return ErrPermission
	}
	defer set.Close()
	dev, err := set.CreateDeviceInfo("Wintun", &class, "", 0, windows.DICD_GENERATE_ID)
	if err != nil || set.SetDeviceRegistryPropertyString(dev, windows.SPDRP_HARDWAREID, "Wintun") != nil ||
		set.BuildDriverInfoList(dev, windows.SPDIT_COMPATDRIVER) != nil {
		return ErrPermission
	}
	defer set.DestroyDriverInfoList(dev, windows.SPDIT_COMPATDRIVER)
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		return ErrComponent
	}
	for i := 0; ; i++ {
		driver, err := set.EnumDriverInfo(dev, windows.SPDIT_COMPATDRIVER, i)
		if err == windows.ERROR_NO_MORE_ITEMS {
			return nil
		}
		if err != nil {
			return ErrConflict
		}
		detail, err := set.DriverInfoDetail(dev, driver)
		if err != nil || !strings.EqualFold(filepath.Dir(detail.InfFileName()), filepath.Join(root, "INF")) {
			return ErrConflict
		}
		f, err := os.Open(detail.InfFileName())
		if err != nil {
			return ErrConflict
		}
		data, err := io.ReadAll(io.LimitReader(f, int64(len(inf))+1))
		f.Close()
		if err != nil || !bytes.Equal(data, inf) {
			return ErrConflict
		}
	}
}

func winExistingAdapter(id string) bool {
	id = strings.ToUpper(id)
	return strings.HasPrefix(id, `SWD\WINTUN\`) || strings.HasPrefix(id, `ROOT\WINTUN\`)
}

func winLoad(path string) (*winTun, error) {
	if !filepath.IsAbs(path) || filepath.Base(path) != winDLL || winMove.Find() != nil {
		return nil, ErrComponent
	}
	h, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32|windows.LOAD_LIBRARY_REQUIRE_SIGNED_TARGET)
	if err != nil {
		return nil, ErrComponent
	}
	var buf [windows.MAX_PATH]uint16
	n, err := windows.GetModuleFileName(h, &buf[0], uint32(len(buf)))
	if err != nil || n >= uint32(len(buf)) || !strings.EqualFold(path, windows.UTF16ToString(buf[:n])) {
		windows.FreeLibrary(h)
		return nil, ErrComponent
	}
	t := &winTun{dll: h}
	for name, ptr := range map[string]*uintptr{
		"WintunCreateAdapter": &t.create, "WintunCloseAdapter": &t.release,
		"WintunGetAdapterLUID": &t.luid, "WintunStartSession": &t.start,
		"WintunEndSession": &t.end, "WintunGetReadWaitEvent": &t.event,
		"WintunReceivePacket": &t.take, "WintunReleaseReceivePacket": &t.give,
		"WintunAllocateSendPacket": &t.allocate, "WintunSendPacket": &t.submit,
	} {
		*ptr, err = windows.GetProcAddress(h, name)
		if err != nil {
			windows.FreeLibrary(h)
			return nil, ErrComponent
		}
	}
	return t, nil
}

func (t *winTun) open(p *winPipe) (uint64, error) {
	if err := winCheckDrivers(t.dll); err != nil {
		return 0, err
	}
	guid, err := windows.GenerateGUID()
	if err != nil {
		return 0, ErrDeviceUnavailable
	}
	name := windows.StringToUTF16Ptr("GoRequest " + guid.String())
	kind := windows.StringToUTF16Ptr("GoRequest")
	if !p.connected() {
		return 0, ErrPermission
	}
	adapter, _, errno := syscall.SyscallN(t.create, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(kind)), 0)
	if adapter == 0 {
		return 0, winIPError(uintptr(errno))
	}
	t.adapter = adapter
	var luid uint64
	syscall.SyscallN(t.luid, adapter, uintptr(unsafe.Pointer(&luid)))
	t.interfaceID = luid
	if luid == 0 {
		return 0, ErrDeviceUnavailable
	}
	t.session, _, errno = syscall.SyscallN(t.start, adapter, 4<<20)
	if t.session == 0 {
		return 0, winIPError(uintptr(errno))
	}
	event, _, _ := syscall.SyscallN(t.event, t.session)
	if event == 0 || windows.Handle(event) == windows.InvalidHandle {
		return 0, ErrDeviceUnavailable
	}
	t.ready = windows.Handle(event)
	return luid, nil
}

func (t *winTun) close() error {
	if t.session != 0 {
		syscall.SyscallN(t.end, t.session)
	}
	if t.adapter != 0 {
		syscall.SyscallN(t.release, t.adapter)
	}
	if windows.FreeLibrary(t.dll) != nil {
		return ErrCleanup
	}
	if t.adapter == 0 {
		return nil
	}
	// WintunCloseAdapter has no return value. Confirm that our IPv4
	// interface disappears, without trying to remove any device by name.
	for range 20 {
		row := windows.MibIpInterfaceRow{Family: windows.AF_INET, InterfaceLuid: t.interfaceID}
		err := windows.GetIpInterfaceEntry(&row)
		if err == windows.ERROR_FILE_NOT_FOUND || err == windows.ERROR_NOT_FOUND {
			return nil
		}
		if err != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return ErrCleanup
}

func (t *winTun) receive(p *winPipe, local, target winIP) {
	t.receiveScoped(p, local, false, target, winIP{})
}

func (t *winTun) receiveScoped(p *winPipe, local winIP, allPublic bool, target, upstream winIP) {
	var b [winMTU]byte
	wait := []windows.Handle{p.stop, p.peer, t.ready}
	for p.alive() {
		var size uint32
		packet, _, errno := syscall.SyscallN(t.take, t.session, uintptr(unsafe.Pointer(&size)))
		if packet == 0 {
			if errno != windows.ERROR_NO_MORE_ITEMS {
				return
			}
			s, err := windows.WaitForMultipleObjects(wait, false, windows.INFINITE)
			if err != nil || s != windows.WAIT_OBJECT_0+2 {
				return
			}
			continue
		}
		// Never block on IPC while holding a ring slot. Ignore IPv6 and
		// incidental interface traffic outside the authorized IPv4 scope.
		if size > 0 && size <= winMTU {
			winMove.Call(uintptr(unsafe.Pointer(&b[0])), packet, uintptr(size))
		}
		syscall.SyscallN(t.give, t.session, packet)
		if size > winMTU || !winPacketScoped(b[:size], local, allPublic, target, upstream, false) {
			continue
		}
		if _, err := p.message(winWrite, b[:size], windows.INFINITE); err != nil {
			return
		}
	}
}

func (t *winTun) send(p *winPipe, local, target winIP) {
	t.sendScoped(p, local, false, target, winIP{})
}

func (t *winTun) sendScoped(p *winPipe, local winIP, allPublic bool, target, upstream winIP) {
	var b [winMTU]byte
	for {
		n, err := p.message(winRead, b[:], windows.INFINITE)
		if err != nil || !winPacketScoped(b[:n], local, allPublic, target, upstream, true) {
			return
		}
		packet, _, errno := syscall.SyscallN(t.allocate, t.session, uintptr(n))
		if packet == 0 {
			// Like a congested link, drop on full ring. Other errors are fatal.
			if errno == windows.ERROR_BUFFER_OVERFLOW {
				continue
			}
			return
		}
		winMove.Call(packet, uintptr(unsafe.Pointer(&b[0])), uintptr(n))
		syscall.SyscallN(t.submit, t.session, packet)
	}
}
