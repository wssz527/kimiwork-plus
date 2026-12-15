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
	accountQuotaCacheTTL     = 5 * time.Minute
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
	mu      sync.Mutex
	entries map[string]*accountQuotaRequest
	slots   chan struct{}
	now     func() time.Time
	fetch   func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int)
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
	}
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
	if key == "" {
		entry.Status, entry.fetchedAt = "not_configured", c.now()
		return entry
	}
	fetchCtx, cancel := context.WithTimeout(ctx, accountQuotaFetchTimeout)
	defer cancel()
	payload, code, status := c.fetch(fetchCtx, key)
	if code != "" {
		entry.Status, entry.ErrorReason = "error", code
		if status != nil && (*status == http.StatusUnauthorized || *status == http.StatusForbidden) {
			entry.Status, entry.ErrorReason = "expired", "account_credentials_rejected"
			entry.fetchedAt = c.now()
		}
		return entry
	}
	entry.Status, entry.fetchedAt, entry.accountTag = "ok", c.now(), quota.AccountTag(key)
	entry.ObservedAt = entry.fetchedAt.UTC().Format(time.RFC3339)
	entry.Windows = append(entry.Windows, payload.Windows...)
	entry.Wallet = payload.Wallet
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
	out := make([]accountQuotaEntry, 0, len(results))
	for i, row := range index.Accounts {
		for _, current := range latest.Accounts {
			if current.ID != row.ID || current.CredentialRef != row.CredentialRef {
				continue
			}
			entry := results[i]
			entry.AccountID, entry.Name, entry.Current = row.ID, current.Name, row.ID == latest.CurrentID
			if entry.Current && entry.accountTag != "" && live.Status == "ok" && !live.Stale && live.ReadingSource != nil && *live.ReadingSource == quota.CodeSourceWork && live.AccountMasked != nil && *live.AccountMasked == entry.accountTag {
				entry.Windows = mergeAccountQuotaWindows(entry.Windows, live.Windows)
			}
			out = append(out, entry)
			break
		}
	}
	return core.Document{"available": true, "accounts": out, "ttlMs": accountQuotaCacheTTL.Milliseconds()}, nil
}

func mergeAccountQuotaWindows(primary, supplement []quota.CodeUsageWindow) []quota.CodeUsageWindow {
	seen := make(map[string]bool, len(primary))
	out := make([]quota.CodeUsageWindow, 0, len(primary)+len(supplement))
	for _, w := range primary {
		seen[w.Key] = true
		out = append(out, w)
	}
	for _, w := range supplement {
		if !seen[w.Key] {
			seen[w.Key] = true
			out = append(out, w)
		}
	}
	return out
}
