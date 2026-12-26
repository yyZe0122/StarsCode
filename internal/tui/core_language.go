package tui

// Only select text owned by the TUI. Keep the prompt language, wire values,
// user input and received content independent of the display language.
type uiLanguage bool

func (m *coreModel) ui() uiLanguage { return uiLanguage(m.englishUI()) }

func (l uiLanguage) text(zh, en string) string {
	if l {
		return en
	}
	return zh
}

func (l uiLanguage) on(value bool) string {
	if value {
		return l.text("[✓] 开", "[✓] On")
	}
	return l.text("[ ] 关", "[ ] Off")
}
