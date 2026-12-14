package tencentdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
	"unicode/utf16"

	"mlink/internal/memorycontext"
	"mlink/internal/model"
)

type Provider struct {
	client *Client
	skills *skillLifecycle
}

type memoryCoreMessage struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp,omitempty"`
}

const (
	officialConversationContentUnits = 8192
	officialSearchQueryUnits         = 2048
	officialConversationMaxMessages  = 100
)

func NewProvider(client *Client) *Provider {
	return &Provider{client: client}
}

func (p *Provider) CaptureTurn(ctx context.Context, turn model.Turn) (model.WriteReceipt, error) {
	if err := turn.Identity.ValidateForCapture(); err != nil {
		return model.WriteReceipt{}, err
	}
	if p == nil || p.client == nil {
		return model.WriteReceipt{}, errors.New("TencentDB provider is not initialized")
	}
	if len(turn.Messages) == 0 {
		return model.WriteReceipt{}, errors.New("capture turn requires at least one message")
	}

	messages := make([]memoryCoreMessage, 0, len(turn.Messages))
	for i, message := range turn.Messages {
		if message.Role != "user" && message.Role != "assistant" {
			return model.WriteReceipt{}, fmt.Errorf("message %d has unsupported role %q", i, message.Role)
		}
		if strings.TrimSpace(message.Content) == "" {
			return model.WriteReceipt{}, fmt.Errorf("message %d has empty content", i)
		}
		for _, content := range splitByUTF16Units(message.Content, officialConversationContentUnits) {
			converted := memoryCoreMessage{Role: message.Role, Content: content}
			if !message.OccurredAt.IsZero() {
				converted.Timestamp = message.OccurredAt.UTC().Format("2006-01-02T15:04:05.999999999Z07:00")
			}
			messages = append(messages, converted)
		}
	}
	if len(messages) > officialConversationMaxMessages {
		return model.WriteReceipt{}, errors.New("capture turn exceeds MemoryCore's 100-message request limit")
	}

	request := struct {
		TeamID    string              `json:"team_id"`
		AgentID   string              `json:"agent_id"`
		UserID    string              `json:"user_id"`
		SessionID string              `json:"session_id"`
		Messages  []memoryCoreMessage `json:"messages"`
	}{
		TeamID:    turn.Identity.TenantID,
		AgentID:   turn.Identity.AgentID,
		UserID:    turn.Identity.UserID,
		SessionID: turn.Identity.SessionID,
		Messages:  messages,
	}
	var response struct {
		AcceptedIDs []string `json:"accepted_ids"`
	}
	if err := p.client.post(ctx, "/v3/conversation/add", request, &response); err != nil {
		return model.WriteReceipt{}, err
	}
	receipt := model.WriteReceipt{
		State:        model.WriteAccepted,
		ProviderRefs: response.AcceptedIDs,
		ReplaySafe:   false,
	}
	if p.skills != nil {
		if err := p.skills.captureTurn(ctx, turn.Identity, messages); err != nil {
			receipt.Warnings = append(receipt.Warnings, "MemoryCore Skill capture unavailable")
		}
	}
	return receipt, nil
}

