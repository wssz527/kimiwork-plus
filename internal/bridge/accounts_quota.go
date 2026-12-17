package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
	"github.com/wssz527/kimiwork-plus/internal/quota"
)

const (
	accountQuotaCacheTTL          = 45 * time.Second
	accountQuotaMaxInFlight       = 3
	accountQuotaFetchTimeout      = 8 * time.Second
	accountQuotaSnapshotMaxAge    = 31 * 24 * time.Hour
	accountQuotaSnapshotsFilename = "account-quota-snapshots.json"
)

type accountQuotaSnapshot struct {
	Windows    []quota.CodeUsageWindow `json:"windows"`
	ObservedAt string                  `json:"observedAt"`
}

type accountQuotaEntry struct {
	AccountID         string                  `json:"accountId"`
	Name              string                  `json:"name"`
	Current           bool                    `json:"current"`
	Status            string                  `json:"status"`
	ErrorReason       string                  `json:"errorReason,omitempty"`
	Windows           []quota.CodeUsageWindow `json:"windows"`
	Wallet            *quota.CodeUsageWallet  `json:"wallet,omitempty"`
	ObservedAt        string                  `json:"observedAt,omitempty"`
	Cached            bool                    `json:"cached"`
	MonthlyCached     bool                    `json:"monthlyCached,omitempty"`
	MonthlyObservedAt string                  `json:"monthlyObservedAt,omitempty"`
	MonthlyPending    bool                    `json:"monthlyPending,omitempty"`
	fetchedAt         time.Time
	accountTag        string
}

type accountQuotaRequest struct {
	ref   string
	done  chan struct{}
	entry accountQuotaEntry
}

type accountQuotaCache struct {
	mu                   sync.Mutex
	entries              map[string]*accountQuotaRequest
	snapshots            map[string]accountQuotaSnapshot
	snapshotPath         string
	slots                chan struct{}
	now                  func() time.Time
	fetch                func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int)
	fetchMembership      func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int)
	diskTokensForAccount func(accountID string) []string
}

func newAccountQuotaCache() *accountQuotaCache {
	return newAccountQuotaCacheWithStore("")
}

