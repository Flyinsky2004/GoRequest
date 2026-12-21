package desktop

import "gorequest/internal/capture"

// GR63-Search localized copy kept in a card-private table so parallel cards do
// not touch the shared gr53CaptureMessages literals.
type gr63SearchMessages struct {
	FieldSelectLabel string
	FieldSelectTip   string
	HandshakeTip     string
	ExactMatchTip    string

	FieldAllLabel      string
	FieldTargetLabel   string
	FieldPortLabel     string
	FieldSNILabel      string
	FieldALPNLabel     string
	FieldVersionLabel  string
	FieldHostLabel     string
	FieldMethodLabel   string
	FieldPathLabel     string
	FieldStatusLabel   string
	FieldDNSQueryLabel string
	FieldDNSTypeLabel  string

	PlaceholderTarget   string
	PlaceholderPort     string
	PlaceholderSNI      string
	PlaceholderALPN     string
	PlaceholderVersion  string
	PlaceholderHost     string
	PlaceholderMethod   string
	PlaceholderPath     string
	PlaceholderStatus   string
	PlaceholderDNSQuery string
	PlaceholderDNSType  string
}

var gr63SearchMessagesEn = gr63SearchMessages{
	FieldSelectLabel: "Search field",
	FieldSelectTip:   "Filter field (options follow the selected protocol)",
	HandshakeTip:     "Matches visible TLS/QUIC handshake metadata only; missing SNI is never guessed from the target.",
	ExactMatchTip:    "Exact match only; missing or malformed values never match.",

	FieldAllLabel:      "General",
	FieldTargetLabel:   "Target",
	FieldPortLabel:     "Port",
	FieldSNILabel:      "SNI",
	FieldALPNLabel:     "ALPN",
	FieldVersionLabel:  "Version",
	FieldHostLabel:     "Host",
	FieldMethodLabel:   "Method",
	FieldPathLabel:     "Path",
	FieldStatusLabel:   "Status",
	FieldDNSQueryLabel: "DNS Query",
	FieldDNSTypeLabel:  "DNS Type",

	PlaceholderTarget:   "Target host or IP, e.g. api.example.test",
	PlaceholderPort:     "Exact port (1–65535), e.g. 443",
	PlaceholderSNI:      "SNI, e.g. api.example.test (visible handshake only)",
	PlaceholderALPN:     "ALPN, e.g. h2 or h3 (visible handshake only)",
	PlaceholderVersion:  "Version, e.g. TLS 1.3 or QUIC v1",
	PlaceholderHost:     "HTTP Host, e.g. api.example.test",
	PlaceholderMethod:   "Exact HTTP method, e.g. GET",
	PlaceholderPath:     "HTTP path, e.g. /v1/items",
	PlaceholderStatus:   "Exact HTTP status (100–599), e.g. 422",
	PlaceholderDNSQuery: "DNS query name, e.g. example.test",
	PlaceholderDNSType:  "Exact DNS type, e.g. A or AAAA",
}

var gr63SearchMessagesZh = gr63SearchMessages{
	FieldSelectLabel: "搜索字段",
	FieldSelectTip:   "搜索字段（选项随当前协议切换）",
	HandshakeTip:     "仅匹配可见 TLS/QUIC 握手元数据；缺失 SNI 不会从目标地址猜测。",
	ExactMatchTip:    "精确匹配；缺失或非法值不会命中。",

	FieldAllLabel:      "通用",
	FieldTargetLabel:   "目标",
	FieldPortLabel:     "端口",
	FieldSNILabel:      "SNI",
	FieldALPNLabel:     "ALPN",
	FieldVersionLabel:  "版本",
	FieldHostLabel:     "Host",
	FieldMethodLabel:   "请求方法",
	FieldPathLabel:     "路径",
	FieldStatusLabel:   "状态码",
	FieldDNSQueryLabel: "查询名",
	FieldDNSTypeLabel:  "记录类型",

	PlaceholderTarget:   "目标主机或 IP，如 api.example.test",
	PlaceholderPort:     "精确端口（1–65535），如 443",
	PlaceholderSNI:      "SNI，如 api.example.test（仅可见握手元数据）",
	PlaceholderALPN:     "ALPN，如 h2 或 h3（仅可见握手元数据）",
	PlaceholderVersion:  "协议版本，如 TLS 1.3 或 QUIC v1",
	PlaceholderHost:     "HTTP Host，如 api.example.test",
	PlaceholderMethod:   "精确 HTTP 方法，如 GET",
	PlaceholderPath:     "HTTP 路径，如 /v1/items",
	PlaceholderStatus:   "精确 HTTP 状态码（100–599），如 422",
	PlaceholderDNSQuery: "DNS 查询名，如 example.test",
	PlaceholderDNSType:  "精确 DNS 记录类型，如 A 或 AAAA",
}

