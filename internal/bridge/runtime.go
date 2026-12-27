package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/ledger"
	"github.com/wssz527/kimiwork-plus/internal/protocol"
	"github.com/wssz527/kimiwork-plus/internal/quota"
)

type Runtime struct {
	mu               sync.RWMutex
	store            *core.Store
	keys             KeyStore
	token            string
	gateway          *protocol.Gateway
	inflight         atomic.Int64
	active           core.Document
	activeRev        string
	invalidate       func(...string)
	usage            *ledger.Ledger
	quota            *quota.Accounts
	loginMu          sync.Mutex
	budget           *budgetGate
	alerts           *alertStore
	instructionsPath string
}

func NewRuntime(dir string, store *core.Store, keys KeyStore) (*Runtime, error) {
	token, err := persistentToken(dir)
	if err != nil {
		return nil, err
	}
	usage, err := ledger.New(ledger.Options{File: filepath.Join(dir, "usage", "ledger.jsonl")})
	if err != nil {
		return nil, err
	}
	r := &Runtime{store: store, keys: keys, token: token, usage: usage, alerts: newAlertStore(), instructionsPath: filepath.Join(dir, "shared-instructions.md"),
		budget: newBudgetGate(usage, nil)}
	r.quota = quota.New(quota.Options{StateDir: filepath.Join(dir, "quota"), Credentials: r.credential, TransportFor: r.quotaTransport})
	d, _, err := store.Read()
	if err != nil {
		return nil, err
	}
	if err = r.Apply(d); err != nil {
		return nil, err
	}
	return r, nil
}
func persistentToken(dir string) (string, error) {
	path := filepath.Join(dir, "gateway-token.json")
	b, e := core.ReadPrivateFile(path, 4096)
	if errors.Is(e, os.ErrNotExist) {
		token := RandomKey()
		return token, core.AtomicJSON(path, map[string]string{"token": token})
	}
	if e != nil {
		return "", e
	}
	var d map[string]string
	if json.Unmarshal(b, &d) != nil || len(d["token"]) != 64 {
		return "", errors.New("invalid_gateway_token")
	}
	return d["token"], nil
}
func (r *Runtime) invalidateState(topics ...string) {
	r.mu.RLock()
	invalidate := r.invalidate
	r.mu.RUnlock()
	if invalidate != nil {
		invalidate(topics...)
	}
}

func (r *Runtime) Token() string { return r.token }
func (r *Runtime) credential(ref string) string {
	if r.keys == nil {
		return ""
	}
	d, _, e := r.store.Read()
	if e != nil {
		return ""
	}
	id := strings.TrimPrefix(ref, "connection:")
	if c := findConnection(d, id); c != nil && !providerLogin(c) {
		key, _ := credentialFor(c, r.keys)
		return key
	}
	return ""
}
func (r *Runtime) quotaTransport(ref, target string) (http.RoundTripper, error) {
	d, _, err := r.store.Read()
	if err != nil {
		return nil, err
	}
	conn := findConnection(d, strings.TrimPrefix(strings.TrimPrefix(ref, "connection:"), "provider:"))
	if conn == nil {
		return nil, errors.New("connection_unavailable")
	}
	client, err := proxyClientForConnection(d, r.keys, conn, target, "")
	if err != nil {
		return nil, err
	}
	return client.Transport, nil
}

