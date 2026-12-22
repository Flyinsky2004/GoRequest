package desktop

import (
	"context"
	"errors"
	"runtime"
	"strings"

	"gorequest/internal/capture"
)

// gr53CaptureMessages holds every user-visible string for the GR53 capture
// workspace in one interface language. All errors are mapped from fixed
// capture/context sentinel errors so raw OS, helper, or network diagnostics are
// never displayed.
type gr53CaptureMessages struct {
	MenuLabel  string
	Title      string
	CaptureTab string
	TreeTab    string

	// macOS TUN service registration, separate from the capture session.
	HelperTitle         string
	InstallHelper       string
	RefreshHelper       string
	OpenSettings        string
	HelperChecking      string
	HelperInstalling    string
	HelperOpening       string
	HelperLegacy        string
	HelperUntrusted     string
	HelperMisplaced     string
	HelperMissing       string
	HelperLocalInstall  string
	HelperLocalPending  string
	HelperLocalInactive string
	HelperNotRegistered string
	HelperNeedsApproval string
	HelperEnabled       string
	HelperUnavailable   string
	HelperSteps         string
	HelperFailed        string

	// Actions
	Start           string
	Stop            string
	Clear           string
	CopyAddr        string
	ClearFilter     string
	CopyDiagnostics string

	// Diagnostics copy feedback (never raw error or address text)
	CopyDiagSuccess string
	CopyDiagFailed  string

	// States
	StateIdle     string
	StateStarting string
	StateRunning  string
	StateStopping string
	StateStopped  string
	StateFailed   string

	// Configuration fields
	ModeLabel                string
	ModeProxy                string
	ModeTUN                  string
	ModePassive              string
	ListenPortLabel          string
	ListenPortPlaceholder    string
	ListenLoopbackPrefix     string
	TargetIPv4Label          string
	TargetIPv4Placeholder    string
	ScopeLabel               string
	ScopeSingleLabel         string
	ScopeAllPublicLabel      string
	TUNTargetAllPublicHint   string
	PassiveInterfaceLabel    string
	PassiveInterfaceNone     string
	PassiveRefresh           string
	SelectInterface          string
	PassiveInterfaceHint     string
	PassiveInterfaceIPv4Fmt  string
	PassiveTargetLabel       string
	PassiveTargetPlaceholder string
	PassiveTargetHint        string
	ExitLabel                string
	ExitDirect               string
	ExitHTTPProxy            string
	ExitSOCKS5               string
	UpstreamLabel            string
	UpstreamProxyHolder      string
	UpstreamTUNHolder        string
	ConfigFrozenHint         string

	// Active address / target summary
	ListenAddrActiveFmt string
	ListenAddrIdle      string
	TUNTargetActiveFmt  string
	TUNTargetUnset      string

	// Scope, permissions & boundary notices
	ScopeTitle                   string
	ScopeCommonNotice            string
	ScopeProxyNotice             string
	ScopeTUNNotice               string
	ScopeTUNAllPublicNotice      string
	ScopePassiveNotice           string
	ScopePassivePlatformNotice   string
	ScopeAllPublicUDPProxyNotice string
	ScopeHTTPSNotice             string
	ScopeUpstreamNotice          string
	ScopeTUNUDPProxyNotice       string
	StopTimeoutNotice            string
	CleanupFailedNotice          string

	// Results section
	ResultsTitle       string
	ActiveTag          string
	FilterPlaceholder  string
	ActiveFlowsFmt     string
	RecordsSummaryFmt  string
	FilteredSummaryFmt string
	RenderCapFmt       string
	NoRecords          string
	NoMatchingRecords  string
	ResultOK           string
	ResultHTTPFmt      string
	ResultHTTPWithErr  string
	TimeUnknown        string
	TargetEmpty        string
	UpPrefix           string
	DownPrefix         string
	ExitTagPrefix      string

	// GR59 application-protocol badges & filter
	AppFilterLabel string
	AppAll         string
	AppHTTP        string
	AppHTTPS       string
	AppQUIC        string
	AppDNS         string
	AppSSH         string
	AppTCP         string
	AppUDP         string

	// GR59 PCAP export/open and local capture history
	ExportPCAP            string
	OpenPCAP              string
	SaveHistory           string
	HistoryButton         string
	HistoryPanelTitle     string
	HistoryNote           string
	HistoryEmpty          string
	HistoryLoadFailed     string
	HistoryActionFailed   string
	HistoryOpen           string
	HistoryRename         string
	HistoryDelete         string
	HistoryRenameConfirm  string
	HistoryRenameCancel   string
	HistoryRenameEmpty    string
	HistoryModeProxy      string
	HistoryModeTUN        string
	HistoryModePassive    string
	HistoryScopeLoopback  string
	HistoryScopeInterface string
	HistoryEntryMetaFmt   string
	ExportPCAPSuccessFmt  string
	ExportPCAPFailed      string
	OpenPCAPSuccessFmt    string
	OpenPCAPFailed        string
	SaveHistorySuccessFmt string
	SaveHistoryFailed     string
	OfflineBadge          string
	OfflineBannerFmt      string
	OfflineEmpty          string
	BackToLive            string

	// GR59 flow/packet inspection panel
	InspectTitle              string
	InspectClose              string
	InspectPacketsTitle       string
	InspectPacketsSummaryFmt  string
	InspectSearchPlaceholder  string
	InspectNoPackets          string
	InspectNoPacketsEncrypted string
	InspectTabOverview        string
	InspectTabHex             string
	InspectTabHTTP            string
	InspectNoHTTP             string
	InspectIPv4Title          string
	InspectTCPTitle           string
	InspectUDPTitle           string
	InspectSniffTitle         string
	InspectSniffNone          string
	InspectHexRaw             string
	InspectHexPayload         string
	InspectHexText            string
	InspectCopyHex            string
	InspectHexEmpty           string
	InspectHTTPTitle          string
	InspectRequestLine        string
	InspectRequestHeaders     string
	InspectRequestBody        string
	InspectResponseStatus     string
	InspectResponseHeaders    string
	InspectResponseBody       string
	InspectBodyTruncatedFmt   string
	InspectOpenInRequests     string
	InspectOpenDraftTitleFmt  string
	InspectOpenNoProject      string
	InspectOpenDraftStatus    string

	// GR60 capture settings, auto-save, copy actions and IP geolocation.
	SettingsLabel       string
	SettingsTitle       string
	AutoSaveLabel       string
	AutoSaveHint        string
	AutoSaveSuccessFmt  string
	AutoSaveFailed      string
	InspectDefaultLabel string
	InspectDockLabel    string
	InspectModalLabel   string
	WindowsTrustNotice  string

	GeoTitle            string
	GeoVersionFmt       string
	GeoMissing          string
	GeoLoading          string
	GeoReadyFmt         string
	GeoLoadFailed       string
	GeoDownload         string
	GeoDownloading      string
	GeoCancelDownload   string
	GeoDownloadFailed   string
	GeoDownloadSuccess  string
	GeoNoDirectory      string
	GeoAttribution      string
	GeoLicense          string
	GeoSourceLabel      string
	GeoDestinationLabel string

	InspectOpenLarge    string
	InspectDockBelow    string
	InspectCopyTarget   string
	InspectCopyRecord   string
	InspectCopyRequest  string
	InspectCopyResponse string
	InspectCopyValue    string
	InspectCopyText     string
	CopyFailed          string

	// Fixed sentinel error localizations (never raw err.Error())
	ErrMode              string
	ErrListen            string
	ErrTarget            string
	ErrExit              string
	ErrUpstream          string
	ErrLoop              string
	PassivePermission    string
	PassiveComponent     string
	PassiveDevice        string
	PassiveCleanup       string
	ErrInterface         string
	ErrProxyUnavailable  string
	ErrStackUnavailable  string
	ErrDeviceUnavailable string
	ErrHelperTimeout     string
	ErrPermission        string
	ErrConflict          string
	ErrComponent         string
	ErrCleanup           string
	ErrService           string
	ErrStopTimeout       string
	ErrBusy              string
	ErrUDPBlocked        string
	ErrDial              string
	ErrTransfer          string
	ErrCanceled          string
	ErrDeadlineExceeded  string
	ErrUnknown           string

	// Compact result-row error tags
	RowErrTarget   string
	RowErrLoop     string
	RowErrBusy     string
	RowErrUDPBlock string
	RowErrDial     string
	RowErrTransfer string
	RowErrCanceled string
	RowErrTimeout  string
	RowErrUnknown  string
}

