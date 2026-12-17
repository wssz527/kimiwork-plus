package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/quota"
)

const (
	accountQuotaCacheTTL     = 45 * time.Second
	accountQuotaMaxInFlight  = 3
	accountQuotaFetchTimeout = 8 * time.Second
)

type accountQuotaEntry struct {
	AccountID   string                  `json:"accountId"`
	Name        string                  `json:"name"`
	Current     bool                    `json:"current"`
	Status      string                  `json:"status"`
	ErrorReason string                  `json:"errorReason,omitempty"`
	Windows     []quota.CodeUsageWindow `json:"windows"`
	Wallet      *quota.CodeUsageWallet  `json:"wallet,omitempty"`
	ObservedAt  string                  `json:"observedAt,omitempty"`
	Cached      bool                    `json:"cached"`
	fetchedAt   time.Time
	accountTag  string
}

type accountQuotaRequest struct {
	ref   string
	done  chan struct{}
	entry accountQuotaEntry
}

type accountQuotaCache struct {
	mu              sync.Mutex
	entries         map[string]*accountQuotaRequest
	slots           chan struct{}
	now             func() time.Time
	fetch           func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int)
	fetchMembership func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int)
}

func newAccountQuotaCache() *accountQuotaCache {
	client := &http.Client{
		Timeout:       accountQuotaFetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &accountQuotaCache{
		entries: map[string]*accountQuotaRequest{},
		slots:   make(chan struct{}, accountQuotaMaxInFlight),
		now:     time.Now,
		fetch: func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int) {
			return quota.FetchCodeUsageForKey(ctx, client, apiKey)
		},
		fetchMembership: func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int) {
			return quota.FetchWorkMembershipQuota(ctx, client, tokens)
		},
	}
}

func extractAccountWebTokens(raw json.RawMessage) []string {
	var session kimi.AccountSession
	if json.Unmarshal(raw, &session) != nil {
		return nil
	}
	out := make([]string, 0, 4)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, prev := range out {
			if prev == v {
				return
			}
		}
		out = append(out, v)
	}
	for _, field := range []string{"accessToken", "access_token"} {
		add(core.String(session.KimiWeb[field]))
	}
	for _, item := range session.LocalStorage {
		if item.Key == "access_token" || item.Key == "accessToken" {
			add(item.Value)
		}
	}
	for _, ck := range session.Cookies {
		if strings.EqualFold(strings.TrimSpace(ck.Name), "kimi-auth") {
			add(ck.Value)
		}
	}
	return out
}

func (n *Native) currentWorkWebTokens() []string {
	out := make([]string, 0, 6)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		for _, prev := range out {
			if prev == v {
				return
			}
		}
		out = append(out, v)
	}
	if n != nil && n.controller != nil {
		for _, tok := range n.controller.KimiWebTokens() {
			add(tok)
		}
	}
	if n != nil && n.accounts != nil && n.accounts.vault != nil {
		vault := n.accounts.vault
		vault.mu.Lock()
		idx, err := vault.read()
		vault.mu.Unlock()
		if err == nil && idx.CurrentID != "" {
			if raw, rawErr := vault.sessionBackground(idx.CurrentID); rawErr == nil {
				for _, tok := range extractAccountWebTokens(raw) {
					add(tok)
				}
			}
		}
	}
	return out
}

func (c *accountQuotaCache) invalidate(accountID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if accountID == "" {
		clear(c.entries)
		return
	}
	delete(c.entries, accountID)
}

func extractAccountCodeKey(raw json.RawMessage) string {
	var session kimi.AccountSession
	if json.Unmarshal(raw, &session) != nil {
		return ""
	}
	for _, field := range []string{"apiKey", "api_key"} {
		if key := strings.TrimSpace(core.String(session.KimiCode[field])); key != "" {
			return key
		}
	}
	return ""
}