func (p *Provider) Recall(ctx context.Context, request model.RecallRequest) (model.ContextBundle, error) {
	if err := request.Identity.ValidateForRecall(); err != nil {
		return model.ContextBundle{}, err
	}
	if p == nil || p.client == nil {
		return model.ContextBundle{}, errors.New("TencentDB provider is not initialized")
	}
	if strings.TrimSpace(request.Query) == "" {
		return model.ContextBundle{}, errors.New("recall query is empty")
	}
	request.Query = memorycontext.Query(request.Query)
	if request.Query == "" {
		return model.ContextBundle{}, nil
	}

	limit := request.MaxItems
	if limit <= 0 {
		limit = 5
	}
	if limit > 20 {
		limit = 20
	}

	type recallResult struct {
		items []model.ContextItem
		err   error
	}
	l1Results := make(chan recallResult, 1)
	go func() {
		items, err := p.recallL1(ctx, request, limit)
		l1Results <- recallResult{items: items, err: err}
	}()
	var skillResults chan recallResult
	if p.skills != nil && request.AllowsAgentScope() {
		skillCtx := ctx
		if request.DedicatedAgent {
			var cancel context.CancelFunc
			skillCtx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
		}
		skillResults = make(chan recallResult, 1)
		go func() {
			items, err := p.skills.recallCandidates(skillCtx, request, min(limit, maximumSkillRecallItems), 20)
			skillResults <- recallResult{items: items, err: err}
		}()
	}
	l1 := <-l1Results
	if l1.err != nil {
		return model.ContextBundle{}, l1.err
	}
	var skills recallResult
	if skillResults != nil {
		skills = <-skillResults
	}
	bundle := model.ContextBundle{}
	seen := make(map[string]struct{}, limit)
	// Keep room for each layer of a dedicated space, even on a full L1 page.
	primaryLimit := limit
	if request.DedicatedAgent && limit >= 4 {
		primaryLimit -= 2
	}
	firstSkill := min(1, len(skills.items))
	appendUniqueItems(&bundle, seen, skills.items[:firstSkill], limit)
	appendUniqueItems(&bundle, seen, l1.items, primaryLimit)
	appendUniqueItems(&bundle, seen, skills.items[firstSkill:], primaryLimit)
	if skills.err != nil {
		bundle.Partial = true
		bundle.Warnings = append(bundle.Warnings, "Skill recall unavailable")
	}
	if !request.AllowsAgentScope() || len(bundle.Items) >= limit {
		return bundle, nil
	}

	type sharedResult struct {
		layer string
		items []model.ContextItem
		err   error
	}
	// Shared documents are optional and can be very large. Reserve time
	// inside the 800 ms hook deadline for the primary search and IPC.
	sharedCtx, cancelShared := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancelShared()
	results := make(chan sharedResult, 2)
	remaining := limit - len(bundle.Items)
	go func() {
		items, err := p.recallL2(sharedCtx, request, remaining)
		results <- sharedResult{layer: "L2", items: items, err: err}
	}()
	go func() {
		items, err := p.recallL3(sharedCtx, request)
		results <- sharedResult{layer: "L3", items: items, err: err}
	}()

	shared := make(map[string]sharedResult, 2)
collect:
	for range 2 {
		select {
		case result := <-results:
			shared[result.layer] = result
		case <-sharedCtx.Done():
			break collect
		}
	}
	if err := ctx.Err(); err != nil {
		return model.ContextBundle{}, err
	}
	for _, layer := range []string{"L2", "L3"} {
		result, ready := shared[layer]
		if !ready || result.err != nil {
			bundle.Partial = true
			bundle.Warnings = append(bundle.Warnings, fmt.Sprintf("%s recall unavailable", result.layer))
			continue
		}
		layerLimit := limit
		if request.DedicatedAgent && layer == "L2" && len(shared["L3"].items) > 0 && remaining > 1 {
			layerLimit--
		}
		appendUniqueItems(&bundle, seen, result.items, layerLimit)
	}
	if primaryLimit < limit {
		appendUniqueItems(&bundle, seen, l1.items, limit)
		appendUniqueItems(&bundle, seen, skills.items, limit)
	}
	return bundle, nil
}

type memoryOrigin struct {
	TeamID  string `json:"team_id"`
	AgentID string `json:"agent_id"`
}

func (o memoryOrigin) matches(r model.RecallRequest) bool {
	if !r.DedicatedAgent && o.TeamID == "" && o.AgentID == "" {
		return true
	}
	return o.TeamID == r.Identity.TenantID && o.AgentID == r.Identity.AgentID
}

func (p *Provider) recallL1(ctx context.Context, request model.RecallRequest, limit int) ([]model.ContextItem, error) {
	body := recallScopeBody(request)
	body["query"] = compactUTF16(request.Query, officialSearchQueryUnits)
	body["limit"] = limit
	var response struct {
		Items []struct {
			memoryOrigin
			UserID    string   `json:"user_id"`
			ID        string   `json:"id"`
			Type      string   `json:"type"`
			Content   string   `json:"content"`
			CreatedAt string   `json:"created_at"`
			UpdatedAt string   `json:"updated_at"`
			Score     *float64 `json:"score"`
		} `json:"items"`
	}
	if err := p.client.post(ctx, "/v3/atomic/search", body, &response); err != nil {
		return nil, err
	}
	items := make([]model.ContextItem, 0, len(response.Items))
	for _, item := range response.Items {
		if !item.matches(request) || strings.TrimSpace(item.ID) == "" ||
			((request.DedicatedAgent || item.UserID != "") && item.UserID != request.Identity.UserID) {
			continue
		}
		items = append(items, model.ContextItem{
			ID:        "l1:" + item.ID,
			Kind:      item.Type,
			Scope:     model.ScopeUser,
			Text:      item.Content,
			CreatedAt: parseTime(item.CreatedAt),
			UpdatedAt: parseTime(item.UpdatedAt),
			Score:     item.Score,
			Source:    "tencentdb:l1/" + item.ID,
		})
	}
	return items, nil
}

func utf16Units(value string) int {
	units := 0
	for _, current := range value {
		units += utf16.RuneLen(current)
	}
	return units
}

func splitByUTF16Units(value string, limit int) []string {
	if utf16Units(value) <= limit {
		return []string{value}
	}
	var chunks []string
	var chunk strings.Builder
	units := 0
	for _, current := range value {
		currentUnits := utf16.RuneLen(current)
		if units > 0 && units+currentUnits > limit {
			chunks = append(chunks, chunk.String())
			chunk.Reset()
			units = 0
		}
		chunk.WriteRune(current)
		units += currentUnits
	}
	if chunk.Len() > 0 {
		chunks = append(chunks, chunk.String())
	}
	return chunks
}

