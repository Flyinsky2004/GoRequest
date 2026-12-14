package desktop

// gr62nMessages holds the GR62-N labels for the first-request entry, the
// quick draft save prompt, the focused-send feedback and the workspace menu
// group headings. They live in their own file so the shared i18n.go catalog is
// not touched by this task; every new label has both languages.
type gr62nMessages struct {
	// Welcome and empty-workspace entries.
	SendRequest    string
	SendRequestTip string
	NewHTTPDraft   string
	ImportCURL     string

	// Quick draft lifecycle.
	DraftDefaultName string
	DraftReadyStatus string
	DraftEmptyURL    string
	DraftNeedsName   string
	NoProject        string

	// First-save prompt.
	SaveDraftTitle       string
	DraftNameLabel       string
	DraftFolderLabel     string
	DraftSaveHint        string
	DraftNamePlaceholder string
	DraftNameRequired    string
	DraftSaveFailed      string // %s: underlying error

	// Workspace menu group headings. A heading is a disabled item, so it
	// groups the choosable entries without becoming an action.
	MenuProject      string
	MenuImportExport string
	MenuCodegen      string
	MenuTools        string
	MenuAuth         string
	MenuOtherSources string
}

var gr62nMessagesZh = gr62nMessages{
	SendRequest:    "发一个请求",
	SendRequestTip: "打开个人工作区并新建一个 HTTP 草稿，光标已放在地址栏；输入地址后按 ⌘↩ 发送。",
	NewHTTPDraft:   "新建 HTTP 请求",
	ImportCURL:     "从 cURL 导入",

	DraftDefaultName: "未命名请求",
	DraftReadyStatus: "草稿已创建：输入 URL 后按 ⌘↩ 发送，首次保存时再选择名称和位置。",
	DraftEmptyURL:    "请先在地址栏输入请求 URL。",
	DraftNeedsName:   "该草稿还没有名称和保存位置，请先保存并选择名称与位置。",
	NoProject:        "请先打开项目或个人工作区。",

	SaveDraftTitle:       "保存 HTTP 请求",
	DraftNameLabel:       "名称",
	DraftFolderLabel:     "保存位置",
	DraftSaveHint:        "草稿只存在于内存中，确认并创建项目文件后才会写入；已有文件不会被覆盖。",
	DraftNamePlaceholder: "给这个请求起个名字",
	DraftNameRequired:    "请输入请求名称。",
	DraftSaveFailed:      "保存草稿失败：%s",

	MenuProject:      "项目",
	MenuImportExport: "导入 / 导出",
	MenuCodegen:      "代码生成",
	MenuTools:        "调试工具",
	MenuAuth:         "鉴权",
	MenuOtherSources: "其他来源（Postman / 便携包）",
}

var gr62nMessagesEn = gr62nMessages{
	SendRequest:    "Send a Request",
	SendRequestTip: "Open the personal workspace with a new HTTP draft focused in the URL bar; press ⌘↩ to send after typing the address.",
	NewHTTPDraft:   "New HTTP Request",
	ImportCURL:     "Import from cURL",

	DraftDefaultName: "Untitled Request",
	DraftReadyStatus: "Draft created: type a URL and press ⌘↩ to send; choose a name and location when you first save.",
	DraftEmptyURL:    "Enter a request URL in the address bar first.",
	DraftNeedsName:   "This draft has no name or location yet; save it and choose a name and location first.",
	NoProject:        "Open a project or the personal workspace first.",

	SaveDraftTitle:       "Save HTTP Request",
	DraftNameLabel:       "Name",
	DraftFolderLabel:     "Location",
	DraftSaveHint:        "The draft lives only in memory until you confirm and create the project file; existing files are never overwritten.",
	DraftNamePlaceholder: "Name this request",
	DraftNameRequired:    "Enter a request name.",
	DraftSaveFailed:      "Could not save the draft: %s",

	MenuProject:      "Project",
	MenuImportExport: "Import / Export",
	MenuCodegen:      "Code generation",
	MenuTools:        "Debug tools",
	MenuAuth:         "Authentication",
	MenuOtherSources: "Other sources (Postman / portable bundle)",
}

func gr62nMessagesFor(lang language) *gr62nMessages {
	if parseLanguage(string(lang)) == langEnglish {
		return &gr62nMessagesEn
	}
	return &gr62nMessagesZh
}

// gr62nMsg returns the active-language GR62-N catalog for a project window.
func (a *App) gr62nMsg() *gr62nMessages {
	if a == nil || a.mgr == nil || a.mgr.cfg == nil {
		return gr62nMessagesFor(defaultLanguage())
	}
	return gr62nMessagesFor(a.mgr.cfg.language())
}

// gr62nMsg returns the active-language GR62-N catalog for the welcome window.
func (w *welcomeState) gr62nMsg() *gr62nMessages {
	if w == nil || w.mgr == nil || w.mgr.cfg == nil {
		return gr62nMessagesFor(defaultLanguage())
	}
	return gr62nMessagesFor(w.mgr.cfg.language())
}
