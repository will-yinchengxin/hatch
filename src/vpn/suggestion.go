package vpn

import (
	"context"
	"encoding/json"
)

const suggestionAttempts = 3

func (m Manager) SuggestRuleChange(ctx context.Context, instruction string, draft RulesDraft, systemPrompt string, ask func(context.Context, string, string) (string, error)) (RuleAIPreview, error) {
	if ctx != nil && ctx.Err() != nil {
		return RuleAIPreview{}, ctx.Err()
	}
	state, err := m.ReadRules()
	if err != nil {
		return RuleAIPreview{}, err
	}
	input := map[string]any{"instruction": instruction, "groups": state.Groups, "current": draft}
	return verifyAISuggestion(ctx, systemPrompt, input, ask, func(raw string) (RuleAIPreview, error) {
		suggestion, err := ParseRuleSuggestion(raw)
		if err != nil {
			return RuleAIPreview{}, err
		}
		return m.VerifyRuleSuggestion(draft, suggestion)
	})
}

func (m Manager) SuggestEnhanceEdit(ctx context.Context, file, instruction, systemPrompt string, ask func(context.Context, string, string) (string, error)) (EnhanceEditPreview, error) {
	if ctx != nil && ctx.Err() != nil {
		return EnhanceEditPreview{}, ctx.Err()
	}
	edit, err := m.EnhanceAIContext(file)
	if err != nil {
		return EnhanceEditPreview{}, err
	}
	input := map[string]any{"kind": edit.Info.Kind, "instruction": instruction, "content": edit.Content, "groups": edit.Groups, "proxies": edit.Proxies}
	return verifyAISuggestion(ctx, systemPrompt, input, ask, func(raw string) (EnhanceEditPreview, error) {
		preview, _, _, err := m.prepareEnhanceEdit(EnhanceEditRequest{File: file, Content: raw, ExpectedHash: edit.Info.ContentHash, ProfileUID: edit.Info.ProfileUID}, true)
		return preview, err
	})
}

func verifyAISuggestion[T any](ctx context.Context, systemPrompt string, input map[string]any, ask func(context.Context, string, string) (string, error), verify func(string) (T, error)) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var zero T
	var lastErr error
	feedback := ""
	for i := 0; i < suggestionAttempts; i++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		input["feedback"] = feedback
		payload, err := json.Marshal(input)
		if err != nil {
			return zero, err
		}
		raw, err := ask(ctx, systemPrompt, string(payload))
		if err != nil {
			return zero, err
		}
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		preview, err := verify(raw)
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		if err == nil {
			return preview, nil
		}
		lastErr, feedback = err, err.Error()
	}
	return zero, lastErr
}