// Keep service registration guidance separate from Windows device startup.
func gr53TUNText(mac, other string) string {
	if runtime.GOOS == "darwin" {
		return mac
	}
	return other
}

var gr53CaptureMessagesEn = gr53CaptureMessages{
	MenuLabel:  "Traffic Capture…",
	Title:      "Traffic Capture",
	CaptureTab: "Capture",
	TreeTab:    "Files",

	HelperTitle:         "macOS TUN Helper",
	InstallHelper:       "Install Helper",
	RefreshHelper:       "Refresh Status",
	OpenSettings:        "Open System Settings",
	HelperChecking:      "Checking Helper status…",
	HelperInstalling:    "Preparing Helper installation…",
	HelperOpening:       "Opening System Settings…",
	HelperLegacy:        "On macOS 12, an administrator must deploy and preauthorize the signed Helper. In-app installation requires macOS 13 or later.",
	HelperUntrusted:     "Could not verify this build. Install a complete, current version from a trusted source or use Local Proxy.",
	HelperMisplaced:     "Move the complete app to the Applications folder, then reopen it.",
	HelperMissing:       "Helper components are missing. Reinstall the complete signed app or use Local Proxy.",
	HelperLocalInstall:  "Local build. Install Helper opens an unsigned package in macOS Installer. Only approve a trusted build. The system service is tied to this account and build. Reinstall after updates.",
	HelperLocalInactive: "Helper is installed but unavailable. Check background permissions, then refresh or reinstall.",
	HelperLocalPending:  "Finish or cancel in macOS Installer, close it, then refresh here. Approval may also be needed in Login Items.",
	HelperNotRegistered: "The Helper is not installed. Choose Install Helper, then approve it if macOS asks.",
	HelperNeedsApproval: "The Helper is registered and awaits your approval.",
	HelperEnabled:       "The Helper is installed and enabled. Check the session status to see whether TUN is running.",
	HelperUnavailable:   "Helper status unavailable. Refresh to retry or use Local Proxy.",
	HelperSteps:         "In System Settings → General → Login Items & Extensions, allow GoRequest to run in the background. Return here and refresh the status.",
	HelperFailed:        "The Helper action failed. Check permissions and refresh the status.",

	Start:           "Start",
	Stop:            "Stop",
	Clear:           "Clear",
	CopyAddr:        "Copy Address",
	ClearFilter:     "Reset",
	CopyDiagnostics: "Copy Diagnostics",

	CopyDiagSuccess: "Diagnostics copied to clipboard.",
	CopyDiagFailed:  "Could not copy diagnostics. Try again or check clipboard access.",

	StateIdle:     "Idle",
	StateStarting: "Starting…",
	StateRunning:  "Running",
	StateStopping: "Stopping…",
	StateStopped:  "Stopped",
	StateFailed:   "Failed",

	ModeLabel:                "Capture Mode",
	ModeProxy:                "Local Proxy",
	ModeTUN:                  "TUN (IPv4)",
	ModePassive:              "Interface (Passive)",
	ListenPortLabel:          "Listen Port (1–65535)",
	ListenPortPlaceholder:    "8080",
	ListenLoopbackPrefix:     "127.0.0.1:",
	TargetIPv4Label:          "Target IPv4 (single host)",
	TargetIPv4Placeholder:    "192.0.2.10",
	ScopeLabel:               "TUN Scope",
	ScopeSingleLabel:         "Single IPv4",
	ScopeAllPublicLabel:      "All Public IPv4",
	TUNTargetAllPublicHint:   "All public IPv4 destinations are captured; the single-target field is hidden in this scope.",
	PassiveInterfaceLabel:    "Capture Interface",
	PassiveInterfaceNone:     "No interface with an IPv4 address is available. Connect Ethernet or Wi-Fi, then refresh.",
	PassiveRefresh:           "Refresh Interfaces",
	SelectInterface:          "Select interface",
	PassiveInterfaceHint:     "Select the interface whose local IPv4 traffic should be observed.",
	PassiveInterfaceIPv4Fmt:  "Local IPv4: %s",
	PassiveTargetLabel:       "Target IPv4 (optional)",
	PassiveTargetPlaceholder: "192.168.1.20",
	PassiveTargetHint:        "Leave empty to observe every remote peer of this interface, including LAN hosts and the gateway.",
	ExitLabel:                "Egress",
	ExitDirect:               "Direct",
	ExitHTTPProxy:            "HTTP Proxy",
	ExitSOCKS5:               "SOCKS5",
	UpstreamLabel:            "Upstream Proxy (host:port)",
	UpstreamProxyHolder:      "127.0.0.1:3128",
	UpstreamTUNHolder:        "192.0.2.2:1080",
	ConfigFrozenHint:         "Configuration is locked while active. Stop the session to change mode or egress.",

	ListenAddrActiveFmt: "Listening on %s",
	ListenAddrIdle:      "Not listening (binds 127.0.0.1:<port> only while Running).",
	TUNTargetActiveFmt:  "Scoped single IPv4 target: %s",
	TUNTargetUnset:      "Enter a single unicast IPv4 target before starting TUN.",

	ScopeTitle:        "Scope & Permissions",
	ScopeCommonNotice: "System proxy, DNS, and default route stay unchanged. The desktop GUI runs without administrator privileges and never installs a root CA or collects credentials.",
	ScopeProxyNotice:  "Local proxy listens on 127.0.0.1 only. Configure target clients explicitly to use the active listening address.",
	ScopeTUNNotice: gr53TUNText(
		"TUN routes one IPv4 address. UDP requires Direct. Only the signed Helper manages the device and route.",
		"TUN routes one IPv4 address. UDP requires Direct. On Windows, starting TUN requires signed components and may prompt for UAC approval.",
	),
	ScopeTUNAllPublicNotice:      "All-public IPv4 capture splits non-conflicting public prefixes for this host's public IPv4 traffic and keeps the original default route. Loopback, LAN, gateway, and upstream traffic stay outside the capture. IPv4 only; IPv6 is not captured.",
	ScopePassiveNotice:           "Interface mode observes local IPv4 TCP/UDP on the selected interface only. It never changes routes, proxy, DNS or packet contents. Both directions and connections already in progress are visible; traffic is not reassembled and HTTPS/QUIC is never decrypted. The optional target may be a private address or the gateway.",
	ScopePassivePlatformNotice:   "macOS opens the interface through the signed Helper; Windows requires the official Npcap driver installed separately. Driver-missing and permission failures are reported separately.",
	ScopeAllPublicUDPProxyNotice: "With HTTP Proxy or SOCKS5 egress, system DNS resolvers bypass the TUN routes automatically; non-DNS UDP traffic is still explicitly blocked and logged.",
	ScopeHTTPSNotice:             "HTTPS CONNECT tunnels record metadata only — no HTTPS decryption, no root certificate, and no request or response body.",
	ScopeUpstreamNotice:          "When HTTP Proxy or SOCKS5 egress is selected, upstream failures return an error and never fall back to Direct.",
	ScopeTUNUDPProxyNotice:       "UDP requires Direct egress: under HTTP Proxy or SOCKS5 egress, TUN UDP packets to the target are explicitly blocked and logged.",
	StopTimeoutNotice:            "Cleanup is still pending after 5 s. Keep waiting while the session exits; do not assume routes are restored yet.",
	CleanupFailedNotice:          "Capture cleanup failed. System routes or device state may not be fully restored — inspect your host routing table manually.",

	ResultsTitle:       "Captured Traffic",
	ActiveTag:          "Active",
	FilterPlaceholder:  "Filter by target, path, method or status…",
	ActiveFlowsFmt:     "Active flows: %d",
	RecordsSummaryFmt:  "Records: %d / %d",
	FilteredSummaryFmt: "Matched: %d",
	RenderCapFmt:       "Showing newest %d of %d matching records (memory cap %d). Filter by target to narrow.",
	NoRecords:          "No traffic records yet. Records stay in memory only and are not persisted.",
	NoMatchingRecords:  "No records match the current target filter.",
	ResultOK:           "OK",
	ResultHTTPFmt:      "HTTP %d",
	ResultHTTPWithErr:  "HTTP %d · %s",
	TimeUnknown:        "—",
	TargetEmpty:        "(rejected target)",
	UpPrefix:           "↑",
	DownPrefix:         "↓",
	ExitTagPrefix:      "Exit: ",

	AppFilterLabel: "Protocol",
	AppAll:         "All",
	AppHTTP:        "HTTP",
	AppHTTPS:       "HTTPS",
	AppQUIC:        "QUIC",
	AppDNS:         "DNS",
	AppSSH:         "SSH",
	AppTCP:         "TCP",
	AppUDP:         "UDP",

	ExportPCAP:            "Export PCAP",
	OpenPCAP:              "Open PCAP",
	SaveHistory:           "Save to History",
	HistoryButton:         "History",
	HistoryPanelTitle:     "Capture History",
	HistoryNote:           "History is stored in this app's local config directory, never inside your project or Git repository.",
	HistoryEmpty:          "No saved captures yet. Exporting or saving a capture adds it here.",
	HistoryLoadFailed:     "Could not read local capture history.",
	HistoryActionFailed:   "The history action failed. Try again.",
	HistoryOpen:           "Open archive",
	HistoryRename:         "Rename",
	HistoryDelete:         "Delete",
	HistoryRenameConfirm:  "Confirm",
	HistoryRenameCancel:   "Cancel",
	HistoryRenameEmpty:    "Enter a name first.",
	HistoryModeProxy:      "Local proxy",
	HistoryModeTUN:        "TUN",
	HistoryModePassive:    "Interface",
	HistoryScopeLoopback:  "loopback",
	HistoryScopeInterface: "passive",
	HistoryEntryMetaFmt:   "%s · %s (%s) · %d flows · %d packets · %s",
	ExportPCAPSuccessFmt:  "Exported %d packets to PCAP.",
	ExportPCAPFailed:      "Could not export the PCAP file.",
	OpenPCAPSuccessFmt:    "Opened %s for offline browsing.",
	OpenPCAPFailed:        "Could not open the PCAP file. Choose a valid .pcap or .cap capture.",
	SaveHistorySuccessFmt: "Saved %d packets to local history.",
	SaveHistoryFailed:     "Could not save the capture to local history.",
	OfflineBadge:          "Offline archive",
	OfflineBannerFmt:      "%s · %d flows · %d packets",
	OfflineEmpty:          "This offline archive contains no flow records.",
	BackToLive:            "Back to Live",

	InspectTitle:              "Flow details",
	InspectClose:              "Close",
	InspectPacketsTitle:       "Packets",
	InspectPacketsSummaryFmt:  "%d packets",
	InspectSearchPlaceholder:  "Filter packets by summary, flags, or endpoint…",
	InspectNoPackets:          "No packets captured for this flow yet. The session buffers packets only after traffic starts.",
	InspectNoPacketsEncrypted: "No packets captured for this flow. Encrypted HTTPS/QUIC traffic exposes only handshake and ciphertext metadata.",
	InspectTabOverview:        "Overview",
	InspectTabHex:             "Hex / ASCII",
	InspectTabHTTP:            "HTTP",
	InspectNoHTTP:             "No plaintext HTTP exchange was captured. HTTPS and QUIC payloads are never decrypted.",
	InspectIPv4Title:          "IPv4",
	InspectTCPTitle:           "TCP",
	InspectUDPTitle:           "UDP",
	InspectSniffTitle:         "Protocol sniffing",
	InspectSniffNone:          "No application protocol was sniffed for this flow.",
	InspectHexRaw:             "Raw",
	InspectHexPayload:         "Payload",
	InspectHexText:            "Text",
	InspectCopyHex:            "Copy Hex",
	InspectHexEmpty:           "No bytes were captured for this packet.",
	InspectHTTPTitle:          "Plain HTTP exchange",
	InspectRequestLine:        "Request line",
	InspectRequestHeaders:     "Request headers",
	InspectRequestBody:        "Request body",
	InspectResponseStatus:     "Response status",
	InspectResponseHeaders:    "Response headers",
	InspectResponseBody:       "Response body",
	InspectBodyTruncatedFmt:   "Body truncated at %s.",
	InspectOpenInRequests:     "Open in Requests",
	InspectOpenDraftTitleFmt:  "HTTP %s",
	InspectOpenNoProject:      "Open a project before creating a request draft.",
	InspectOpenDraftStatus:    "Opened an unsaved request draft.",

	SettingsLabel:       "Settings",
	SettingsTitle:       "Capture Settings",
	AutoSaveLabel:       "Auto-save capture records",
	AutoSaveHint:        "Saves the final raw packets to local history when the session stops. PCAP data may contain plaintext payloads, credentials, or tokens; files stay on this machine.",
	AutoSaveSuccessFmt:  "Saved %d packets to local history automatically.",
	AutoSaveFailed:      "Automatic save failed. Use Save to History to retry.",
	InspectDefaultLabel: "Flow details",
	InspectDockLabel:    "Dock below",
	InspectModalLabel:   "Large window",
	WindowsTrustNotice:  "Windows TUN uses only the Wintun DLL that ships with and is verified by this same build (paired installer or portable package). Official Wintun components are required. GoRequest runs as a standard user; starting TUN may show a UAC prompt. Not every downloaded build is trusted: use only a complete signed installer or portable package from this project.",

	GeoTitle:            "IP Geolocation",
	GeoVersionFmt:       "DB-IP Lite %s",
	GeoMissing:          "No local IP database. Click Download to fetch the pinned DB-IP Lite database; nothing is downloaded until you click.",
	GeoLoading:          "Loading the local IP database…",
	GeoReadyFmt:         "Ready. Lookups run in memory and never use DNS.",
	GeoLoadFailed:       "The local IP database could not be loaded. Download a verified copy to retry.",
	GeoDownload:         "Download IP Database",
	GeoDownloading:      "Downloading the IP database…",
	GeoCancelDownload:   "Cancel Download",
	GeoDownloadFailed:   "IP database download failed. Check the network and retry.",
	GeoDownloadSuccess:  "IP database installed. Countries and continents update immediately.",
	GeoNoDirectory:      "No writable user config directory is available, so the IP database cannot be stored. Locations stay unavailable.",
	GeoAttribution:      "IP Geolocation by DB-IP",
	GeoLicense:          "https://db-ip.com/ · CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)",
	GeoSourceLabel:      "Geo Src",
	GeoDestinationLabel: "Geo Dst",

	InspectOpenLarge:    "Open in Large Window",
	InspectDockBelow:    "Dock Below",
	InspectCopyTarget:   "Copy Target",
	InspectCopyRecord:   "Copy Record",
	InspectCopyRequest:  "Copy Request",
	InspectCopyResponse: "Copy Response",
	InspectCopyValue:    "Copy",
	InspectCopyText:     "Copy Text",
	CopyFailed:          "Nothing was copied. Check clipboard access and try again.",

	ErrMode:     "Invalid capture mode.",
	ErrListen:   "Invalid local proxy port. Enter an integer from 1 to 65535 without leading zeros.",
	ErrTarget:   "Invalid target IPv4. Enter a single global or private unicast IPv4 address (loopback, link-local, 0/8, and 240/4 are rejected).",
	ErrExit:     "Invalid egress selection.",
	ErrUpstream: "Invalid upstream proxy address. Use host:port without URL scheme, userinfo, zone, or trailing dot (TUN requires an IPv4 literal).",
	ErrLoop:     "Blocked capture loop: upstream cannot point back to the local proxy listener or the TUN target IPv4.",
	PassivePermission: gr53TUNText(
		"Interface capture requires permission. Check Helper approval in System Settings.",
		"Access to the interface was denied. Check Npcap capture permissions.",
	),
	PassiveComponent: gr53TUNText(
		"Interface capture requires a compatible Helper. Install the Helper from this version of GoRequest.",
		"Npcap is missing or incompatible. Install the official Npcap driver for your system.",
	),
	PassiveDevice:        "Cannot open this interface. Check the connection and refresh the interface list.",
	PassiveCleanup:       "GoRequest could not confirm that the capture device was released. Restart GoRequest before trying again.",
	ErrInterface:         "Select a valid network interface with an IPv4 address. Only interface mode may carry an interface selection.",
	ErrProxyUnavailable:  "Local proxy capture backend is not available in this build or failed to bind.",
	ErrStackUnavailable:  "TUN user-space network stack is not available in this build or failed to start.",
	ErrHelperTimeout:     "The macOS TUN Helper did not respond. Check background permissions and refresh Helper status. If needed, reinstall the Helper from the latest app.",
	ErrDeviceUnavailable: "TUN device backend is not available on this platform or failed to open.",
	ErrPermission: gr53TUNText(
		"TUN authorization failed. Check the Helper status or switch to Local Proxy.",
		"System authorization was denied or insufficient permissions to start TUN capture.",
	),
	ErrConflict: "Route or local address conflict detected; existing system configuration was preserved.",
	ErrComponent: gr53TUNText(
		"Cannot verify the TUN helper. Ask an administrator to install a trusted, signed build or use Local Proxy.",
		"Required platform capture component is missing or incompatible.",
	),
	ErrCleanup:          "Cleanup failed while stopping capture. Inspect system routes manually before retrying.",
	ErrService:          "Capture service terminated unexpectedly.",
	ErrStopTimeout:      "Capture cleanup is still in progress after 5 s; continuing to watch session exit.",
	ErrBusy:             "Active flow limit reached (max 128 concurrent flows).",
	ErrUDPBlocked:       "UDP traffic blocked: UDP is supported on Direct egress only.",
	ErrDial:             "Outbound or upstream connection failed (no fallback to Direct).",
	ErrTransfer:         "Traffic transfer failed.",
	ErrCanceled:         "Capture operation was canceled.",
	ErrDeadlineExceeded: "Capture operation timed out.",
	ErrUnknown:          "Capture operation failed.",

	RowErrTarget:   "Invalid target",
	RowErrLoop:     "Loop blocked",
	RowErrBusy:     "Flow limit",
	RowErrUDPBlock: "UDP blocked",
	RowErrDial:     "Dial failed",
	RowErrTransfer: "Transfer failed",
	RowErrCanceled: "Canceled",
	RowErrTimeout:  "Timed out",
	RowErrUnknown:  "Error",
}

