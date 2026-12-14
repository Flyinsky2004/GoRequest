package desktop

// GR62-I: localized strings for the simplified cURL import preview and the
// derived tab labels. This catalog is private to this task so the shared interop
// and workspace message catalogs stay untouched; both languages are complete so
// a hot language switch re-renders on the next frame.

type gr62iMessages struct {
	SummaryHeading      string
	SummaryTargetLabel  string
	SummaryMethodLabel  string
	SummaryQueryLabel   string // %d count
	SummaryHeadersLabel string // %d count
	SummaryBodyLabel    string
	SummaryMoreFmt      string // %d hidden entries
	SummaryItemFmt      string // name, value
	SummaryQueryPairFmt string // name, value
	SummaryListSep      string
	SummaryNoValue      string

	BodyNone         string
	BodyJSON         string
	BodyText         string
	BodyXML          string
	BodyURLEncoded   string
	BodyFormData     string
	BodyBinary       string
	BodyUnsupported  string
	BodySizeFmt      string // formatted byte size
	BodyFieldsFmt    string // joined field names
	BodyLocalSlotFmt string // slot name

	DetailsShow         string
	DetailsHide         string
	DetailsCollapsedFmt string // file changes, ID mappings

	ViewRequest        string
	ViewRequestMissing string
	PreviewStale       string
}

var gr62iEN = gr62iMessages{
	SummaryHeading:      "Import Summary",
	SummaryTargetLabel:  "Target",
	SummaryMethodLabel:  "Method",
	SummaryQueryLabel:   "Query (%d)",
	SummaryHeadersLabel: "Headers (%d)",
	SummaryBodyLabel:    "Body",
	SummaryMoreFmt:      "… +%d more",
	SummaryItemFmt:      "%s: %s",
	SummaryQueryPairFmt: "%s=%s",
	SummaryListSep:      ", ",
	SummaryNoValue:      "—",

	BodyNone:         "No body",
	BodyJSON:         "JSON",
	BodyText:         "Text",
	BodyXML:          "XML",
	BodyURLEncoded:   "Form URL-encoded",
	BodyFormData:     "Multipart form",
	BodyBinary:       "Binary",
	BodyUnsupported:  "Unsupported body",
	BodySizeFmt:      "%s",
	BodyFieldsFmt:    "fields: %s",
	BodyLocalSlotFmt: "local slot %s",

	DetailsShow:         "Show file changes & ID mappings",
	DetailsHide:         "Hide file changes & ID mappings",
	DetailsCollapsedFmt: "%d file change(s), %d ID mapping(s) (collapsed)",

	ViewRequest:        "View request",
	ViewRequestMissing: "The imported request is no longer available.",
	PreviewStale:       "The command or targets changed; generate a new preview.",
}

var gr62iZH = gr62iMessages{
	SummaryHeading:      "导入摘要",
	SummaryTargetLabel:  "目标",
	SummaryMethodLabel:  "方法",
	SummaryQueryLabel:   "查询（%d）",
	SummaryHeadersLabel: "请求头（%d）",
	SummaryBodyLabel:    "正文",
	SummaryMoreFmt:      "… 另有 %d 项",
	SummaryItemFmt:      "%s: %s",
	SummaryQueryPairFmt: "%s=%s",
	SummaryListSep:      "、",
	SummaryNoValue:      "—",

	BodyNone:         "无请求体",
	BodyJSON:         "JSON",
	BodyText:         "文本",
	BodyXML:          "XML",
	BodyURLEncoded:   "表单编码",
	BodyFormData:     "多部分表单",
	BodyBinary:       "二进制",
	BodyUnsupported:  "不支持的正文",
	BodySizeFmt:      "%s",
	BodyFieldsFmt:    "字段：%s",
	BodyLocalSlotFmt: "本地文件槽位 %s",

	DetailsShow:         "展开文件与 ID 明细",
	DetailsHide:         "收起文件与 ID 明细",
	DetailsCollapsedFmt: "文件变更 %d 项、ID 映射 %d 项（已收起）",

	ViewRequest:        "查看请求",
	ViewRequestMissing: "导入的请求已不存在。",
	PreviewStale:       "命令或目标已修改，请重新生成预览。",
}

func (a *App) gr62iMsg() *gr62iMessages {
	if a.interopLanguage() == langEnglish {
		return &gr62iEN
	}
	return &gr62iZH
}
