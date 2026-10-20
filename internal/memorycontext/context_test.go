package memorycontext

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"mlink/internal/model"
)

func TestQueryKeepsIdentifiersAndRemovesConversationalFiller(t *testing.T) {
	got := Query("请问这个 sample-service 的 REF123456 状态怎么查？")
	for _, term := range []string{"sample", "service", "REF123456", "状态"} {
		if !strings.Contains(got, term) {
			t.Fatalf("lost %q in %q", term, got)
		}
	}
	if strings.Contains(got, "这个") || strings.Contains(got, "请问") {
		t.Fatalf("query still contains conversational filler: %q", got)
	}
}

func TestFormatCapsSingleDocumentAndPreservesDatesAndUTF8(t *testing.T) {
	updated := time.Date(2026, 10, 14, 0, 0, 0, 0, time.UTC)
	got := Format(model.ContextBundle{Items: []model.ContextItem{
		{ID: "long", Text: strings.Repeat("记忆🧠", 3000), UpdatedAt: &updated},
	}}, 6000)
	if len(got) > len(header)+1600 || !utf8.ValidString(got) {
		t.Fatalf("invalid bounded context: %d bytes", len(got))
	}
	if !strings.Contains(got, "2026-10-14") || !strings.Contains(got, "[excerpt truncated]") {
		t.Fatalf("date or truncation indication missing: %q", got)
	}
}

func TestFormatIncludesAllFiveItemsWithinTheOverallBudget(t *testing.T) {
	var items []model.ContextItem
	for _, name := range []string{"first", "second", "third", "fourth", "fifth"} {
		items = append(items, model.ContextItem{ID: name, Text: name + strings.Repeat("历史事实。", 500)})
	}
	got := Format(model.ContextBundle{Items: items}, 6000)
	for _, item := range items {
		if !strings.Contains(got, item.ID) {
			t.Fatalf("item %s displaced by an earlier document", item.ID)
		}
	}
	if len(got) > 6000 || !utf8.ValidString(got) {
		t.Fatalf("invalid overall context: %d bytes", len(got))
	}
}

func TestFormatEmptyItemsInjectNothing(t *testing.T) {
	if got := Format(model.ContextBundle{Items: []model.ContextItem{{Text: " \n"}}}, 6000); got != "" {
		t.Fatalf("empty memory injected a header: %q", got)
	}
}