var gr53CaptureMessagesZh = gr53CaptureMessages{
	MenuLabel:  "抓包与出口…",
	Title:      "抓包与出口",
	CaptureTab: "抓包",
	TreeTab:    "文件",

	HelperTitle:         "macOS TUN Helper",
	InstallHelper:       "安装 Helper",
	RefreshHelper:       "刷新状态",
	OpenSettings:        "打开系统设置",
	HelperChecking:      "正在检查 Helper 状态…",
	HelperInstalling:    "正在准备安装 Helper…",
	HelperOpening:       "正在打开系统设置…",
	HelperLegacy:        "macOS 12 需要管理员预先部署并授权签名 Helper。应用内安装需要 macOS 13 或更高版本。",
	HelperUntrusted:     "无法验证此版本。请从可信来源安装最新版完整应用，或切换到本机代理。",
	HelperMisplaced:     "请将完整应用移至“应用程序”文件夹后重新打开。",
	HelperMissing:       "缺少 Helper 组件。请重新安装完整签名版，或切换到本机代理。",
	HelperLocalInstall:  "临时签名版。点击「安装 Helper」会在 macOS 安装器中打开未签名的安装包。仅在信任来源时授权安装系统服务。授权绑定当前账户和版本，更新后需重新安装。",
	HelperLocalInactive: "Helper 已安装，服务尚未就绪。请检查后台运行权限，刷新状态或重新安装。",
	HelperLocalPending:  "请在 macOS 安装器中完成或取消安装，关闭安装器后刷新状态。如系统提示，请在登录项中允许后台运行。",
	HelperNotRegistered: "尚未安装。点击“安装 Helper”，如系统要求审批，请按提示操作。",
	HelperNeedsApproval: "Helper 已注册，等待你在系统设置中批准。",
	HelperEnabled:       "Helper 已安装并启用。TUN 是否已启动请查看会话状态。",
	HelperUnavailable:   "暂时无法确认 Helper 状态。请刷新重试，或切换到本机代理。",
	HelperSteps:         "前往“系统设置 → 通用 → 登录项与扩展”，在“允许在后台运行”中启用 GoRequest。返回此处后点击“刷新状态”。",
	HelperFailed:        "Helper 操作失败，请检查权限后刷新状态。",

	Start:           "开始",
	Stop:            "停止",
	Clear:           "清空",
	CopyAddr:        "复制地址",
	ClearFilter:     "重置",
	CopyDiagnostics: "复制诊断信息",

	CopyDiagSuccess: "诊断信息已复制到剪贴板。",
	CopyDiagFailed:  "复制诊断信息失败，请重试或检查剪贴板权限。",

	StateIdle:     "未启动",
	StateStarting: "启动中…",
	StateRunning:  "运行中",
	StateStopping: "停止中…",
	StateStopped:  "已停止",
	StateFailed:   "失败",

	ModeLabel:                "接入模式",
	ModeProxy:                "本机代理",
	ModeTUN:                  "TUN (IPv4)",
	ModePassive:              "网卡（被动）",
	ListenPortLabel:          "监听端口 (1–65535)",
	ListenPortPlaceholder:    "8080",
	ListenLoopbackPrefix:     "127.0.0.1:",
	TargetIPv4Label:          "目标 IPv4（单个主机）",
	TargetIPv4Placeholder:    "192.0.2.10",
	ScopeLabel:               "TUN 范围",
	ScopeSingleLabel:         "单个 IPv4",
	ScopeAllPublicLabel:      "全部公网 IPv4",
	TUNTargetAllPublicHint:   "当前范围捕获全部公网 IPv4 目标，单目标输入已隐藏。",
	PassiveInterfaceLabel:    "抓包网卡",
	PassiveInterfaceNone:     "没有可用的 IPv4 网卡。请连接以太网或 Wi-Fi 后刷新。",
	PassiveRefresh:           "刷新网卡",
	SelectInterface:          "选择网卡",
	PassiveInterfaceHint:     "选择要观察其本机 IPv4 流量的网卡。",
	PassiveInterfaceIPv4Fmt:  "本机 IPv4：%s",
	PassiveTargetLabel:       "目标 IPv4（可选）",
	PassiveTargetPlaceholder: "192.168.1.20",
	PassiveTargetHint:        "留空时观察该网卡上的全部对端，包括局域网主机和网关。",
	ExitLabel:                "出口方式",
	ExitDirect:               "直连",
	ExitHTTPProxy:            "HTTP 代理",
	ExitSOCKS5:               "SOCKS5",
	UpstreamLabel:            "上游代理地址 (host:port)",
	UpstreamProxyHolder:      "127.0.0.1:3128",
	UpstreamTUNHolder:        "192.0.2.2:1080",
	ConfigFrozenHint:         "会话活动期间已冻结配置，请先显式停止后再切换模式或出口。",

	ListenAddrActiveFmt: "实际监听地址：%s",
	ListenAddrIdle:      "未监听（仅运行中绑定 127.0.0.1:<端口>）。",
	TUNTargetActiveFmt:  "当前单个 IPv4 目标：%s",
	TUNTargetUnset:      "启动 TUN 前请填写单个单播 IPv4 目标地址。",

	ScopeTitle:        "作用范围与权限说明",
	ScopeCommonNotice: "系统代理、DNS 与默认路由保持原样；桌面端以普通权限运行，不安装系统根证书，也不采集凭据。",
	ScopeProxyNotice:  "代理模式仅监听本机 127.0.0.1，请将目标客户端显式指向当前实际监听地址。",
	ScopeTUNNotice: gr53TUNText(
		"TUN 仅接管一个 IPv4 地址，UDP 仅支持直连。设备与路由由签名 Helper 管理。",
		"TUN 仅接管一个 IPv4 地址，UDP 仅支持直连。Windows 需要签名组件，启动时可能弹出 UAC 授权提示。",
	),
	ScopeTUNAllPublicNotice:      "全部公网 IPv4 范围通过无冲突公网前缀分流捕获本机全部公网 IPv4 流量，保留原默认路由；回环、局域网、网关与上游地址不进入抓包。仅覆盖 IPv4，不含 IPv6。",
	ScopePassiveNotice:           "网卡模式仅旁路观察所选网卡上的本机 IPv4 TCP/UDP，不修改路由、系统代理、DNS，也不改写数据包。双向流量与连接中途打开都能看到；不做重组保证，HTTPS 与 QUIC 不解密。目标过滤为可选，允许私网地址或网关。",
	ScopePassivePlatformNotice:   "macOS 通过签名 Helper 打开网卡；Windows 需另行安装官方 Npcap 驱动。驱动缺失与权限不足会分别报错。",
	ScopeAllPublicUDPProxyNotice: "选择 HTTP 代理或 SOCKS5 出口时，本机系统 DNS 自动绕过 TUN 路由；非 DNS 的 UDP 流量仍会被显式阻断并记录。",
	ScopeHTTPSNotice:             "HTTPS 隧道（CONNECT）仅记录连接元数据，不解密 HTTPS，不包含请求或响应正文。",
	ScopeUpstreamNotice:          "选择 HTTP 代理或 SOCKS5 出口时，指定上游不可用将直接失败，禁止静默降级为直连。",
	ScopeTUNUDPProxyNotice:       "当前 TUN 模式使用代理出口：UDP 仅支持直连，发往目标的 UDP 流量将被显式阻断并记录。",
	StopTimeoutNotice:            "停止清理已超过 5 秒仍在进行中，将继续等待会话退出；尚未确认路由已恢复。",
	CleanupFailedNotice:          "停止清理失败：系统路由或虚拟网卡状态可能未完全恢复，请手动核查本机路由表，切勿视为已恢复。",

	ResultsTitle:       "抓包记录",
	ActiveTag:          "进行中",
	FilterPlaceholder:  "按目标、路径、方法或状态过滤…",
	ActiveFlowsFmt:     "活动流：%d",
	RecordsSummaryFmt:  "记录：%d / %d",
	FilteredSummaryFmt: "匹配：%d",
	RenderCapFmt:       "仅渲染最新 %d / %d 条匹配记录（内存上限 %d），可按目标过滤缩小范围。",
	NoRecords:          "暂无抓包记录。记录仅驻内存，不写入项目或本地文件。",
	NoMatchingRecords:  "没有匹配当前目标过滤条件的记录。",
	ResultOK:           "成功",
	ResultHTTPFmt:      "HTTP %d",
	ResultHTTPWithErr:  "HTTP %d · %s",
	TimeUnknown:        "—",
	TargetEmpty:        "（已拒绝目标）",
	UpPrefix:           "↑",
	DownPrefix:         "↓",
	ExitTagPrefix:      "出口：",

	AppFilterLabel: "协议",
	AppAll:         "全部",
	AppHTTP:        "HTTP",
	AppHTTPS:       "HTTPS",
	AppQUIC:        "QUIC",
	AppDNS:         "DNS",
	AppSSH:         "SSH",
	AppTCP:         "TCP",
	AppUDP:         "UDP",

	ExportPCAP:            "导出 PCAP",
	OpenPCAP:              "打开 PCAP",
	SaveHistory:           "保存到历史",
	HistoryButton:         "历史记录",
	HistoryPanelTitle:     "抓包历史",
	HistoryNote:           "历史记录保存在本机应用配置目录，不写入项目目录或 Git 仓库。",
	HistoryEmpty:          "暂无已保存的抓包。导出或保存抓包后会出现在这里。",
	HistoryLoadFailed:     "无法读取本地抓包历史。",
	HistoryActionFailed:   "历史记录操作失败，请重试。",
	HistoryOpen:           "打开归档",
	HistoryRename:         "重命名",
	HistoryDelete:         "删除",
	HistoryRenameConfirm:  "确认",
	HistoryRenameCancel:   "取消",
	HistoryRenameEmpty:    "请先输入名称。",
	HistoryModeProxy:      "本机代理",
	HistoryModeTUN:        "TUN",
	HistoryModePassive:    "网卡",
	HistoryScopeLoopback:  "回环",
	HistoryScopeInterface: "被动网卡",
	HistoryEntryMetaFmt:   "%s · %s（%s） · %d 个流 · %d 个包 · %s",
	ExportPCAPSuccessFmt:  "已将 %d 个包导出为 PCAP。",
	ExportPCAPFailed:      "导出 PCAP 文件失败。",
	OpenPCAPSuccessFmt:    "已打开 %s，进入离线浏览。",
	OpenPCAPFailed:        "无法打开 PCAP 文件，请选择有效的 .pcap 或 .cap 抓包文件。",
	SaveHistorySuccessFmt: "已将 %d 个包保存到本地历史。",
	SaveHistoryFailed:     "保存抓包到本地历史失败。",
	OfflineBadge:          "离线归档",
	OfflineBannerFmt:      "%s · %d 个流 · %d 个包",
	OfflineEmpty:          "该离线归档没有流记录。",
	BackToLive:            "返回实时会话",

	InspectTitle:              "流详情",
	InspectClose:              "关闭",
	InspectPacketsTitle:       "数据包",
	InspectPacketsSummaryFmt:  "共 %d 个包",
	InspectSearchPlaceholder:  "按摘要、标志或目标过滤数据包…",
	InspectNoPackets:          "该流尚未捕获到数据包。实时会话在产生流量后才会缓存数据包。",
	InspectNoPacketsEncrypted: "该流没有可展示的数据包。HTTPS/QUIC 加密流量仅提供握手与密文元数据。",
	InspectTabOverview:        "概览",
	InspectTabHex:             "Hex / ASCII",
	InspectTabHTTP:            "HTTP",
	InspectNoHTTP:             "未捕获明文 HTTP 交换。HTTPS 与 QUIC 载荷不会被解密。",
	InspectIPv4Title:          "IPv4",
	InspectTCPTitle:           "TCP",
	InspectUDPTitle:           "UDP",
	InspectSniffTitle:         "协议嗅探",
	InspectSniffNone:          "该流未嗅探到应用层协议。",
	InspectHexRaw:             "原始",
	InspectHexPayload:         "载荷",
	InspectHexText:            "文本",
	InspectCopyHex:            "复制 Hex",
	InspectHexEmpty:           "该数据包没有捕获到字节。",
	InspectHTTPTitle:          "明文 HTTP 交换",
	InspectRequestLine:        "请求行",
	InspectRequestHeaders:     "请求头",
	InspectRequestBody:        "请求正文",
	InspectResponseStatus:     "响应状态",
	InspectResponseHeaders:    "响应头",
	InspectResponseBody:       "响应正文",
	InspectBodyTruncatedFmt:   "正文已在 %s 处截断。",
	InspectOpenInRequests:     "在请求页打开",
	InspectOpenDraftTitleFmt:  "HTTP %s",
	InspectOpenNoProject:      "请先打开项目，再创建请求草稿。",
	InspectOpenDraftStatus:    "已打开未保存的请求草稿。",

	SettingsLabel:       "设置",
	SettingsTitle:       "抓包设置",
	AutoSaveLabel:       "自动保存抓包记录",
	AutoSaveHint:        "会话停止时把最终原始数据包保存到本机历史；PCAP 可能包含明文载荷、凭据或令牌，文件只留在本机。",
	AutoSaveSuccessFmt:  "已自动保存 %d 个包到本地历史。",
	AutoSaveFailed:      "自动保存失败，可点击“保存到历史”重试。",
	InspectDefaultLabel: "流详情位置",
	InspectDockLabel:    "停靠下方",
	InspectModalLabel:   "大窗口",
	WindowsTrustNotice:  "Windows TUN 仅使用与本版本同批提供并校验的 Wintun DLL（配对安装包或便携包），且必须为官方 Wintun 组件。桌面端以普通权限运行，启动 TUN 可能弹出 UAC 提示。并非所有下载版本都受信，请只使用本项目提供的完整签名安装包或便携包。",

	GeoTitle:            "IP 归属地",
	GeoVersionFmt:       "DB-IP Lite %s",
	GeoMissing:          "尚未安装本地 IP 库。点击“下载 IP 库”获取固定版本；点击前不会联网。",
	GeoLoading:          "正在加载本地 IP 库…",
	GeoReadyFmt:         "已就绪。查询全部在内存中完成，不会发起 DNS。",
	GeoLoadFailed:       "本地 IP 库加载失败，请下载校验过的版本后重试。",
	GeoDownload:         "下载 IP 库",
	GeoDownloading:      "正在下载 IP 库…",
	GeoCancelDownload:   "取消下载",
	GeoDownloadFailed:   "IP 库下载失败，请检查网络后重试。",
	GeoDownloadSuccess:  "IP 库已安装，列表与详情中的归属地会立即更新。",
	GeoNoDirectory:      "没有可写的用户配置目录，无法保存 IP 库，归属地信息将保持不可用。",
	GeoAttribution:      "IP Geolocation by DB-IP",
	GeoLicense:          "https://db-ip.com/ · CC BY 4.0 (https://creativecommons.org/licenses/by/4.0/)",
	GeoSourceLabel:      "源归属地",
	GeoDestinationLabel: "目的归属地",

	InspectOpenLarge:    "在大窗口查看",
	InspectDockBelow:    "停靠下方",
	InspectCopyTarget:   "复制目标",
	InspectCopyRecord:   "复制整条记录",
	InspectCopyRequest:  "复制请求",
	InspectCopyResponse: "复制响应",
	InspectCopyValue:    "复制",
	InspectCopyText:     "复制文本",
	CopyFailed:          "未复制任何内容，请检查剪贴板权限后重试。",

	ErrMode:     "无效的抓包模式。",
	ErrListen:   "无效的本机监听端口：请填写 1–65535 的十进制整数（不含前导零）。",
	ErrTarget:   "无效的目标 IPv4：仅接受单个公网或私网单播 IPv4 地址（拒绝回环、链路本地、0/8 与 240/4 等）。",
	ErrExit:     "无效的出口配置。",
	ErrUpstream: "无效的上游代理地址：请使用无认证的 host:port，不含协议前缀、用户信息、区域标识或尾点（TUN 模式仅接受 IPv4 字面量）。",
	ErrLoop:     "已阻断抓包回环：上游地址不能指向本机代理监听端口或 TUN 目标 IPv4。",
	PassivePermission: gr53TUNText(
		"网卡抓包权限不足。请在系统设置中检查 Helper 授权。",
		"无法访问网卡。请检查 Npcap 的抓包权限。",
	),
	PassiveComponent: gr53TUNText(
		"网卡抓包需要匹配的 Helper。请安装当前版本 GoRequest 提供的 Helper。",
		"未找到兼容的 Npcap。请安装适用于当前系统的官方 Npcap 驱动。",
	),
	PassiveDevice:        "无法打开所选网卡。请检查网络连接并刷新网卡列表。",
	PassiveCleanup:       "无法确认抓包设备已释放。请重启 GoRequest 后重试。",
	ErrInterface:         "请选择带 IPv4 地址的有效网卡；只有网卡模式允许携带网卡选择。",
	ErrProxyUnavailable:  "本机代理后端当前构建不可用或监听启动失败。",
	ErrStackUnavailable:  "TUN 用户态协议栈当前构建不可用或启动失败。",
	ErrHelperTimeout:     "macOS TUN Helper 响应超时。请检查后台运行权限并刷新状态，必要时用最新版应用重新安装 Helper。",
	ErrDeviceUnavailable: "TUN 设备后端当前平台不可用或打开失败。",
	ErrPermission: gr53TUNText(
		"TUN 授权失败。请检查 Helper 状态，或切换到本机代理。",
		"系统授权被拒绝或权限不足，无法启动 TUN 抓包。",
	),
	ErrConflict: "检测到路由或本机地址冲突，已保留原有系统配置并中止。",
	ErrComponent: gr53TUNText(
		"无法验证 TUN 助手。请让管理员安装受信签名版，或切换到本机代理。",
		"缺少必需的平台抓包组件或组件版本不兼容。",
	),
	ErrCleanup:          "停止抓包时清理失败，请手动核查本机路由后再重试。",
	ErrService:          "抓包服务异常终止。",
	ErrStopTimeout:      "停止清理超过 5 秒仍在进行中，将继续观察会话退出。",
	ErrBusy:             "已达到并发流上限（最多 128 个活动流）。",
	ErrUDPBlocked:       "UDP 已阻断：UDP 仅支持直连出口。",
	ErrDial:             "出站或上游连接失败（不会降级为直连）。",
	ErrTransfer:         "数据传输失败。",
	ErrCanceled:         "抓包操作已取消。",
	ErrDeadlineExceeded: "抓包操作超时。",
	ErrUnknown:          "抓包操作失败。",

	RowErrTarget:   "目标无效",
	RowErrLoop:     "回环阻断",
	RowErrBusy:     "流数上限",
	RowErrUDPBlock: "UDP 阻断",
	RowErrDial:     "连接失败",
	RowErrTransfer: "传输失败",
	RowErrCanceled: "已取消",
	RowErrTimeout:  "已超时",
	RowErrUnknown:  "失败",
}

