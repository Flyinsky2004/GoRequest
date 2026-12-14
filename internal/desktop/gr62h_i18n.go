package desktop

// gr62hMessages holds the private labels added by GR62H's history focus and
// duration work. They live in their own file so the shared i18n.go catalog is
// not touched by this task.
type gr62hMessages struct {
	FilterLabel string
}

var gr62hMessagesZh = gr62hMessages{
	FilterLabel: "过滤历史",
}

var gr62hMessagesEn = gr62hMessages{
	FilterLabel: "Filter history",
}

// gr62hDurationUnknown is the label for a record with no captured timing. The
// dash is language-neutral and cannot be mistaken for a measured 0ms.
const gr62hDurationUnknown = "—"

func gr62hMessagesFor(l language) *gr62hMessages {
	if parseLanguage(string(l)) == langEnglish {
		return &gr62hMessagesEn
	}
	return &gr62hMessagesZh
}

func (a *App) gr62hMsg() *gr62hMessages {
	if a == nil || a.mgr == nil || a.mgr.cfg == nil {
		return gr62hMessagesFor(defaultLanguage())
	}
	return gr62hMessagesFor(a.mgr.cfg.language())
}
