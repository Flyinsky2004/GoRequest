package capture

import (
	"io"
	"os"
	"path/filepath"
)

type inspectBackends struct {
	sniff        func(l4 Protocol, dir PacketDirection, payload []byte) *SniffInfo
	writePCAP    func(w io.Writer, packets []PacketRecord) (int, error)
	readPCAP     func(r io.Reader, name string) (*CaptureArchive, error)
	openHistory  func(dir string) (HistoryStore, error)
	parsePktView func(pkt PacketRecord) PacketView
	formatHex    func(data []byte) string
	filterPkts   func(packets []PacketRecord, f PacketFilter) []PacketRecord
}

// Only written by package init functions (same registration pattern as backends).
var inspectHooks inspectBackends

func registerSniffer(fn func(l4 Protocol, dir PacketDirection, payload []byte) *SniffInfo) {
	if fn == nil || inspectHooks.sniff != nil {
		panic("invalid or duplicate capture sniffer")
	}
	inspectHooks.sniff = fn
}

func registerPCAPCodec(
	writeFn func(w io.Writer, packets []PacketRecord) (int, error),
	readFn func(r io.Reader, name string) (*CaptureArchive, error),
) {
	if writeFn == nil || readFn == nil || inspectHooks.writePCAP != nil || inspectHooks.readPCAP != nil {
		panic("invalid or duplicate capture pcap codec")
	}
	inspectHooks.writePCAP = writeFn
	inspectHooks.readPCAP = readFn
}

func registerHistoryStore(openFn func(dir string) (HistoryStore, error)) {
	if openFn == nil || inspectHooks.openHistory != nil {
		panic("invalid or duplicate capture history store")
	}
	inspectHooks.openHistory = openFn
}

func registerPacketView(
	parseFn func(pkt PacketRecord) PacketView,
	hexFn func(data []byte) string,
	filterFn func(packets []PacketRecord, f PacketFilter) []PacketRecord,
) {
	if parseFn == nil || hexFn == nil || filterFn == nil || inspectHooks.parsePktView != nil {
		panic("invalid or duplicate capture packet view")
	}
	inspectHooks.parsePktView = parseFn
	inspectHooks.formatHex = hexFn
	inspectHooks.filterPkts = filterFn
}

// SniffPayload inspects an L4 payload (TCP or UDP) and returns application-layer
// metadata when recognized (HTTP, TLS/HTTPS, QUIC, DNS, SSH) or nil otherwise.
func SniffPayload(l4 Protocol, dir PacketDirection, payload []byte) *SniffInfo {
	if inspectHooks.sniff == nil || len(payload) == 0 {
		return nil
	}
	return inspectHooks.sniff(l4, dir, payload)
}

// WritePCAP writes packets in standard Wireshark-compatible libpcap format and
// returns the number of packets written.
func WritePCAP(w io.Writer, packets []PacketRecord) (int, error) {
	if inspectHooks.writePCAP == nil {
		return 0, ErrInspectUnavailable
	}
	return inspectHooks.writePCAP(w, packets)
}

// ExportPCAPFile atomically writes packets to path in standard .pcap format.
func ExportPCAPFile(path string, packets []PacketRecord) (int, error) {
	if inspectHooks.writePCAP == nil {
		return 0, ErrInspectUnavailable
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	tmp, err := os.CreateTemp(dir, ".gorequest-pcap-*.tmp")
	if err != nil {
		return 0, err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		return 0, err
	}
	n, err := inspectHooks.writePCAP(tmp, packets)
	if err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return 0, err
	}
	cleanup = false
	return n, nil
}

// ReadPCAP decodes a standard .pcap stream and reconstructs flows, sniffed
// protocols, and packet records.
func ReadPCAP(r io.Reader, name string) (*CaptureArchive, error) {
	if inspectHooks.readPCAP == nil {
		return nil, ErrInspectUnavailable
	}
	return inspectHooks.readPCAP(r, name)
}

// OpenPCAPFile opens path (bounded by MaxPCAPImportBytes) and decodes it as a
// CaptureArchive.
func OpenPCAPFile(path string) (*CaptureArchive, error) {
	if inspectHooks.readPCAP == nil {
		return nil, ErrInspectUnavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, ErrInvalidPCAP
	}
	if info.Size() > MaxPCAPImportBytes {
		return nil, ErrInvalidPCAP
	}
	arc, err := inspectHooks.readPCAP(io.LimitReader(f, MaxPCAPImportBytes+1), filepath.Base(path))
	if err != nil {
		return nil, err
	}
	if arc != nil {
		arc.SourcePath = path
		if arc.Name == "" {
			arc.Name = filepath.Base(path)
		}
	}
	return arc, nil
}

// OpenHistoryStore opens the local capture history store at dir (or under
// os.UserConfigDir()/GoRequest/capture-history when dir is empty).
func OpenHistoryStore(dir string) (HistoryStore, error) {
	if inspectHooks.openHistory == nil {
		return nil, ErrHistoryUnavailable
	}
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil || base == "" {
			return nil, ErrHistoryUnavailable
		}
		dir = filepath.Join(base, "GoRequest", "capture-history")
	}
	return inspectHooks.openHistory(dir)
}

// ParsePacketView parses L3/L4 headers and Hex/ASCII views for one packet.
func ParsePacketView(pkt PacketRecord) PacketView {
	if inspectHooks.parsePktView == nil {
		return PacketView{
			Seq:           pkt.Seq,
			Timestamp:     pkt.Timestamp,
			Direction:     pkt.Direction,
			Src:           pkt.Src,
			Dst:           pkt.Dst,
			L4Proto:       pkt.L4Proto,
			AppProto:      pkt.AppProto,
			TotalLen:      pkt.TotalLen,
			CapturedLen:   pkt.CapturedLen,
			PayloadOffset: pkt.PayloadOffset,
		}
	}
	return inspectHooks.parsePktView(pkt)
}

// FormatHexDump formats arbitrary bytes as a 16-byte Wireshark-style Hex+ASCII
// dump.
func FormatHexDump(data []byte) string {
	if inspectHooks.formatHex == nil {
		return ""
	}
	return inspectHooks.formatHex(data)
}

// FilterPackets returns packets matching f in sequence order.
func FilterPackets(packets []PacketRecord, f PacketFilter) []PacketRecord {
	if inspectHooks.filterPkts == nil {
		return nil
	}
	return inspectHooks.filterPkts(packets, f)
}
