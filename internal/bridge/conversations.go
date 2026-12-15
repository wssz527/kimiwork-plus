package bridge

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/ledger"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

func (n *Native) readWorkConversations(ctx context.Context) (any, error) {
	if n.workUsage != nil {
		if n.workUsage.Sync() > 0 && n.service != nil {
			n.service.InvalidateState("usage")
		}
	}
	list := n.controller.WorkConversations(ctx)
	var totals map[string]ledger.ConversationTotal
	if n.gateway != nil && n.gateway.usage != nil {
		totals = n.gateway.usage.ConversationTotals()
	}
	if len(totals) > 0 && len(list.Conversations) > 0 {
		enriched := make([]kimi.WorkConversation, len(list.Conversations))
		for i, conv := range list.Conversations {
			var total ledger.ConversationTotal
			seen := map[string]bool{}
			for _, id := range []string{conv.ConversationID, conv.ConversationKey, conv.KernelSessionID} {
				if id != "" && !seen[id] {
					seen[id] = true
					total.Add(totals[id])
				}
			}
			conv.TotalTokens, conv.RequestCount = total.TotalTokens, total.RequestCount
			if !total.MixedPrices && total.EstimatedCost > 0 {
				conv.EstimatedCost = &total.EstimatedCost
				if currency, ok := strings.CutPrefix(total.PriceSource, protocol.BudgetSourcePrefix); ok {
					conv.Currency = currency
				}
			}
			enriched[i] = conv
		}
		list.Conversations = enriched
	}
	return list, nil
}

func (n *Native) findKnownWorkConversation(ctx context.Context, conversationKey string) (kimi.WorkConversation, bool) {
	key := strings.TrimSpace(conversationKey)
	if key == "" {
		return kimi.WorkConversation{}, false
	}
	list := n.controller.WorkConversations(ctx)
	for _, conv := range list.Conversations {
		if conv.ConversationKey == key || (conv.ConversationID != "" && conv.ConversationID == key) {
			return conv, true
		}
	}
	return kimi.WorkConversation{}, false
}

func (n *Native) searchWorkConversations(ctx context.Context, in core.Document) (any, error) {
	query, ok := in["query"].(string)
	if !ok {
		return nil, errors.New("invalid_conversation_search")
	}
	query = strings.TrimSpace(query)
	if len([]rune(query)) > 200 {
		return nil, errors.New("invalid_conversation_search")
	}
	limit := 50
	if rawLimit, exists := in["limit"]; exists && rawLimit != nil {
		switch v := rawLimit.(type) {
		case float64:
			limit = int(v)
		case int:
			limit = v
		default:
			return nil, errors.New("invalid_conversation_search")
		}
		if limit < 1 {
			limit = 1
		}
		if limit > 200 {
			limit = 200
		}
	}
	if query == "" {
		return core.Document{"ok": true, "query": "", "matches": []kimi.ConversationBodyMatch{}}, nil
	}
	list := n.controller.WorkConversations(ctx)
	searchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	matches, err := kimi.SearchConversationBodies(searchCtx, list.Conversations, query, limit)
	if err != nil {
		return nil, err
	}
	if matches == nil {
		matches = []kimi.ConversationBodyMatch{}
	}
	return core.Document{"ok": true, "query": query, "matches": matches}, nil
}

func (n *Native) exportWorkConversation(ctx context.Context, in core.Document) (any, error) {
	key := strings.TrimSpace(core.String(in["conversationKey"]))
	if key == "" {
		return nil, errors.New("conversation_not_found")
	}
	conv, ok := n.findKnownWorkConversation(ctx, key)
	if !ok {
		return nil, errors.New("conversation_not_found")
	}
	if strings.TrimSpace(conv.KernelRecordsPath) == "" {
		return nil, errors.New("conversation_records_missing")
	}
	format := strings.TrimSpace(core.String(in["format"]))
	if format == "" {
		format = "markdown"
	}
	if format != "markdown" && format != "html" {
		return nil, errors.New("invalid_conversation_export")
	}
	includeThinking, _ := in["includeThinking"].(bool)
	includeTools, _ := in["includeTools"].(bool)
	redactSecrets := true
	if rawRedact, exists := in["redactSecrets"]; exists {
		if v, valid := rawRedact.(bool); valid {
			redactSecrets = v
		} else {
			return nil, errors.New("invalid_conversation_export")
		}
	}
	saveToFile, _ := in["saveToFile"].(bool)

	result, err := kimi.ExportConversation(ctx, conv, kimi.ConversationExportOptions{
		Format:          format,
		IncludeThinking: includeThinking,
		IncludeTools:    includeTools,
		RedactSecrets:   redactSecrets,
	})
	if err != nil {
		return nil, err
	}
	savedPath := ""
	if saveToFile && n.service != nil {
		dir, dirErr := n.service.exportDirectory()
		if dirErr != nil {
			return nil, dirErr
		}
		savedPath, err = kimi.SaveExportFile(dir, result.SuggestedName, result.Content)
		if err != nil {
			return nil, errors.New("export_write_failed")
		}
	}
	return core.Document{
		"ok":            true,
		"format":        result.Format,
		"suggestedName": result.SuggestedName,
		"content":       result.Content,
		"turnCount":     result.TurnCount,
		"redactedCount": result.RedactedCount,
		"savedPath":     savedPath,
	}, nil
}

