package desktop

// GR62-C capture access, search and density copy. Kept in a card-private
// message table so parallel cards can extend their own strings without
// touching the shared gr53CaptureMessages literals.

type gr62cCaptureMessages struct {
	// ConfiguredPortFmt distinguishes the editable draft port from the real
	// listen address, which is only shown while a proxy session runs.
	ConfiguredPortFmt string

	// Mode-specific next steps shown when the record list is empty.
	NoRecordsProxy   string
	NoRecordsTUN     string
	NoRecordsPassive string

	// Explicit record-row density switch.
	DensityCompact     string
	DensityComfortable string
}

var gr62cCaptureMessagesEn = gr62cCaptureMessages{
	ConfiguredPortFmt:  "Configured port %s",
	NoRecordsProxy:     "Start the proxy, then point the client at the listen address shown above.",
	NoRecordsTUN:       "Start TUN capture; traffic to the target scope appears here.",
	NoRecordsPassive:   "Pick an interface and start passive capture; observed flows appear here.",
	DensityCompact:     "Compact",
	DensityComfortable: "Comfortable",
}

var gr62cCaptureMessagesZh = gr62cCaptureMessages{
	ConfiguredPortFmt:  "配置端口 %s",
	NoRecordsProxy:     "启动本机代理后，将客户端显式指向上方显示的监听地址。",
	NoRecordsTUN:       "启动 TUN 抓包后，发往目标范围的流量会显示在这里。",
	NoRecordsPassive:   "选择网卡并启动被动抓包后，观察到的流量会显示在这里。",
	DensityCompact:     "紧凑",
	DensityComfortable: "舒适",
}

func (a *App) gr62cMsg() *gr62cCaptureMessages {
	if a != nil && a.mgr != nil && a.mgr.cfg != nil && parseLanguage(string(a.mgr.cfg.language())) == langEnglish {
		return &gr62cCaptureMessagesEn
	}
	return &gr62cCaptureMessagesZh
}
