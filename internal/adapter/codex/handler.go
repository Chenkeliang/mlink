package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"mlink/internal/broker"
	"mlink/internal/memorycontext"
	"mlink/internal/model"
)

const maxHookInputBytes = 1 << 20

type Client interface {
	Recall(context.Context, broker.RecallInput) (model.ContextBundle, error)
	SubmitFragment(context.Context, broker.FragmentInput) error
	Flush(context.Context, string, broker.FlushInput) (int, error)
}

type hookInput struct {
	CWD                  string  `json:"cwd"`
	SessionID            string  `json:"session_id"`
	TurnID               string  `json:"turn_id"`
	HookEventName        string  `json:"hook_event_name"`
	Source               string  `json:"source"`
	Prompt               string  `json:"prompt"`
	LastAssistantMessage *string `json:"last_assistant_message"`
}

func Handle(ctx context.Context, eventName string, stdin io.Reader, stdout io.Writer, client Client, turnSkips ...TurnSkips) error {
	if MemoryDisabled(os.Getenv) {
		return json.NewEncoder(stdout).Encode(map[string]any{})
	}
	var skips TurnSkips
	if len(turnSkips) > 0 {
		skips = turnSkips[0]
	}
	if !supportedEvent(eventName) {
		return fmt.Errorf("unsupported Codex Hook event %q", eventName)
	}
	decoder := json.NewDecoder(io.LimitReader(stdin, maxHookInputBytes+1))
	var input hookInput
	if err := decoder.Decode(&input); err != nil {
		return fmt.Errorf("decode Codex Hook input: %w", err)
	}
	if input.HookEventName != eventName || strings.TrimSpace(input.SessionID) == "" {
		return errors.New("Codex Hook input does not match the invoked event")
	}
	switch eventName {
	case "SessionStart":
		query := memorycontext.ProjectQuery(input.CWD)
		bundle := recallFailOpen(ctx, client, broker.RecallInput{Query: query})
		return writeContextOutput(stdout, eventName, bundle)
	case "UserPromptSubmit":
		if strings.TrimSpace(input.TurnID) == "" || strings.TrimSpace(input.Prompt) == "" {
			return errors.New("UserPromptSubmit requires turn_id and prompt")
		}
		if isGeneratedPrompt(input.Prompt) {
			if skips != nil {
				_ = skips.Mark(input.SessionID + "\x00" + input.TurnID)
			}
			return json.NewEncoder(stdout).Encode(map[string]any{})
		}
		if client != nil {
			_ = client.SubmitFragment(ctx, broker.FragmentInput{
				SessionID:  input.SessionID,
				TurnID:     input.TurnID,
				Role:       "user",
				Content:    input.Prompt,
				OccurredAt: time.Now().UTC(),
			})
		}
		bundle := recallFailOpen(ctx, client, broker.RecallInput{Query: input.Prompt})
		return writeContextOutput(stdout, eventName, bundle)
	case "Stop":
		if strings.TrimSpace(input.TurnID) == "" {
			return errors.New("Stop requires turn_id")
		}
		if skips != nil && skips.Take(input.SessionID+"\x00"+input.TurnID) {
			return json.NewEncoder(stdout).Encode(map[string]any{})
		}
		if client != nil && input.LastAssistantMessage != nil && strings.TrimSpace(*input.LastAssistantMessage) != "" {
			_ = client.SubmitFragment(ctx, broker.FragmentInput{
				SessionID:  input.SessionID,
				TurnID:     input.TurnID,
				Role:       "assistant",
				Content:    *input.LastAssistantMessage,
				OccurredAt: time.Now().UTC(),
			})
		}
		if ender, ok := client.(interface {
			EndTurn(context.Context, broker.TurnInput) error
		}); ok {
			_ = ender.EndTurn(ctx, broker.TurnInput{SessionID: input.SessionID, TurnID: input.TurnID})
		}
		return json.NewEncoder(stdout).Encode(map[string]any{})
	case "SessionEnd":
		if client != nil {
			_, _ = client.Flush(ctx, input.SessionID, broker.FlushInput{})
		}
		return nil
	default:
		return nil
	}
}

func recallFailOpen(ctx context.Context, client Client, input broker.RecallInput) model.ContextBundle {
	if client == nil {
		return model.ContextBundle{}
	}
	bundle, err := client.Recall(ctx, input)
	if err != nil {
		return model.ContextBundle{Warnings: []string{"MLink recall unavailable"}}
	}
	return bundle
}

func writeContextOutput(stdout io.Writer, eventName string, bundle model.ContextBundle) error {
	contextText := formatMemoryContext(bundle)
	if contextText == "" {
		return json.NewEncoder(stdout).Encode(map[string]any{})
	}
	output := map[string]any{
		"hookSpecificOutput": map[string]string{
			"hookEventName":     eventName,
			"additionalContext": contextText,
		},
	}
	return json.NewEncoder(stdout).Encode(output)
}

func formatMemoryContext(bundle model.ContextBundle) string {
	return memorycontext.Format(bundle, 6000)
}

func supportedEvent(event string) bool {
	for _, candidate := range codexEvents {
		if event == candidate {
			return true
		}
	}
	return false
}