func (r *Runtime) Apply(d core.Document) error {
	if e := core.Validate(d); e != nil {
		return e
	}
	models, e := protocol.ValidateModelsAny(core.Rows(d["models"]))
	if e != nil {
		return e
	}
	policy, e := protocol.ParseBudget(d["budget"])
	if e != nil {
		return e
	}
	prices, e := core.PriceTable(d)
	if e != nil {
		return e
	}
	endpoints := []protocol.Endpoint{}
	var providerAccounts []quota.ProviderAccount
	contexts := map[string]protocol.UsageContext{}
	for _, v := range core.Rows(d["connections"]) {
		c := core.Object(v)
		id := core.String(c["id"])
		base := core.String(c["baseURL"])
		preset := core.Preset(core.String(c["providerPresetId"]))
		optionalKey := core.PresetOptionalAPIKey(base, preset)
		key := ""
		if r.keys != nil {
			key, e = credentialFor(c, r.keys)
			if e != nil {
				continue
			}
		}
		if key == "" && !optionalKey {
			continue
		}
		if optionalKey && key == "local" {
			key = ""
		}
		protocols := []string{}
		for _, p := range core.Rows(c["protocols"]) {
			protocols = append(protocols, core.String(p))
		}
		effPolicy, effProxyURL, err := effectiveProxyForPolicy(d, r.keys, core.ConnectionProxyPolicy(c), base)
		if err != nil {
			continue
		}
		endpoint := protocol.Endpoint{ID: id, BaseURL: base, APIKey: key, Protocols: protocols, OptionalAPIKey: optionalKey, ProxyPolicy: effPolicy, ProxyURL: effProxyURL}
		endpoint.SessionHeader, endpoint.UserAgent = presetRequestHeaders(base, preset)
		if providerLogin(c) || c["providerPresetId"] == "opencode-go" && base == loginBase("opencode-go") {
			client, err := protocol.HTTPClientForProxy(base, effPolicy, effProxyURL, nil)
			if err != nil {
				return err
			}
			conn := cloneDocument(c)
			if providerLogin(c) && c["providerPresetId"] != "opendesign" {
				endpoint.Authorize = r.openCodeAuth(conn, client)
			}
			providerAccounts = append(providerAccounts, r.providerQuota(conn, client))
		}
		endpoints = append(endpoints, endpoint)
		contexts[id] = protocol.UsageContext{ConnectionID: optional(id), ProviderID: optional(core.String(c["providerPresetId"])), Account: optional(id), APIKeyID: optional(key)}
	}
	backend, e := protocol.NewBackend(endpoints, models)
	if e != nil {
		return e
	}
	resCfg := core.ReadResilienceSettings(d)
	resilience := protocol.ResiliencePolicy{
		Enabled:        resCfg.Enabled,
		RetryTransient: resCfg.RetryTransient,
		NotifyErrors:   resCfg.NotifyErrors,
	}
	g, e := protocol.NewGateway(protocol.Config{
		Backend: backend, Key: r.token, Inflight: &r.inflight,
		KimiK3Compatibility:  core.KimiK3Compatibility(d),
		InstructionsProvider: func() (string, error) { return core.ReadInstructions(r.instructionsPath) },
		RecordRequests:       true,
		UsageSink:            protocol.UsageSinkFunc(r.record),
		Budget:               r.budget,
		Resilience:           resilience,
		OnAlert: func(alert protocol.GatewayAlert) {
			if r.alerts != nil {
				r.alerts.Record(alert, resilience.Enabled && resilience.NotifyErrors)
			}
			r.invalidateState("alerts")
		},
		ResolveUsageContext: func(q protocol.UsageContextRequest) (protocol.UsageContext, error) {
			c := protocol.UsageContext{}
			if q.ConnectionID != nil {
				c = contexts[*q.ConnectionID]
			}
			session := q.Headers["x-session-id"]
			if session == "" {
				session = q.Headers["session_id"]
			}
			if session == "" {
				session = q.PromptCacheKey
			}
			c.ConversationID = optional(session)
			return c, nil
		}})
	if e != nil {
		return e
	}
	active := cloneDocument(d)
	activeRev := core.Revision(active)
	// The policy is applied together with the gateway, never before it: a
	// configuration that fails to build must leave the running policy untouched,
	// because a new limit with an old catalog would price the wrong models.
	r.mu.Lock()
	if r.quota != nil {
		r.quota.SetProviderAccounts(providerAccounts)
	}
	r.budget.configure(policy, prices)
	r.gateway = g
	r.active, r.activeRev = active, activeRev
	r.mu.Unlock()
	r.invalidateState("config")
	return nil
}
func presetRequestHeaders(base string, preset map[string]any) (sessionHeader, userAgent string) {
	if protocol.SameUpstreamOrigin(base, core.String(preset["baseURL"])) {
		sessionHeader = core.String(preset["sessionHeader"])
		if agent := core.String(preset["userAgent"]); agent != "" {
			userAgent = agent + "/" + Version
		}
	}
	return sessionHeader, userAgent
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
func (r *Runtime) record(e protocol.UsageEntry) error {
	entry := ledger.Entry{OperationID: e.OperationID, Source: e.Source, At: e.At, Status: e.Status, ModelID: optional(e.ModelID), ModelAlias: optional(e.ModelAlias), ConnectionID: e.ConnectionID, ProviderID: e.ProviderID, Account: e.Account, APIKeyID: e.APIKeyID, ConversationID: e.ConversationID, Protocol: optional(e.Protocol), UpstreamProtocol: optional(e.UpstreamProtocol), LatencyMS: e.LatencyMS, FirstByteMS: e.FirstByteMS, ErrorCode: optional(e.ErrorCode), PriceSource: e.PriceSource, EstimatedCost: e.EstimatedCost}
	if e.HTTPStatus != nil {
		n := int64(*e.HTTPStatus)
		entry.HTTPStatus = &n
	}
	if e.Usage != nil {
		entry.Usage = map[string]any{}
		for k, v := range map[string]*int64{"inputTokens": e.Usage.InputTokens, "outputTokens": e.Usage.OutputTokens, "totalTokens": e.Usage.TotalTokens, "cachedInputTokens": e.Usage.CachedInputTokens, "cacheWriteTokens": e.Usage.CacheWriteTokens} {
			if v != nil {
				entry.Usage[k] = *v
			}
		}
	}
	if result := r.usage.Record(entry); result.Changed {
		r.budget.invalidateSpendCache()
		r.invalidateState("usage")
	}
	return nil
}
func (r *Runtime) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.RLock()
	g := r.gateway
	r.mu.RUnlock()
	if g == nil {
		fail(w, errors.New("gateway_unavailable"))
		return
	}
	defer r.invalidateState("usage")
	g.ServeHTTP(w, q)
}
func (r *Runtime) ActiveRequests() int { return int(r.inflight.Load()) }