func compactUTF16(value string, limit int) string {
	if utf16Units(value) <= limit {
		return value
	}
	headLimit := limit / 2
	tailLimit := limit - headLimit
	return prefixUTF16(value, headLimit) + suffixUTF16(value, tailLimit)
}

func prefixUTF16(value string, limit int) string {
	units := 0
	end := 0
	for index, current := range value {
		currentUnits := utf16.RuneLen(current)
		if units+currentUnits > limit {
			break
		}
		units += currentUnits
		end = index + len(string(current))
	}
	return value[:end]
}

func suffixUTF16(value string, limit int) string {
	runes := []rune(value)
	units := 0
	start := len(runes)
	for index := len(runes) - 1; index >= 0; index-- {
		currentUnits := utf16.RuneLen(runes[index])
		if units+currentUnits > limit {
			break
		}
		units += currentUnits
		start = index
	}
	return string(runes[start:])
}

func (p *Provider) recallL2(ctx context.Context, request model.RecallRequest, limit int) ([]model.ContextItem, error) {
	body := recallScopeBody(request)
	var listed struct {
		Entries []struct {
			memoryOrigin
			Path    string `json:"path"`
			Summary string `json:"summary"`
		} `json:"entries"`
	}
	if err := p.client.post(ctx, "/v3/scenario/ls", body, &listed); err != nil {
		return nil, err
	}
	items := make([]model.ContextItem, 0, len(listed.Entries))
	readAttempts := 0
	for _, entry := range listed.Entries {
		if !entry.matches(request) || !fs.ValidPath(entry.Path) || entry.Path == "." || strings.Contains(entry.Path, "\\") || readAttempts >= limit {
			continue
		}
		// Older MemoryCore versions omit summaries. Keep the bounded read
		// fallback for those entries rather than requiring a new API.
		if strings.TrimSpace(entry.Summary) != "" {
			candidate := model.ContextItem{Text: entry.Path + " " + entry.Summary}
			if len(memorycontext.Select(request.Query, []model.ContextItem{candidate})) == 0 {
				continue
			}
		}
		readAttempts++
		readBody := recallScopeBody(request)
		readBody["path"] = entry.Path
		var file struct {
			memoryOrigin
			Path      string `json:"path"`
			Content   string `json:"content"`
			CreatedAt string `json:"created_at"`
			UpdatedAt string `json:"updated_at"`
		}
		if err := p.client.post(ctx, "/v3/scenario/read", readBody, &file); err != nil {
			return nil, err
		}
		if !file.matches(request) || (request.DedicatedAgent && file.Path != entry.Path) || strings.TrimSpace(file.Content) == "" {
			continue
		}
		items = append(items, model.ContextItem{
			ID:        "l2:" + entry.Path,
			Kind:      "scenario",
			Scope:     model.ScopeAgent,
			Text:      file.Content,
			CreatedAt: parseTime(file.CreatedAt),
			UpdatedAt: parseTime(file.UpdatedAt),
			Source:    "tencentdb:l2/" + entry.Path,
		})
	}
	return items, nil
}

func (p *Provider) recallL3(ctx context.Context, request model.RecallRequest) ([]model.ContextItem, error) {
	var file struct {
		memoryOrigin
		Content   string `json:"content"`
		CreatedAt string `json:"created_at"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := p.client.post(ctx, "/v3/core/read", recallScopeBody(request), &file); err != nil {
		return nil, err
	}
	if !file.matches(request) || strings.TrimSpace(file.Content) == "" {
		return nil, nil
	}
	return []model.ContextItem{{
		ID:        "l3:persona",
		Kind:      "profile",
		Scope:     model.ScopeAgent,
		Text:      file.Content,
		CreatedAt: parseTime(file.CreatedAt),
		UpdatedAt: parseTime(file.UpdatedAt),
		Source:    "tencentdb:l3/persona",
	}}, nil
}

func recallScopeBody(request model.RecallRequest) map[string]any {
	return map[string]any{
		"team_id":  request.Identity.TenantID,
		"agent_id": request.Identity.AgentID,
		"user_id":  request.Identity.UserID,
	}
}

func appendUniqueItems(bundle *model.ContextBundle, seen map[string]struct{}, items []model.ContextItem, limit int) {
	for _, item := range items {
		if len(bundle.Items) >= limit {
			return
		}
		if _, exists := seen[item.ID]; exists {
			continue
		}
		seen[item.ID] = struct{}{}
		bundle.Items = append(bundle.Items, item)
	}
}

func parseTime(value string) *time.Time {
	if value == "" {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil
	}
	return &parsed
}
