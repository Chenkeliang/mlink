package cursor

import (
	"strings"
	"testing"

	"mlink/internal/model"
)

func TestMemoryContextReservesSpaceForLaterFacts(t *testing.T) {
	got := formatMemoryContext(model.ContextBundle{Items: []model.ContextItem{
		{ID: "skill:long", Text: strings.Repeat("历史操作步骤。", 2000)},
		{ID: "l1:fact", Text: "当前有效的短事实"},
	}})
	if !strings.Contains(got, "当前有效的短事实") || len(got) > 6000 {
		t.Fatal("later facts must survive the context budget")
	}
}
