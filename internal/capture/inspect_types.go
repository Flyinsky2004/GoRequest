package capture

import (
	"errors"
	"time"
)

// Bounded memory and import caps for GR59 packet inspection, PCAP I/O, and
// local capture history. These keep capture inspection safe under heavy host
// traffic without unbounded memory or disk growth.
const (
	MaxPacketCaptureBytes   = 4096
	MaxSessionPacketBytes   = 32 << 20 // 32 MiB ring buffer per live session
	MaxSessionPackets       = 8192
	MaxFlowPackets          = 256
	MaxHTTPBodyCaptureBytes = 64 << 10 // 64 KiB cap per captured HTTP request/response body
	MaxHistoryEntries       = 20
	MaxHistoryFileBytes     = 32 << 20 // 32 MiB cap per stored history PCAP
	MaxPCAPImportPackets    = 32768
	MaxPCAPImportBytes      = 64 << 20 // 64 MiB cap when opening an external PCAP
)

var (
	ErrInspectUnavailable = errors.New("capture inspection unavailable")
	ErrInvalidPCAP        = errors.New("invalid pcap file")
	ErrHistoryUnavailable = errors.New("capture history unavailable")
	ErrHistoryNotFound    = errors.New("capture history entry not found")
)

// AppProto identifies the sniffed application-layer protocol for a flow or
// packet without performing MITM decryption.
type AppProto string

const (
	AppUnknown AppProto = ""
	AppHTTP    AppProto = "http"
	AppHTTPS   AppProto = "https"
	AppQUIC    AppProto = "quic"
	AppDNS     AppProto = "dns"
	AppSSH     AppProto = "ssh"
	AppTCP     AppProto = "tcp"
	AppUDP     AppProto = "udp"
)

// SniffInfo holds read-only application protocol metadata extracted from
// initial packets (for example HTTP request line, TLS/QUIC SNI & ALPN, DNS
// query name/type, or SSH banner).
type SniffInfo struct {
	Proto    AppProto
	Version  string // e.g. "HTTP/1.1", "TLS 1.3", "QUIC v1", "SSH-2.0", "DNS"
	SNI      string // TLS or QUIC Server Name Indication (sanitized ASCII)
	ALPN     string // e.g. "h2", "http/1.1", "h3"
	Host     string // HTTP Host header
	Method   string // HTTP method, e.g. "GET"
	Path     string // HTTP request target path (bounded)
	DNSQuery string // First DNS question name
	DNSType  string // First DNS question type, e.g. "A", "AAAA", "HTTPS"
	Summary  string // Compact single-line display summary
}