func (r *Runtime) clearUsage(in core.Document, collector *workUsageCollector) (ledger.ClearResult, error) {
	if in["confirm"] != true {
		return ledger.ClearResult{}, errors.New("invalid_confirmation")
	}
	clear := r.usage.Clear
	if collector != nil {
		clear = collector.Clear
	}
	result := clear(in["before"], core.String(in["timeZone"]))
	if result.OK || result.Removed > 0 {
		r.budget.invalidateSpendCache()
		r.invalidateState("usage")
	}
	return result, nil
}

func (r *Runtime) State() core.Document {
	d, rev, _ := r.store.Read()
	return r.StateWithDoc(d, rev)
}

func (r *Runtime) StateWithDoc(d core.Document, rev string) core.Document {
	r.mu.RLock()
	g, active, activeRev := r.gateway, r.active, r.activeRev
	r.mu.RUnlock()
	if g == nil {
		return nil
	}
	applied := rev == activeRev
	if !applied && d != nil && active != nil {
		// Native-only and extension-bridge saves update independently of the running gateway.
		current := cloneDocument(d)
		for _, key := range []string{"context", "kernelTuning", "extBridge"} {
			if value, exists := active[key]; exists {
				current[key] = value
			} else {
				delete(current, key)
			}
		}
		applied = core.Revision(current) == activeRev
	}
	status := "applied"
	if !applied {
		status = "failed"
	}
	activeRows := connectionRows(active, r.keys)
	savedRows := activeRows
	if !applied {
		savedRows = connectionRows(d, r.keys)
	}
	apply := core.Document{"state": status}
	for _, row := range activeRows {
		if core.Object(row)["credentialError"] != nil {
			apply["state"] = "failed"
			apply["reason"] = "credentials_unavailable"
		}
	}
	return core.Document{"metrics": g.Metrics(), "usage": r.usage.Status(), "modelSpeeds": r.usage.ModelSpeeds(), "recentAlerts": r.alerts.Recent(), "budget": r.budget.budgetStatus(core.Rows(active["models"])), "connections": core.Document{"active": activeRows, "saved": savedRows, "restartRequired": !applied, "apply": apply}, "gateway": core.Document{"state": "running", "modelCount": len(core.Rows(active["models"])), "activeRequests": g.Inflight()}}
}
func (r *Runtime) Action(ctx context.Context, path string, in core.Document) (any, error) {
	switch path {
	case "/api/usage/query":
		raw, _ := json.Marshal(in)
		var q ledger.Query
		if json.Unmarshal(raw, &q) != nil {
			return nil, errors.New("invalid_usage_query")
		}
		q.Now = nil
		q.Unlimited = false
		return r.usage.Query(q)
	case "/api/usage/export":
		var q ledger.Query
		if len(in) > 0 {
			if raw, err := json.Marshal(in); err == nil {
				var parsed ledger.Query
				if json.Unmarshal(raw, &parsed) == nil {
					parsed.Now = nil
					q = parsed
				}
			}
		}
		b, e := r.usage.ExportJSON(q)
		return json.RawMessage(b), e
	case "/api/usage/clear":
		return r.clearUsage(in, nil)
	case "/api/budget":
		return r.budgetView()
	case "/api/quota", "/api/quota/refresh", "/api/quota/sources":
		d, _, e := r.store.Read()
		if e != nil {
			return nil, e
		}
		connections := []quota.ConnectionView{}
		for _, v := range core.Rows(d["connections"]) {
			c := core.Object(v)
			key, _ := credentialFor(c, r.keys)
			connections = append(connections, quota.ConnectionView{
				ID:             core.String(c["id"]),
				Name:           core.String(c["name"]),
				ProviderPreset: optional(core.String(c["providerPresetId"])),
				BaseURL:        core.String(c["baseURL"]),
				HasCredential:  key != "" && !providerLogin(c),
				AccountLogin:   providerLogin(c),
			})
		}
		return r.quota.PanelAction(ctx, path, map[string]any(in), connections)
	}
	return nil, errors.New("native_preview_unavailable")
}
