package desktop

// gr62rMessages holds the GR62-R response-provenance, pre-send issue and
// expanded-response strings. They live in their own catalog, like
// sseMessages/networkMessages, so the shared i18n.go catalog is not touched by
// this card. Every count-bearing string takes its arguments as the only verbs.
type gr62rMessages struct {
	// ResponseFromFmt names which attempt produced the response still shown:
	// method, redacted path (never userinfo or query) and wall-clock time.
	ResponseFromFmt string // %s method, %s path, %s time
	// PreviousResponse tags a retained body while a newer send is in flight.
	PreviousResponse string
	// ModifiedResponse is the stale-response marker shown after the edited
	// request no longer matches the state that produced the response.
	ModifiedResponse string

	// NotSent heads the pre-send validation panel: the request never started,
	// so no earlier response or Retry entry may stand in for this result.
	NotSent string
	// NotSentHint is the generic follow-up for non-URL validation failures.
	NotSentHint string
	// InvalidPortFmt localizes an invalid URL port and names the bad token.
	InvalidPortFmt string // %s port token
	// InvalidURLHint is the generic hint for other URL parse failures.
	InvalidURLHint string
	// StatusNotSent replaces the long raw parser error on the status line; the
	// redacted technical detail stays available in the response panel.
	StatusNotSent string

	// TechnicalDetails toggles the redacted, selectable detail disclosure.
	TechnicalDetails     string
	HideTechnicalDetails string

	// ExpandResponse and RestoreLayout are the accessible names and tooltips
	// of the transient response-height toggle.
	ExpandResponse string
	RestoreLayout  string
}

var gr62rMessagesZh = gr62rMessages{
	ResponseFromFmt:      "响应来自 %s %s · %s",
	PreviousResponse:     "上次响应",
	ModifiedResponse:     "请求已修改，显示上次响应",
	NotSent:              "本次未发送",
	NotSentHint:          "修正请求后可重新发送。",
	InvalidPortFmt:       "端口 %s 无效，请输入 1–65535 的数字",
	InvalidURLHint:       "请求地址无效，修正后再发送。",
	StatusNotSent:        "本次未发送 · 修正请求后再发送",
	TechnicalDetails:     "技术详情",
	HideTechnicalDetails: "收起技术详情",
	ExpandResponse:       "展开响应",
	RestoreLayout:        "还原分栏",
}

var gr62rMessagesEn = gr62rMessages{
	ResponseFromFmt:      "Response from %s %s · %s",
	PreviousResponse:     "Previous response",
	ModifiedResponse:     "Request edited — showing the previous response",
	NotSent:              "Not sent this time",
	NotSentHint:          "Fix the request and send again.",
	InvalidPortFmt:       "Port %s is invalid; enter a number from 1 to 65535",
	InvalidURLHint:       "The request URL is invalid; fix it before sending.",
	StatusNotSent:        "Not sent · fix the request and send again",
	TechnicalDetails:     "Technical details",
	HideTechnicalDetails: "Hide technical details",
	ExpandResponse:       "Expand response",
	RestoreLayout:        "Restore split",
}

// gr62rMsg returns the catalog for the window's current interface language.
func (a *App) gr62rMsg() *gr62rMessages {
	if a != nil && a.mgr != nil && a.mgr.cfg != nil && parseLanguage(string(a.mgr.cfg.language())) == langEnglish {
		return &gr62rMessagesEn
	}
	return &gr62rMessagesZh
}
