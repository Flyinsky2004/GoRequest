package desktop

// gr62qMessages holds the localized copy for the GR62-Q URL-inline parameter
// projection. Keeping it in a card-owned file avoids merge conflicts in
// i18n.go while still following the shared language setting.
type gr62qMessages struct {
	// InlineSection heads the URL-inline parameter group and names its source.
	InlineSection string
	// ExtraSection heads the explicit QueryRows group when inline rows exist.
	ExtraSection string
	// InlineRowTip explains what editing or deleting an inline row does.
	InlineRowTip string
	// TextModeScope states that Text/Raw modes edit only the extra rows; the
	// verb takes the number of inline parameters still held by the URL.
	TextModeScope string
	// InlineParseIssue reports one item whose percent-encoding cannot be
	// decoded; the verbs are the 1-based item number and the raw item.
	InlineParseIssue string
	// MoreIssues summarizes further undecodable items; the verb is the count.
	MoreIssues string
	// WirePreviewTip explains that the Params preview mirrors the sender.
	WirePreviewTip string
}

var gr62qMessagesZh = gr62qMessages{
	InlineSection:    "地址栏 URL 参数",
	ExtraSection:     "附加参数（发送时追加）",
	InlineRowTip:     "地址栏 URL 的内联参数：修改只替换该片段，删除会从 URL 移除。",
	TextModeScope:    "文本/Raw 模式仅编辑附加参数；地址栏 URL 中仍有 %d 项参数，请回到 Key:Value 或地址栏编辑。",
	InlineParseIssue: "第 %d 项 URL 参数含无效百分号编码：%s（原文已保留，编辑该行会重新编码）。",
	MoreIssues:       "另有 %d 项 URL 参数含无效编码，未逐项列出。",
	WirePreviewTip:   "这是本次实际发送的目标 URL；附加参数会按发送端的顺序合并与编码规则追加。",
}

var gr62qMessagesEn = gr62qMessages{
	InlineSection:    "URL parameters (address bar)",
	ExtraSection:     "Extra parameters (appended on send)",
	InlineRowTip:     "Inline URL parameter: editing replaces only this fragment; deleting removes it from the URL.",
	TextModeScope:    "Text/Raw edits only the extra parameters. %d parameter(s) stay inside the address bar URL; edit them in Key:Value or the URL field.",
	InlineParseIssue: "URL parameter #%d has invalid percent-encoding: %s (kept verbatim; editing the row re-encodes it).",
	MoreIssues:       "%d more URL parameter(s) have invalid encoding and are not listed.",
	WirePreviewTip:   "This is the exact URL the request targets; extra parameters are appended with the sender's merge and encoding rules.",
}

func gr62qMessagesFor(l language) *gr62qMessages {
	if parseLanguage(string(l)) == langEnglish {
		return &gr62qMessagesEn
	}
	return &gr62qMessagesZh
}

func (a *App) gr62qMsg() *gr62qMessages {
	if a == nil || a.mgr == nil || a.mgr.cfg == nil {
		return gr62qMessagesFor(defaultLanguage())
	}
	return gr62qMessagesFor(a.mgr.cfg.language())
}