// Clone returns a shallow copy of SniffInfo so callers never alias internal
// flow state.
func (s *SniffInfo) Clone() *SniffInfo {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

// PacketDirection reports whether a packet moved outbound from the host/client
// or inbound from the remote peer.
type PacketDirection string

const (
	DirUp   PacketDirection = "up"
	DirDown PacketDirection = "down"
)

// PacketRecord stores one captured packet (or proxy payload segment) inside the
// bounded session ring buffer or an opened CaptureArchive.
type PacketRecord struct {
	Seq           uint64
	FlowID        uint64
	Timestamp     time.Time
	Direction     PacketDirection
	Src           string
	Dst           string
	L4Proto       Protocol
	AppProto      AppProto
	TotalLen      int
	CapturedLen   int
	TCPFlags      uint8
	TCPSeq        uint32
	TCPAck        uint32
	TCPWindow     uint16
	PayloadOffset int
	Raw           []byte
	Summary       string
}

// Clone returns an independent deep copy of PacketRecord.
func (p PacketRecord) Clone() PacketRecord {
	if len(p.Raw) > 0 {
		raw := make([]byte, len(p.Raw))
		copy(raw, p.Raw)
		p.Raw = raw
	}
	return p
}

// HTTPHeader is one ordered HTTP header name/value pair.
type HTTPHeader struct {
	Name  string
	Value string
}

// HTTPExchange stores a bounded structured plain-HTTP request/response pair
// captured by the local proxy or sniffed from a plaintext TCP flow. HTTPS/TLS
// bodies are never decrypted into this structure.
type HTTPExchange struct {
	FlowID            uint64
	Scheme            string
	Method            string
	Host              string
	Path              string
	URL               string
	Proto             string
	RequestHeaders    []HTTPHeader
	RequestBody       []byte
	RequestTruncated  bool
	StatusCode        int
	StatusText        string
	ResponseHeaders   []HTTPHeader
	ResponseBody      []byte
	ResponseTruncated bool
}

// Clone returns an independent deep copy of HTTPExchange.
func (e *HTTPExchange) Clone() *HTTPExchange {
	if e == nil {
		return nil
	}
	cp := *e
	if len(e.RequestHeaders) > 0 {
		cp.RequestHeaders = append([]HTTPHeader(nil), e.RequestHeaders...)
	}
	if len(e.ResponseHeaders) > 0 {
		cp.ResponseHeaders = append([]HTTPHeader(nil), e.ResponseHeaders...)
	}
	if len(e.RequestBody) > 0 {
		cp.RequestBody = append([]byte(nil), e.RequestBody...)
	}
	if len(e.ResponseBody) > 0 {
		cp.ResponseBody = append([]byte(nil), e.ResponseBody...)
	}
	return &cp
}

// PacketFilter restricts packet queries by flow, endpoint, sniffed protocol,
// direction, or text match.
type PacketFilter struct {
	FlowID    uint64
	Endpoint  string
	AppProto  AppProto
	Direction PacketDirection
	Query     string
	Limit     int
}

// PacketView is a parsed, UI-ready breakdown of one PacketRecord including
// IPv4/TCP/UDP header fields and formatted Hex+ASCII dumps.
type PacketView struct {
	Seq           uint64
	Timestamp     time.Time
	Direction     PacketDirection
	Src           string
	Dst           string
	L4Proto       Protocol
	AppProto      AppProto
	TotalLen      int
	CapturedLen   int
	HasIPv4       bool
	IPVersion     uint8
	IPIHL         uint8
	IPTTL         uint8
	IPProto       uint8
	IPTotalLen    uint16
	IPID          uint16
	IPSrc         string
	IPDst         string
	HasTCP        bool
	TCPSrcPort    uint16
	TCPDstPort    uint16
	TCPSeq        uint32
	TCPAck        uint32
	TCPFlags      uint8
	TCPFlagsText  string
	TCPWindow     uint16
	HasUDP        bool
	UDPSrcPort    uint16
	UDPDstPort    uint16
	UDPLen        uint16
	PayloadOffset int
	PayloadLen    int
	Sniff         *SniffInfo
	RawHex        string
	PayloadHex    string
	PayloadText   string
}

// CaptureArchive represents an offline capture loaded from a .pcap file or from
// local capture history.
type CaptureArchive struct {
	Name       string
	SourcePath string
	CreatedAt  time.Time
	LinkType   uint32
	Records    []Record
	Packets    []PacketRecord
	Exchanges  map[uint64]*HTTPExchange
	TotalBytes int64
	Truncated  bool
}

// HistoryEntry describes one locally stored capture archive in the application
// config directory (never inside a Git project workspace).
type HistoryEntry struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	CreatedAt   time.Time `json:"created_at"`
	Mode        Mode      `json:"mode"`
	Scope       string    `json:"scope"`
	FlowCount   int       `json:"flow_count"`
	PacketCount int       `json:"packet_count"`
	FileSize    int64     `json:"file_size"`
	PCAPPath    string    `json:"pcap_path"`
	Source      string    `json:"source"` // "saved", "exported", "imported"
}

// HistoryStore persists bounded local capture archives outside project folders.
type HistoryStore interface {
	Dir() string
	List() ([]HistoryEntry, error)
	Save(name string, mode Mode, scope, source string, records []Record, packets []PacketRecord) (HistoryEntry, error)
	ImportFile(name, srcPath, source string) (HistoryEntry, error)
	Load(id string) (*CaptureArchive, HistoryEntry, error)
	Rename(id, newName string) (HistoryEntry, error)
	Delete(id string) error
}
