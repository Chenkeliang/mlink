package tencentdb

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mlink/internal/model"
)

func TestRecallSkipsTopiclessFollowups(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = w.Write([]byte(`{"code":0,"data":{"items":[]}}`))
	}))
	defer server.Close()
	p := newTestProvider(t, server.URL)
	p.enableSkills(time.Hour)
	for _, query := range []string{"好的", "继续吧", "先查明清楚吧。", "OK, thanks"} {
		bundle, err := p.Recall(context.Background(), model.RecallRequest{
			Identity: model.IdentityScope{TenantID: "team", AgentID: "agent", UserID: "user"}, Query: query,
		})
		if err != nil || len(bundle.Items) != 0 {
			t.Fatalf("%q: bundle=%#v err=%v", query, bundle, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("topicless followups made %d search calls", calls.Load())
	}
}

func TestRecallRanksSkillPurposeBeforeIncidentalBodyMatches(t *testing.T) {
	var getCalls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v3/skill/search":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["top_k"].(float64) <= 2 {
				t.Error("search must consider candidates beyond the two injected skills")
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[
			{"team_id":"team","owner_agent_id":"agent","owner_user_id":"user","skill_id":"incidental-a","name":"cli-upgrade","description":"检查命令行版本","version":1,"score":18},
			{"team_id":"team","owner_agent_id":"agent","owner_user_id":"user","skill_id":"incidental-b","name":"refund-audit","description":"支付退款核查","version":1,"score":17},
			{"team_id":"team","owner_agent_id":"agent","owner_user_id":"user","skill_id":"incidental-c","name":"warehouse-query","description":"仓库库存查询","version":1,"score":16},
			{"team_id":"team","owner_agent_id":"agent","owner_user_id":"user","skill_id":"memory-cost","name":"memory-extraction-cost","description":"记忆抽取 token 消耗排查","version":1,"score":15}]}}`))
		case "/v3/skill/get":
			getCalls.Add(1)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			content := "无关的历史操作说明"
			if body["skill_id"] == "memory-cost" {
				content = "记忆抽取应先检查批次与输入大小。"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"skill_id": body["skill_id"], "version": body["version"], "team_id": "team", "owner_agent_id": "agent", "owner_user_id": "user", "content": content}})
		case "/v3/atomic/search":
			_, _ = w.Write([]byte(`{"code":0,"data":{"items":[{"id":"fact","content":"当前抽取间隔为一小时"}]}}`))
		}
	}))
	defer server.Close()
	p := newTestProvider(t, server.URL)
	p.enableSkills(time.Hour)
	bundle, err := p.Recall(context.Background(), model.RecallRequest{
		Identity: model.IdentityScope{TenantID: "team", AgentID: "agent", UserID: "user"},
		Query:    "这个记忆抽取 token 消耗怎么降低？", IncludeAgentShared: true, MaxItems: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bundle.Items) == 0 || !strings.HasPrefix(bundle.Items[0].ID, "skill:memory-cost@") {
		t.Fatalf("relevant skill was displaced: %#v", bundle.Items)
	}
	if getCalls.Load() > 2 {
		t.Fatalf("fetched %d skill bodies; only selected skills should be fetched", getCalls.Load())
	}
}
