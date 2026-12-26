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

func (l uiLanguage) agentVerifyNotice() string {
	return l.text(agentVerifyNotice, "Outcome unknown · F9 original request, R check receipt. Do not resend or redirect.")
}

func (l uiLanguage) handoffCheckNotice() string {
	return l.text(handoffCheckNotice, "run_unresolved · Handoff outcome unknown. Check the original receipt with F7. Do not resend or redirect.")
}

func (l uiLanguage) handoffStale() string {
	return l.text(coreHandoffStale, "Handoff preview expired. Prepare it again.")
}

func (l uiLanguage) mediaTextOnly() string {
	return l.text(chatMediaTextOnly, "Handoffs and backend replacements are text only. Remove files and turn off media options in F1 → Media.")
}

func (l uiLanguage) starsReadOnly() string {
	return l.text(starsReadOnly, "Workflow · F4 for progress. Chat and handoff are unavailable.")
}

func (l uiLanguage) unsupported() string {
	return l.text(coreInteractionsUnsupported, "unsupported_command · Core capability unavailable")
}
