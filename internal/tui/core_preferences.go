package tui

import "github.com/yyZe0122/starscode/v2/internal/promptlang"

type preferenceFile struct {
	UI         promptlang.Language `json:"ui,omitempty"`
	Prompts    promptlang.Language `json:"prompts,omitempty"`
	SaveDrafts bool                `json:"save_drafts,omitempty"`
	Drafts     map[string]string   `json:"drafts,omitempty"`
}

type corePreferences struct {
	preferenceFile
}

func (m *coreModel) englishUI() bool { return m.preferences.UI == promptlang.EN }

// Leave the field omitted until the user chooses a language. The terminal
// default is English; an explicit "en" also changes handoff confirmation bytes.
func (m *coreModel) promptLanguage() promptlang.Language { return m.preferences.Prompts }
