//go:build windows

package capture

import (
	"crypto/rand"
	"encoding/binary"
	"net/netip"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	winIPHelper     = windows.NewLazySystemDLL("iphlpapi.dll")
	winBestRoute    = winIPHelper.NewProc("GetBestRoute2")
	winSetInterface = winIPHelper.NewProc("SetIpInterfaceEntry")
	winInitAddr     = winIPHelper.NewProc("InitializeUnicastIpAddressEntry")
	winCreateAddr   = winIPHelper.NewProc("CreateUnicastIpAddressEntry")
	winDeleteAddr   = winIPHelper.NewProc("DeleteUnicastIpAddressEntry")
	winInitRoute    = winIPHelper.NewProc("InitializeIpForwardEntry")
	winCreateRoute  = winIPHelper.NewProc("CreateIpForwardEntry2")
	winDeleteRoute  = winIPHelper.NewProc("DeleteIpForwardEntry2")
)

type winExit struct {
	luid   uint64
	index  uint32
	source winIP
}

func winSockaddr(ip winIP) windows.RawSockaddrInet {
	var sa windows.RawSockaddrInet
	sa.Family = windows.AF_INET
	sa.Data[0] = binary.LittleEndian.Uint32(ip[:])
	return sa
}

func winBest(ip winIP, index uint32) (winExit, error) {
	dst := winSockaddr(ip)
	var src windows.RawSockaddrInet
	var row windows.MibIpForwardRow2
	rc, _, _ := winBestRoute.Call(0, uintptr(index), 0, uintptr(unsafe.Pointer(&dst)), 0, uintptr(unsafe.Pointer(&row)), uintptr(unsafe.Pointer(&src)))
	if rc != 0 || src.Family != windows.AF_INET || src.Data[0] == 0 || row.InterfaceIndex == 0 || row.InterfaceLuid == 0 ||
		row.Loopback != 0 || index != 0 && row.InterfaceIndex != index {
		return winExit{}, ErrConflict
	}
	e := winExit{luid: row.InterfaceLuid, index: row.InterfaceIndex}
	binary.LittleEndian.PutUint32(e.source[:], src.Data[0])
	return e, nil
}

func winOriginal(ip winIP) (winExit, error) {
	if !winAvailable(ip, 0) {
		return winExit{}, ErrConflict
	}
	return winBest(ip, 0)
}

// Check all interfaces, including disconnected ones, not only the best route.
// Never shadow a gateway or another /32 (even a less preferred one).
func winAvailable(ip winIP, own uint64) bool {
	var addresses *windows.MibUnicastIpAddressTable
	if windows.GetUnicastIpAddressTable(windows.AF_INET, &addresses) != nil {
		return false
	}
	defer windows.FreeMibTable(unsafe.Pointer(addresses))
	addr := winSockaddr(ip)
	for _, row := range unsafe.Slice(&addresses.Table[0], addresses.NumEntries) {
		// x/sys exposes this SOCKADDR_INET union as RawSockaddrInet6.
		if row.Address.Family == windows.AF_INET && row.Address.Flowinfo == addr.Data[0] {
			return false
		}
	}
	var routes *windows.MibIpForwardTable2
	if windows.GetIpForwardTable2(windows.AF_INET, &routes) != nil {
		return false
	}
	defer windows.FreeMibTable(unsafe.Pointer(routes))
	for _, r := range routes.Rows() {
		if winConflict(r, addr, own) {
			return false
		}
	}
	return true
}

func winConflict(r windows.MibIpForwardRow2, addr windows.RawSockaddrInet, own uint64) bool {
	return r.NextHop.Data[0] == addr.Data[0] ||
		r.DestinationPrefix.PrefixLength == 32 && r.DestinationPrefix.Prefix.Data[0] == addr.Data[0] &&
			(own == 0 || r.InterfaceLuid != own)
}

// Use one temporary host address, never a shared subnet or upstream address.
func winLocalIP(ip, target, upstream winIP) bool {
	return ip[0] == 198 && ip[1]&0xfe == 18 && ip[3] != 0 && ip[3] != 255 && ip != target && ip != upstream
}

func winChooseLocal(target, upstream winIP) (winIP, error) {
	for range 8 {
		var ip winIP
		rand.Read(ip[:])
		ip[0], ip[1] = 198, 18|ip[1]&1
		if winLocalIP(ip, target, upstream) && winAvailable(ip, 0) {
			return ip, nil
		}
	}
	return winIP{}, ErrConflict
}

type winNetwork struct {
	releaseAddr, releaseRoute func() uintptr
}

func winIPError(rc uintptr) error {
	switch windows.Errno(rc) {
	case windows.ERROR_ACCESS_DENIED:
		return ErrPermission
	case windows.ERROR_OBJECT_ALREADY_EXISTS, windows.ERROR_ALREADY_EXISTS:
		return ErrConflict
	default:
		return ErrDeviceUnavailable
	}
}