func newAccountQuotaCacheWithStore(stateDir string) *accountQuotaCache {
	client := &http.Client{
		Timeout:       accountQuotaFetchTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	c := &accountQuotaCache{
		entries:   map[string]*accountQuotaRequest{},
		snapshots: map[string]accountQuotaSnapshot{},
		slots:     make(chan struct{}, accountQuotaMaxInFlight),
		now:       time.Now,
		fetch: func(ctx context.Context, apiKey string) (quota.CodeUsagePayload, string, *int) {
			return quota.FetchCodeUsageForKey(ctx, client, apiKey)
		},
		fetchMembership: func(ctx context.Context, tokens []string) ([]quota.CodeUsageWindow, string, *int) {
			return quota.FetchWorkMembershipQuota(ctx, client, tokens)
		},
	}
	if strings.TrimSpace(stateDir) != "" {
		c.snapshotPath = filepath.Join(stateDir, accountQuotaSnapshotsFilename)
		c.loadSnapshotsFromDisk()
	}
	return c
}

func (c *accountQuotaCache) loadSnapshotsFromDisk() {
	if c == nil || c.snapshotPath == "" {
		return
	}
	raw, err := core.ReadPrivateFile(c.snapshotPath, 256<<10)
	if err != nil {
		return
	}
	var disk map[string]accountQuotaSnapshot
	if json.Unmarshal(raw, &disk) != nil || disk == nil {
		return
	}
	c.mu.Lock()
	c.snapshots = disk
	c.mu.Unlock()
}

func extractMonthlySnapshotWindows(windows []quota.CodeUsageWindow) []quota.CodeUsageWindow {
	out := make([]quota.CodeUsageWindow, 0, 2)
	for _, w := range windows {
		if w.Key == "limit_month_total" || w.Key == "limit_month_code" {
			out = append(out, w)
		}
	}
	return out
}

func (c *accountQuotaCache) saveMonthlySnapshot(accountID string, windows []quota.CodeUsageWindow, observedAt time.Time) {
	if c == nil || strings.TrimSpace(accountID) == "" {
		return
	}
	monthly := extractMonthlySnapshotWindows(windows)
	if len(monthly) == 0 {
		return
	}
	if observedAt.IsZero() {
		observedAt = c.now()
	}
	snap := accountQuotaSnapshot{
		Windows:    monthly,
		ObservedAt: observedAt.UTC().Format(time.RFC3339),
	}
	c.mu.Lock()
	if c.snapshots == nil {
		c.snapshots = map[string]accountQuotaSnapshot{}
	}
	c.snapshots[accountID] = snap
	path := c.snapshotPath
	var snapshotCopy map[string]accountQuotaSnapshot
	if path != "" {
		snapshotCopy = make(map[string]accountQuotaSnapshot, len(c.snapshots))
		for k, v := range c.snapshots {
			snapshotCopy[k] = v
		}
	}
	c.mu.Unlock()
	if path != "" && snapshotCopy != nil {
		_ = core.AtomicJSON(path, snapshotCopy)
	}
}

func (c *accountQuotaCache) loadMonthlySnapshot(accountID string, now time.Time) ([]quota.CodeUsageWindow, string) {
	if c == nil || strings.TrimSpace(accountID) == "" {
		return nil, ""
	}
	c.mu.Lock()
	snap, ok := c.snapshots[accountID]
	c.mu.Unlock()
	if !ok || len(snap.Windows) == 0 {
		return nil, ""
	}
	if now.IsZero() {
		now = c.now()
	}
	if snap.ObservedAt != "" {
		if obs, err := time.Parse(time.RFC3339, snap.ObservedAt); err == nil && now.Sub(obs) > accountQuotaSnapshotMaxAge {
			return nil, ""
		}
	}
	valid := make([]quota.CodeUsageWindow, 0, len(snap.Windows))
	for _, w := range snap.Windows {
		if w.ResetAt != nil && strings.TrimSpace(*w.ResetAt) != "" {
			if rt, err := time.Parse(time.RFC3339, strings.TrimSpace(*w.ResetAt)); err == nil && rt.Before(now) {
				continue
			}
		}
		valid = append(valid, w)
	}
	if len(valid) == 0 {
		return nil, ""
	}
	return valid, snap.ObservedAt
}

func sessionRefreshTokenAlive(raw json.RawMessage, now time.Time) bool {
	var session kimi.AccountSession
	if json.Unmarshal(raw, &session) != nil {
		return false
	}
	life := kimi.InspectCredentialLifetime(session, now)
	if life.RefreshExpiresAt == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339, life.RefreshExpiresAt)
	return err == nil && exp.After(now)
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

func (n *Native) diskWorkWebTokensForAccount(targetAccountID string) []string {
	if n == nil || n.controller == nil || strings.TrimSpace(targetAccountID) == "" {
		return nil
	}
	userID, tokens := n.controller.KimiWebSessionTokens()
	if userID == "" || len(tokens) == 0 || accountID(userID) != targetAccountID {
		return nil
	}
	return tokens
}

func (n *Native) activeAccountIDForQuota() string {
	if n == nil || n.accounts == nil || n.accounts.vault == nil {
		return ""
	}
	vault := n.accounts.vault
	vault.mu.Lock()
	idx, err := vault.read()
	vault.mu.Unlock()
	if err != nil {
		return ""
	}
	if idx.PendingAccountID != "" {
		return idx.PendingAccountID
	}
	return idx.CurrentID
}

func (n *Native) recordCurrentWorkMonthlyWindows(windows []quota.CodeUsageWindow) {
	if n == nil || n.accountQuotas == nil || len(windows) == 0 {
		return
	}
	targetID := n.activeAccountIDForQuota()
	if targetID == "" {
		return
	}
	// Guard against cross-account snapshot bleed: if disk config names a different userId,
	// persist under that exact owning account ID instead.
	if n.controller != nil {
		if diskUserID, _ := n.controller.KimiWebSessionTokens(); diskUserID != "" {
			targetID = accountID(diskUserID)
		}
	}
	n.accountQuotas.saveMonthlySnapshot(targetID, windows, time.Now())
}

func (n *Native) cachedCurrentWorkMonthlyWindows() []quota.CodeUsageWindow {
	if n == nil || n.accountQuotas == nil {
		return nil
	}
	targetID := n.activeAccountIDForQuota()
	if targetID == "" {
		return nil
	}
	wins, _ := n.accountQuotas.loadMonthlySnapshot(targetID, time.Now())
	return wins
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
	var diskAccountID string
	if n != nil && n.controller != nil {
		diskUserID, toks := n.controller.KimiWebSessionTokens()
		if diskUserID != "" {
			diskAccountID = accountID(diskUserID)
		}
		for _, tok := range toks {
			add(tok)
		}
	}
	if n != nil && n.accounts != nil && n.accounts.vault != nil {
		vault := n.accounts.vault
		vault.mu.Lock()
		idx, err := vault.read()
		vault.mu.Unlock()
		activeID := idx.CurrentID
		if idx.PendingAccountID != "" {
			activeID = idx.PendingAccountID
		}
		if err == nil && activeID != "" && (diskAccountID == "" || diskAccountID == activeID) {
			if raw, rawErr := vault.sessionBackground(activeID); rawErr == nil {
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
	webTokens := make([]string, 0, 6)
	addWebTok := func(tok string) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return
		}
		for _, prev := range webTokens {
			if prev == tok {
				return
			}
		}
		webTokens = append(webTokens, tok)
	}
	if c.diskTokensForAccount != nil {
		for _, tok := range c.diskTokensForAccount(row.ID) {
			addWebTok(tok)
		}
	}
	for _, tok := range extractAccountWebTokens(raw) {
		addWebTok(tok)
	}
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

	now := c.now()
	if memberErr == "" && len(memberWindows) > 0 {
		c.saveMonthlySnapshot(row.ID, memberWindows, now)
	}

	merged := make([]quota.CodeUsageWindow, 0, len(memberWindows)+len(codePayload.Windows))
	if codeErr == "" && len(codePayload.Windows) > 0 {
		merged = append(merged, codePayload.Windows...)
	}
	if memberErr == "" && len(memberWindows) > 0 {
		merged = mergeBridgeQuotaWindows(merged, memberWindows)
	}

	refreshAlive := sessionRefreshTokenAlive(raw, now)
	if !containsQuotaWindowKey(merged, "limit_month_total") {
		if snapWins, snapObs := c.loadMonthlySnapshot(row.ID, now); len(snapWins) > 0 {
			merged = mergeBridgeQuotaWindows(merged, snapWins)
			entry.MonthlyCached = true
			entry.MonthlyObservedAt = snapObs
		} else if len(merged) > 0 && memberErr != "" && refreshAlive {
			entry.MonthlyPending = true
		}
	}

	if len(merged) > 0 || (codeErr == "" && codePayload.Wallet != nil) {
		entry.Status, entry.fetchedAt = "ok", now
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
			entry.fetchedAt = now
		}
		return entry
	}
	if memberErr != "" {
		if memberErr == "empty_membership_quota" {
			entry.Status, entry.ErrorReason = "error", "free_account_quota_pending"
			return entry
		}
		if memberStatus != nil && (*memberStatus == http.StatusUnauthorized || *memberStatus == http.StatusForbidden) {
			// Kimi Web accessToken expires in 15 minutes while refreshToken lives 90 days;
			// do not falsely report the account as logged out when refreshToken is still valid.
			if refreshAlive {
				entry.Status, entry.ErrorReason = "pending", "access_token_stale"
				entry.fetchedAt = now
				return entry
			}
			entry.Status, entry.ErrorReason = "expired", "account_credentials_rejected"
			entry.fetchedAt = now
			return entry
		}
		entry.Status, entry.ErrorReason = "error", memberErr
		return entry
	}
	entry.Status, entry.fetchedAt = "not_configured", now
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
	if len(liveWorkWindows) > 0 && latest.CurrentID != "" {
		cache.saveMonthlySnapshot(latest.CurrentID, liveWorkWindows, time.Now())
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
					if containsQuotaWindowKey(live.Windows, "limit_month_total") {
						entry.MonthlyPending = false
						entry.MonthlyCached = false
						cache.saveMonthlySnapshot(row.ID, live.Windows, time.Now())
					}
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
					if containsQuotaWindowKey(liveWorkWindows, "limit_month_total") {
						entry.MonthlyPending = false
						entry.MonthlyCached = false
					}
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
