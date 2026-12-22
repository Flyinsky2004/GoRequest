package desktop

// This file holds the wording introduced by the settings interface's
// left-category / right-content layout (FIX05). The shared translation catalog
// lives in i18n.go; the category names are kept here so this card does not edit
// that shared file. Group titles shown inside the content pane still come from
// the main catalog (Appearance/Language/Startup/…) or from their own owners
// (workspace preferences, Markdown preview), so no existing text moves.

// settingsCategory identifies one entry in the settings window's left rail.
// The order below is the display order.
type settingsCategory int

const (
	settingsCategoryAppearance settingsCategory = iota
	settingsCategoryLanguage
	settingsCategoryStartup
	settingsCategoryWorkspace
	settingsCategoryMarkdown
	settingsCategoryHistory
	settingsCategoryAbout
	settingsCategoryCount
	// settingsCategoryCapture is project-only and rendered right before About.
	// Keeping it past settingsCategoryCount preserves the welcome window's
	// seven-category rail and existing welcome-mode tests unchanged.
	settingsCategoryCapture
)

// settingsCategoryTitles returns the base rail's category labels in display
// order. Every category maps to real, working settings; there are no
// placeholders.
func settingsCategoryTitles(l language) []string {
	if l == langEnglish {
		return []string{
			"Appearance",
			"Language",
			"Startup",
			"Workspace",
			"Markdown preview",
			"History",
			"About",
		}
	}
	return []string{
		"外观",
		"语言",
		"启动",
		"工作区偏好",
		"Markdown 预览",
		"历史",
		"关于",
	}
}

// settingsCategoriesFor returns the rail categories in display order. Project
// windows include Capture right before About; the welcome window keeps its
// original seven categories.
func settingsCategoriesFor(app *App) []settingsCategory {
	if app == nil {
		return []settingsCategory{
			settingsCategoryAppearance,
			settingsCategoryLanguage,
			settingsCategoryStartup,
			settingsCategoryWorkspace,
			settingsCategoryMarkdown,
			settingsCategoryHistory,
			settingsCategoryAbout,
		}
	}
	return []settingsCategory{
		settingsCategoryAppearance,
		settingsCategoryLanguage,
		settingsCategoryStartup,
		settingsCategoryWorkspace,
		settingsCategoryMarkdown,
		settingsCategoryHistory,
		settingsCategoryCapture,
		settingsCategoryAbout,
	}
}

// settingsCategoryTitle returns the localized label for one category.
func settingsCategoryTitle(l language, cat settingsCategory) string {
	if cat == settingsCategoryCapture {
		if l == langEnglish {
			return "Capture"
		}
		return "抓包"
	}
	titles := settingsCategoryTitles(l)
	if int(cat) < 0 || int(cat) >= len(titles) {
		return ""
	}
	return titles[int(cat)]
}

// settingsCategoryTitlesFor returns the rail labels matching
// settingsCategoriesFor(app).
func settingsCategoryTitlesFor(l language, app *App) []string {
	cats := settingsCategoriesFor(app)
	titles := make([]string, len(cats))
	for i, cat := range cats {
		titles[i] = settingsCategoryTitle(l, cat)
	}
	return titles
}

// aboutTexts holds the About pane's own labels and the fixed project facts.
type aboutTexts struct {
	Developer, Contact, Project, Updates string
}

const (
	aboutDeveloperName = "Flyinsky2004"
	aboutContactEmail  = "w2084151024@gmail.com"
	aboutProjectURL    = "https://github.com/Flyinsky2004/GoRequest"
)

func aboutTextsFor(l language) aboutTexts {
	if l == langEnglish {
		return aboutTexts{Developer: "Developer", Contact: "Contact email", Project: "Project", Updates: "UPDATES"}
	}
	return aboutTexts{Developer: "开发者", Contact: "联系邮箱", Project: "项目地址", Updates: "检查更新"}
}