func (n *Native) openWorkConversationWorkspace(ctx context.Context, in core.Document) (any, error) {
	key := strings.TrimSpace(core.String(in["conversationKey"]))
	if key == "" {
		return nil, errors.New("conversation_not_found")
	}
	conv, ok := n.findKnownWorkConversation(ctx, key)
	if !ok {
		return nil, errors.New("conversation_not_found")
	}
	if strings.TrimSpace(conv.WorkspacePath) == "" {
		return nil, errors.New("workspace_path_missing")
	}
	if err := kimi.OpenWorkspaceDirectory(ctx, conv.WorkspacePath); err != nil {
		return nil, err
	}
	return core.Document{"ok": true, "workspacePath": conv.WorkspacePath}, nil
}

func (n *Native) handleSidebarMenuAction(ctx context.Context, req kimi.SidebarMenuRequest) (any, error) {
	conv, ok := n.findKnownWorkConversation(ctx, req.ConversationKey)
	if !ok {
		return map[string]any{"ok": false, "error": "conversation_not_found"}, nil
	}
	switch req.Type {
	case "copy_id":
		id := strings.TrimSpace(conv.ConversationID)
		if id == "" {
			id = strings.TrimSpace(conv.ConversationKey)
		}
		if id == "" {
			return map[string]any{"ok": false, "error": "conversation_not_found"}, nil
		}
		return map[string]any{"ok": true, "text": id, "label": "已复制会话 ID"}, nil
	case "copy_path":
		path := strings.TrimSpace(conv.KernelRecordsPath)
		if path == "" {
			return map[string]any{"ok": false, "error": "records_path_missing"}, nil
		}
		return map[string]any{"ok": true, "text": path, "label": "已复制记录路径（wire.jsonl）"}, nil
	default:
		return map[string]any{"ok": false, "error": "invalid_sidebar_action"}, nil
	}
}

func (n *Native) rebindWorkConversations(ctx context.Context, in core.Document) (any, error) {
	request, err := parseConversationRebind(in)
	if err != nil {
		return nil, err
	}
	const action = "rebind-conversations"
	id, err := n.beginOperation(ctx, action)
	if err != nil {
		if ctx.Err() != nil {
			err = errors.New("conversation_rebind_cancelled")
		}
		return nil, err
	}
	n.logOperationStarted(id, action)
	defer func() { n.finishOperation(id, "done", nil, err) }()

	if ctx.Err() != nil {
		err = errors.New("conversation_rebind_cancelled")
		return nil, err
	}
	stopCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var result kimi.ConversationRebindResult
	result, err = n.controller.RebindWorkConversations(stopCtx, request)
	return result, err
}

func parseConversationRebind(in core.Document) (kimi.ConversationRebindRequest, error) {
	invalid := errors.New("invalid_conversation_rebind")
	rows, hasKeys := in["conversationKeys"].([]any)
	alias, hasAlias := in["targetModelAlias"].(string)
	migrate, hasMigration := in["migratePreviousAlias"].(bool)
	_, keysPresent := in["conversationKeys"]
	_, migrationPresent := in["migratePreviousAlias"]
	_, aliasPresent := in["targetModelAlias"]
	if (aliasPresent && (!hasAlias || alias == "")) || (!aliasPresent && !migrate) || (keysPresent && !hasKeys) || (migrationPresent && !hasMigration) || migrate == hasKeys {
		return kimi.ConversationRebindRequest{}, invalid
	}
	request := kimi.ConversationRebindRequest{TargetModelAlias: alias, MigratePreviousAlias: migrate, ConversationKeys: make([]string, 0, len(rows))}
	for _, row := range rows {
		key, valid := row.(string)
		if !valid {
			return kimi.ConversationRebindRequest{}, invalid
		}
		request.ConversationKeys = append(request.ConversationKeys, key)
	}
	if value, present := in["thinkingLevel"]; present {
		level, valid := value.(string)
		if !valid || (alias == "" && level != "") {
			return kimi.ConversationRebindRequest{}, invalid
		}
		request.ThinkingLevel = level
	}
	if value, present := in["restartKimi"]; present {
		restart, valid := value.(bool)
		if !valid {
			return kimi.ConversationRebindRequest{}, invalid
		}
		request.RestartKimi = restart
	}
	return request, nil
}