func (c *accountQuotaCache) read(ctx context.Context, vault *accountVault, row accountRecord, force bool) accountQuotaEntry {
	cancelled := accountQuotaEntry{Status: "error", ErrorReason: "cancelled", Windows: []quota.CodeUsageWindow{}}
	for ctx.Err() == nil {
		c.mu.Lock()
		prev := c.entries[row.ID]
		if prev != nil && prev.ref == row.CredentialRef {
			select {
			case <-prev.done:
				if !force && c.now().Sub(prev.entry.fetchedAt) < accountQuotaCacheTTL {
					entry := prev.entry
					entry.Cached = true
					c.mu.Unlock()
					return entry
				}
			default:
				c.mu.Unlock()
				select {
				case <-prev.done:
					if prev.entry.ErrorReason == "cancelled" {
						continue
					}
					return prev.entry
				case <-ctx.Done():
					return cancelled
				}
			}
		}
		req := &accountQuotaRequest{ref: row.CredentialRef, done: make(chan struct{})}
		c.entries[row.ID] = req
		c.mu.Unlock()

		select {
		case c.slots <- struct{}{}:
			req.entry = c.fetchAccount(ctx, vault, row)
			<-c.slots
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			req.entry = cancelled
		}
		c.mu.Lock()
		if c.entries[row.ID] == req && req.entry.fetchedAt.IsZero() {
			delete(c.entries, row.ID)
		}
		close(req.done)
		c.mu.Unlock()
		return req.entry
	}
	return cancelled
}

func (c *accountQuotaCache) fetchAccount(ctx context.Context, vault *accountVault, row accountRecord) accountQuotaEntry {
	entry := accountQuotaEntry{Windows: []quota.CodeUsageWindow{}}
	raw, err := vault.sessionBackground(row.ID)
	if err != nil {
		entry.Status, entry.ErrorReason = "credentials_unavailable", core.ErrorCode(err)
		return entry
	}
	key := extractAccountCodeKey(raw)
	webTokens := extractAccountWebTokens(raw)
	if key == "" && len(webTokens) == 0 {
		entry.Status, entry.fetchedAt = "not_configured", c.now()
		return entry
	}
	fetchCtx, cancel := context.WithTimeout(ctx, accountQuotaFetchTimeout)
	defer cancel()

	var (
		codePayload quota.CodeUsagePayload
		codeErr     string
		codeStatus  *int
	)
	if key != "" && c.fetch != nil {
		codePayload, codeErr, codeStatus = c.fetch(fetchCtx, key)
	}

	var (
		memberWindows []quota.CodeUsageWindow
		memberErr     string
		memberStatus  *int
	)
	if len(webTokens) > 0 && c.fetchMembership != nil {
		memberWindows, memberErr, memberStatus = c.fetchMembership(fetchCtx, webTokens)
	}

	merged := make([]quota.CodeUsageWindow, 0, len(memberWindows)+len(codePayload.Windows))
	if codeErr == "" && len(codePayload.Windows) > 0 {
		merged = append(merged, codePayload.Windows...)
	}
	if memberErr == "" && len(memberWindows) > 0 {
		merged = mergeBridgeQuotaWindows(merged, memberWindows)
	}

	if len(merged) > 0 || (codeErr == "" && codePayload.Wallet != nil) {
		entry.Status, entry.fetchedAt = "ok", c.now()
		if key != "" {
			entry.accountTag = quota.AccountTag(key)
		}
		entry.ObservedAt = entry.fetchedAt.UTC().Format(time.RFC3339)
		entry.Windows = merged
		if codeErr == "" {
			entry.Wallet = codePayload.Wallet
		}
		return entry
	}

	if codeErr == "invalid_response" {
		// Free accounts often receive HTTP 200 with empty `usages` from /coding/v1/usages.
		// Surface a clear free-account hint instead of a scary schema-mismatch error.
		entry.Status, entry.ErrorReason = "error", "free_account_quota_pending"
		return entry
	}
	if codeErr != "" {
		entry.Status, entry.ErrorReason = "error", codeErr
		if codeStatus != nil && (*codeStatus == http.StatusUnauthorized || *codeStatus == http.StatusForbidden) {
			entry.Status, entry.ErrorReason = "expired", "account_credentials_rejected"
			entry.fetchedAt = c.now()
		}
		return entry
	}
	if memberErr != "" {
		if memberErr == "empty_membership_quota" {
			entry.Status, entry.ErrorReason = "error", "free_account_quota_pending"
			return entry
		}
		entry.Status, entry.ErrorReason = "error", memberErr
		if memberStatus != nil && (*memberStatus == http.StatusUnauthorized || *memberStatus == http.StatusForbidden) {
			entry.Status, entry.ErrorReason = "expired", "account_credentials_rejected"
			entry.fetchedAt = c.now()
		}
		return entry
	}
	entry.Status, entry.fetchedAt = "not_configured", c.now()
	return entry
}