func (a *App) gr53CaptureMsg() *gr53CaptureMessages {
	if a != nil && a.mgr != nil && a.mgr.cfg != nil && parseLanguage(string(a.mgr.cfg.language())) == langEnglish {
		return &gr53CaptureMessagesEn
	}
	return &gr53CaptureMessagesZh
}

func gr53CaptureStateLabel(m *gr53CaptureMessages, st capture.State) string {
	switch st {
	case capture.Starting:
		return m.StateStarting
	case capture.Running:
		return m.StateRunning
	case capture.Stopping:
		return m.StateStopping
	case capture.Stopped:
		return m.StateStopped
	case capture.Failed:
		return m.StateFailed
	default:
		return m.StateIdle
	}
}

func gr53CaptureExitLabel(m *gr53CaptureMessages, exit capture.Exit) string {
	switch exit {
	case capture.Direct:
		return m.ExitDirect
	case capture.HTTPProxy:
		return m.ExitHTTPProxy
	case capture.SOCKS5:
		return m.ExitSOCKS5
	default:
		return "—"
	}
}

func gr53CaptureProtocolLabel(proto capture.Protocol) string {
	switch proto {
	case capture.HTTP:
		return "HTTP"
	case capture.CONNECT:
		return "CONNECT"
	case capture.TCP:
		return "TCP"
	case capture.UDP:
		return "UDP"
	default:
		return "—"
	}
}