func (n *winNetwork) install(p *winPipe, luid uint64, original winExit, target, local winIP) error {
	if luid == 0 || luid == original.luid || !p.connected() {
		return ErrDeviceUnavailable
	}
	// Modify only the just-created Wintun interface.
	iface := windows.MibIpInterfaceRow{Family: windows.AF_INET, InterfaceLuid: luid}
	if err := windows.GetIpInterfaceEntry(&iface); err != nil || iface.InterfaceLuid != luid || iface.InterfaceIndex == original.index {
		return ErrConflict
	}
	iface.SitePrefixLength, iface.NlMtu, iface.DadTransmits = 0, winMTU, 0
	if rc, _, _ := winSetInterface.Call(uintptr(unsafe.Pointer(&iface))); rc != 0 {
		return winIPError(rc)
	}
	var a windows.MibUnicastIpAddressRow
	winInitAddr.Call(uintptr(unsafe.Pointer(&a)))
	a.InterfaceLuid = luid
	a.Address.Family = windows.AF_INET
	a.Address.Flowinfo = winSockaddr(local).Data[0]
	a.OnLinkPrefixLength = 32
	if !winAvailable(local, 0) {
		return ErrConflict
	}
	if rc, _, _ := winCreateAddr.Call(uintptr(unsafe.Pointer(&a))); rc != 0 {
		return winIPError(rc)
	}
	n.releaseAddr = func() uintptr {
		rc, _, _ := winDeleteAddr.Call(uintptr(unsafe.Pointer(&a)))
		return rc
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		status := a
		if !p.connected() || windows.GetUnicastIpAddressEntry(&status) != nil || time.Now().After(deadline) {
			return ErrDeviceUnavailable
		}
		if status.DadState == windows.IpDadStatePreferred {
			break
		}
		if status.DadState != windows.IpDadStateTentative {
			return ErrConflict
		}
		time.Sleep(50 * time.Millisecond)
	}
	current, err := winOriginal(target)
	if err != nil || current != original || !p.connected() {
		return ErrConflict
	}
	r := winHostRoute(luid, target)
	if rc, _, _ := winCreateRoute.Call(uintptr(unsafe.Pointer(&r))); rc != 0 {
		return winIPError(rc)
	}
	n.releaseRoute = func() uintptr {
		rc, _, _ := winDeleteRoute.Call(uintptr(unsafe.Pointer(&r)))
		return rc
	}
	selected, err := winBest(target, 0)
	bound, bindErr := winBest(target, original.index)
	if err != nil || selected.luid != luid || selected.source != local || !winAvailable(target, luid) ||
		bindErr != nil || bound != original || !p.connected() {
		return ErrConflict
	}
	return nil
}

func winHostRoute(luid uint64, target winIP) windows.MibIpForwardRow2 {
	var r windows.MibIpForwardRow2
	winInitRoute.Call(uintptr(unsafe.Pointer(&r)))
	// InitializeIpForwardEntry supplies sentinel values and enables flags
	// including Publish. Explicitly request only a private on-link host route.
	r.InterfaceLuid = luid
	r.DestinationPrefix = windows.IpAddressPrefix{Prefix: winSockaddr(target), PrefixLength: 32}
	r.NextHop = winSockaddr(winIP{})
	r.SitePrefixLength, r.Metric, r.Protocol = 0, 0, windows.MIB_IPPROTO_NETMGMT
	r.Loopback, r.AutoconfigureAddress, r.Publish, r.Immortal = 0, 0, 0, 0
	return r
}

// Ownership is recorded only after a successful create. Never delete by
// destination alone, restore a snapshot, or modify an existing adapter.
func (n *winNetwork) remove() error {
	var err error
	for _, release := range []func() uintptr{n.releaseRoute, n.releaseAddr} {
		if release == nil {
			continue
		}
		if rc := release(); rc != 0 && rc != uintptr(windows.ERROR_NOT_FOUND) {
			err = ErrCleanup
		}
	}
	n.releaseRoute, n.releaseAddr = nil, nil
	return err
}

func winRequest(req []byte) (target, upstream winIP, original winExit, err error) {
	if len(req) != 20 {
		return target, upstream, original, ErrPermission
	}
	target, upstream = winIP(req[:4]), winIP(req[4:8])
	cfg := Config{Mode: ModeTUN, TargetIPv4: netip.AddrFrom4(target).String(), Exit: Direct}
	if upstream != (winIP{}) {
		// Validate the excluded address with K's rules. Ports and credentials
		// are never needed in the helper.
		cfg.Exit, cfg.Upstream = HTTPProxy, netip.AddrFrom4(upstream).String()+":1"
	}
	if cfg.Validate() != nil {
		return target, upstream, original, ErrPermission
	}
	original, err = winOriginal(target)
	if err != nil || original.luid != binary.LittleEndian.Uint64(req[8:]) || original.source != winIP(req[16:]) {
		err = ErrConflict
	}
	return
}
