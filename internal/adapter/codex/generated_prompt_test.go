package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"mlink/internal/model"
)

func TestAppGeneratedSuggestionDoesNotEnterMemory(t *testing.T) {
	client := &fakeClient{bundle: model.ContextBundle{Items: []model.ContextItem{{Text: "unrelated history"}}}}
	input, _ := json.Marshal(map[string]string{
		"session_id": "generated-session", "turn_id": "generated-turn", "hook_event_name": "UserPromptSubmit",
		"prompt": "This is an app-generated request for a suggested next user message. The user did not write this message.\nPredict a suggested reply.",
	})
	var out bytes.Buffer
	if err := Handle(context.Background(), "UserPromptSubmit", bytes.NewReader(input), &out, client); err != nil {
		t.Fatal(err)
	}
	if len(client.fragments) != 0 || out.String() != "{}\n" {
		t.Fatalf("app-generated request entered memory: fragments=%#v output=%s", client.fragments, out.String())
	}
}

func TestGeneratedTurnStopIsExcludedAcrossHookInstances(t *testing.T) {
	client := &fakeClient{}
	skips := FileTurnSkips{Dir: t.TempDir()}
	for _, event := range []string{"UserPromptSubmit", "Stop"} {
		input, _ := json.Marshal(map[string]string{
			"session_id": "generated-session", "turn_id": "generated-turn", "hook_event_name": event,
			"prompt":                 "This is an app-generated request for a suggested next user message. The user did not write this message.",
			"last_assistant_message": `{"suggestion":"continue"}`,
		})
		var out bytes.Buffer
		// A new value models the separate process used for each lifecycle event.
		if err := Handle(context.Background(), event, bytes.NewReader(input), &out, client, FileTurnSkips{Dir: skips.Dir}); err != nil {
			t.Fatal(err)
		}
	}
	if len(client.fragments) != 0 {
		t.Fatalf("generated assistant response entered memory: %#v", client.fragments)
	}
	if skips.Take("generated-session\x00generated-turn") {
		t.Fatal("Stop did not consume its exclusion marker")
	}
}

func TestGeneratedTurnMarkersDoNotSuppressAnotherSession(t *testing.T) {
	skips := FileTurnSkips{Dir: t.TempDir()}
	if err := skips.Mark("first\x00same-turn"); err != nil {
		t.Fatal(err)
	}
	if skips.Take("second\x00same-turn") || !skips.Take("first\x00same-turn") {
		t.Fatal("exclusion leaked across sessions")
	}
}

func TestGeneratedPromptDetectionDoesNotExcludeQuotedUserDiscussion(t *testing.T) {
	if isGeneratedPrompt("请解释这段英文：This is an app-generated request for a suggested next user message.") {
		t.Fatal("ordinary user discussion was excluded")
	}
	if !isGeneratedPrompt("<heartbeat>\n<automation_id>scheduled</automation_id>\n</heartbeat>") {
		t.Fatal("scheduled automation entered personal memory")
	}
}

func TestExistingMemoryOptOutContinuesToSkipEveryHook(t *testing.T) {
	t.Setenv(MemoryEnv, "off")
	client := &fakeClient{}
	var out bytes.Buffer
	if err := Handle(context.Background(), "UserPromptSubmit", bytes.NewBufferString(`{"session_id":"s","turn_id":"t","hook_event_name":"UserPromptSubmit","prompt":"human question"}`), &out, client); err != nil {
		t.Fatal(err)
	}
	if len(client.fragments) != 0 || out.String() != "{}\n" {
		t.Fatal("existing unattended-Agent opt-out stopped working")
	}
}