// gr59AppProtoText localizes one sniffed application protocol badge.
func gr59AppProtoText(m *gr53CaptureMessages, ap capture.AppProto) string {
	switch ap {
	case capture.AppHTTP:
		return m.AppHTTP
	case capture.AppHTTPS:
		return m.AppHTTPS
	case capture.AppQUIC:
		return m.AppQUIC
	case capture.AppDNS:
		return m.AppDNS
	case capture.AppSSH:
		return m.AppSSH
	case capture.AppTCP:
		return m.AppTCP
	case capture.AppUDP:
		return m.AppUDP
	default:
		return "—"
	}
}

// gr59RecordBadgeText prefers the sniffed application protocol in the record
// row and falls back to the transport/tunnel protocol when nothing was sniffed.
func gr59RecordBadgeText(m *gr53CaptureMessages, rec capture.Record) string {
	if rec.Sniff != nil && rec.Sniff.Proto != capture.AppUnknown {
		return gr59AppProtoText(m, rec.Sniff.Proto)
	}
	if rec.AppProto != capture.AppUnknown {
		return gr59AppProtoText(m, rec.AppProto)
	}
	return gr53CaptureProtocolLabel(rec.Protocol)
}

// gr59SniffSummary renders the compact one-line sniff metadata shown under a
// record target, e.g. "SNI: api.example.com · h2", "GET /v1/items", or
// "DNS A example.com".
func gr59SniffSummary(rec capture.Record) string {
	s := rec.Sniff
	if s == nil {
		return ""
	}
	if s.Summary != "" {
		return s.Summary
	}
	switch s.Proto {
	case capture.AppHTTP:
		if s.Method != "" || s.Path != "" {
			return strings.TrimSpace(s.Method + " " + s.Path)
		}
		if s.Host != "" {
			return s.Host
		}
	case capture.AppDNS:
		return strings.TrimSpace("DNS " + s.DNSType + " " + s.DNSQuery)
	case capture.AppSSH:
		if s.Version != "" {
			return s.Version
		}
	}
	if s.SNI != "" {
		out := "SNI: " + s.SNI
		if s.ALPN != "" {
			out += " · " + s.ALPN
		}
		return out
	}
	if s.Version != "" {
		return s.Version
	}
	return ""
}

