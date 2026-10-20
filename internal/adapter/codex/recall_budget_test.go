package codex

import (
	"strings"
	"testing"
	"unicode/utf8"

	"mlink/internal/model"
)

func TestMemoryContextReservesSpaceForLaterFacts(t *testing.T) {
	bundle := model.ContextBundle{Items: []model.ContextItem{
		{ID: "skill:long", Kind: "skill", Text: strings.Repeat("历史操作步骤。", 2000)},
		{ID: "l1:fact", Text: "记忆抽取已设置为二十轮或空闲一小时。"},
	}}
	got := formatMemoryContext(bundle)
	if !strings.Contains(got, bundle.Items[1].Text) {
		t.Fatal("a long skill displaced the later fact")
	}
	if len(got) > 6000 || !utf8.ValidString(got) {
		t.Fatalf("invalid context budget: %d bytes", len(got))
	}
}