func (a *App) gr63SearchMsg() *gr63SearchMessages {
	if a != nil && a.mgr != nil && a.mgr.cfg != nil && parseLanguage(string(a.mgr.cfg.language())) == langEnglish {
		return &gr63SearchMessagesEn
	}
	return &gr63SearchMessagesZh
}

func gr63SearchFieldLabel(sm *gr63SearchMessages, field gr63SearchField) string {
	switch field {
	case gr63FieldTarget:
		return sm.FieldTargetLabel
	case gr63FieldPort:
		return sm.FieldPortLabel
	case gr63FieldSNI:
		return sm.FieldSNILabel
	case gr63FieldALPN:
		return sm.FieldALPNLabel
	case gr63FieldVersion:
		return sm.FieldVersionLabel
	case gr63FieldHost:
		return sm.FieldHostLabel
	case gr63FieldMethod:
		return sm.FieldMethodLabel
	case gr63FieldPath:
		return sm.FieldPathLabel
	case gr63FieldStatus:
		return sm.FieldStatusLabel
	case gr63FieldDNSQuery:
		return sm.FieldDNSQueryLabel
	case gr63FieldDNSType:
		return sm.FieldDNSTypeLabel
	default:
		return sm.FieldAllLabel
	}
}

func gr63SearchFieldPlaceholder(sm *gr63SearchMessages, m *gr53CaptureMessages, field gr63SearchField) string {
	switch field {
	case gr63FieldTarget:
		return sm.PlaceholderTarget
	case gr63FieldPort:
		return sm.PlaceholderPort
	case gr63FieldSNI:
		return sm.PlaceholderSNI
	case gr63FieldALPN:
		return sm.PlaceholderALPN
	case gr63FieldVersion:
		return sm.PlaceholderVersion
	case gr63FieldHost:
		return sm.PlaceholderHost
	case gr63FieldMethod:
		return sm.PlaceholderMethod
	case gr63FieldPath:
		return sm.PlaceholderPath
	case gr63FieldStatus:
		return sm.PlaceholderStatus
	case gr63FieldDNSQuery:
		return sm.PlaceholderDNSQuery
	case gr63FieldDNSType:
		return sm.PlaceholderDNSType
	default:
		if m != nil {
			return m.FilterPlaceholder
		}
		return ""
	}
}

func gr63SearchFieldTooltip(sm *gr63SearchMessages, field gr63SearchField) string {
	switch field {
	case gr63FieldSNI, gr63FieldALPN, gr63FieldVersion:
		return sm.HandshakeTip
	case gr63FieldPort, gr63FieldMethod, gr63FieldStatus, gr63FieldDNSType:
		return sm.ExactMatchTip
	default:
		return ""
	}
}

func gr63SearchFieldSelectTooltip(sm *gr63SearchMessages, app capture.AppProto, field gr63SearchField) string {
	if tip := gr63SearchFieldTooltip(sm, field); tip != "" {
		return tip
	}
	if app == capture.AppHTTPS || app == capture.AppQUIC {
		return sm.HandshakeTip
	}
	return sm.FieldSelectTip
}

func gr63SearchFieldByLabel(sm *gr63SearchMessages, fields []gr63SearchField, label string) (gr63SearchField, bool) {
	for _, f := range fields {
		if gr63SearchFieldLabel(sm, f) == label {
			return f, true
		}
	}
	return gr63FieldAll, false
}