// gr59CaptureAppFilterLabels returns the ordered labels of the protocol filter.
func gr59CaptureAppFilterLabels(m *gr53CaptureMessages) []string {
	return []string{m.AppAll, m.AppHTTP, m.AppHTTPS, m.AppQUIC, m.AppDNS, m.AppTCP, m.AppUDP}
}

func captureModeErrorText(m *gr53CaptureMessages, mode capture.Mode, err error) string {
	if mode == capture.ModePassive {
		switch {
		case errors.Is(err, capture.ErrPermission):
			return m.PassivePermission
		case errors.Is(err, capture.ErrComponent):
			return m.PassiveComponent
		case errors.Is(err, capture.ErrDeviceUnavailable), errors.Is(err, capture.ErrConflict):
			return m.PassiveDevice
		case errors.Is(err, capture.ErrCleanup):
			return m.PassiveCleanup
		}
	}
	return gr53CaptureErrorText(m, err)
}

// gr53CaptureErrorText maps fixed capture/context sentinel errors to localized
// strings. It never returns raw err.Error() so underlying diagnostics cannot
// leak to the UI.
func gr53CaptureErrorText(m *gr53CaptureMessages, err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, capture.ErrMode):
		return m.ErrMode
	case errors.Is(err, capture.ErrListen):
		return m.ErrListen
	case errors.Is(err, capture.ErrTarget):
		return m.ErrTarget
	case errors.Is(err, capture.ErrExit):
		return m.ErrExit
	case errors.Is(err, capture.ErrUpstream):
		return m.ErrUpstream
	case errors.Is(err, capture.ErrLoop):
		return m.ErrLoop
	case errors.Is(err, capture.ErrInterface):
		return m.ErrInterface
	case errors.Is(err, capture.ErrProxyUnavailable):
		return m.ErrProxyUnavailable
	case errors.Is(err, capture.ErrStackUnavailable):
		return m.ErrStackUnavailable
	case errors.Is(err, capture.ErrHelperTimeout):
		return m.ErrHelperTimeout
	case errors.Is(err, capture.ErrDeviceUnavailable):
		return m.ErrDeviceUnavailable
	case errors.Is(err, capture.ErrPermission):
		return m.ErrPermission
	case errors.Is(err, capture.ErrConflict):
		return m.ErrConflict
	case errors.Is(err, capture.ErrComponent):
		return m.ErrComponent
	case errors.Is(err, capture.ErrCleanup):
		return m.ErrCleanup
	case errors.Is(err, capture.ErrService):
		return m.ErrService
	case errors.Is(err, capture.ErrStopTimeout):
		return m.ErrStopTimeout
	case errors.Is(err, capture.ErrBusy):
		return m.ErrBusy
	case errors.Is(err, capture.ErrUDPBlocked):
		return m.ErrUDPBlocked
	case errors.Is(err, capture.ErrDial):
		return m.ErrDial
	case errors.Is(err, capture.ErrTransfer):
		return m.ErrTransfer
	case errors.Is(err, context.Canceled):
		return m.ErrCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return m.ErrDeadlineExceeded
	default:
		return m.ErrUnknown
	}
}

// gr53CaptureRowErrorLabel maps fixed per-flow record errors to compact
// localized badges. Never displays raw underlying error text.
func gr53CaptureRowErrorLabel(m *gr53CaptureMessages, err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, capture.ErrTarget):
		return m.RowErrTarget
	case errors.Is(err, capture.ErrLoop):
		return m.RowErrLoop
	case errors.Is(err, capture.ErrBusy):
		return m.RowErrBusy
	case errors.Is(err, capture.ErrUDPBlocked):
		return m.RowErrUDPBlock
	case errors.Is(err, capture.ErrDial):
		return m.RowErrDial
	case errors.Is(err, capture.ErrTransfer):
		return m.RowErrTransfer
	case errors.Is(err, context.Canceled):
		return m.RowErrCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return m.RowErrTimeout
	default:
		return m.RowErrUnknown
	}
}
