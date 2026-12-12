package prompts

import (
	"strings"
	"testing"
)

func TestPromptDefaultsIncludeHookDraftAndEdit(t *testing.T) {
	defaults := Defaults()
	if defaults[OpSuggestHookFromDescription] != HookDraft() ||
		defaults[OpSuggestHookEdit] != HookEdit() ||
		!strings.Contains(HookEdit(), HookDraft()) {
		t.Fatal("hook defaults must match the operation prompts and share the output contract")
	}
	for key, prompt := range defaults {
		if strings.TrimSpace(prompt) == "" {
			t.Errorf("empty prompt for %s", key)
		}
	}
	defaults[OpSuggestHookEdit] = ""
	if Defaults()[OpSuggestHookEdit] == "" {
		t.Fatal("editing one set of defaults changed a subsequent call")
	}
}

func TestGeneralAndEditingDefaults(t *testing.T) {
	defaults := Defaults()
	for op, want := range map[string]string{OpGeneratePrompt: GeneratePrompt, OpSuggestSkillContent: SkillContent, OpSuggestVocabEntry: VocabEntry} {
		if defaults[op] != want {
			t.Errorf("missing or mismatched default for %s", op)
		}
	}
}