func (n *Native) readAccountQuotas(ctx context.Context, forceRefresh bool) (core.Document, error) {
	if n.accounts == nil || n.accounts.vault == nil {
		return core.Document{"accounts": []accountQuotaEntry{}, "available": false, "reason": "account_switch_unavailable"}, nil
	}
	n.mu.Lock()
	if n.accountQuotas == nil {
		n.accountQuotas = newAccountQuotaCache()
	}
	cache := n.accountQuotas
	n.mu.Unlock()
	vault := n.accounts.vault
	vault.mu.Lock()
	index, err := vault.read()
	vault.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*accountQuotaFetchTimeout)
	defer cancel()
	stop := context.AfterFunc(n.backgroundContext(context.Background()), cancel)
	defer stop()
	results := make([]accountQuotaEntry, len(index.Accounts))
	var wg sync.WaitGroup
	for i, row := range index.Accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i] = cache.read(ctx, vault, row, forceRefresh)
		}()
	}
	wg.Wait()
	vault.mu.Lock()
	latest, err := vault.read()
	vault.mu.Unlock()
	if err != nil {
		return nil, err
	}
	var live quota.CodeUsageState
	if n.quota != nil && n.quota.code != nil {
		live = n.quota.code.State()
	}
	var liveWorkWindows []quota.CodeUsageWindow
	if n.controller != nil {
		needLiveCurrent := false
		for i, row := range index.Accounts {
			if row.ID == latest.CurrentID {
				e := results[i]
				if e.Status != "ok" || !containsQuotaWindowKey(e.Windows, "limit_month_total") {
					needLiveCurrent = true
				}
				break
			}
		}
		if needLiveCurrent {
			cdpCtx, cdpCancel := context.WithTimeout(ctx, 3*time.Second)
			if status, cdpErr := n.controller.AccountQuotaStatus(cdpCtx); cdpErr == nil && !status.Empty() {
				liveWorkWindows = convertWorkQuotaWindows(status)
			}
			cdpCancel()
		}
	}
	out := make([]accountQuotaEntry, 0, len(results))
	for i, row := range index.Accounts {
		for _, current := range latest.Accounts {
			if current.ID != row.ID || current.CredentialRef != row.CredentialRef {
				continue
			}
			entry := results[i]
			entry.AccountID, entry.Name, entry.Current = row.ID, current.Name, row.ID == latest.CurrentID
			if entry.Current {
				if live.Status == "ok" && !live.Stale && live.ReadingSource != nil && *live.ReadingSource == quota.CodeSourceWork &&
					(entry.accountTag == "" || live.AccountMasked == nil || *live.AccountMasked == entry.accountTag || *live.AccountMasked == "work-session") {
					entry.Windows = mergeBridgeQuotaWindows(entry.Windows, live.Windows)
					if len(entry.Windows) > 0 && entry.Status != "ok" {
						entry.Status = "ok"
						entry.ErrorReason = ""
						if live.ObservedAt != nil {
							entry.ObservedAt = *live.ObservedAt
						}
					}
				}
				if len(liveWorkWindows) > 0 {
					entry.Windows = mergeBridgeQuotaWindows(entry.Windows, liveWorkWindows)
					if len(entry.Windows) > 0 && entry.Status != "ok" {
						entry.Status = "ok"
						entry.ErrorReason = ""
						entry.ObservedAt = time.Now().UTC().Format(time.RFC3339)
					}
				}
			}
			out = append(out, entry)
			break
		}
	}
	return core.Document{"available": true, "accounts": out, "ttlMs": accountQuotaCacheTTL.Milliseconds()}, nil
}
