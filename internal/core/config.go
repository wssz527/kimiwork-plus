package core

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/wssz527/kimiwork-plus/internal/protocol"
)

var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var envPattern = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,127}$`)
var envReplace = regexp.MustCompile(`[^A-Z0-9]+`)
var modelFields = map[string]bool{}

// budgetFields is the writable set of the budget document. `prices` is not
// here because a price belongs to the model it prices, so it round-trips through
// the model row instead of being duplicated.
var budgetFields = map[string]bool{"enabled": true, "currency": true, "timeZone": true,
	"daily": true, "monthly": true, "serialize": true}

func init() {
	for _, k := range strings.Fields("id name connectionId upstreamModelId protocol upstreamProtocol contextWindow contextLimit maxOutputTokens tools reasoning inputModalities reasoningEfforts defaultEffort metadataSource failover pricing") {
		modelFields[k] = true
	}
}

// Integration modes. The gateway is what every release before Direct Mode ran,
// so a document that does not mention a mode keeps that behaviour.
const (
	IntegrationModeGateway = "gateway"
	IntegrationModeDirect  = "direct"
)

func String(v any) string { s, _ := v.(string); return s }

// IntegrationMode reads the configured mode. A missing, empty or unrecognised
// value is the gateway: an older document or a hand-edited file must not be
// able to opt into a different data path by accident.
func IntegrationMode(d Document) string {
	if String(d["integrationMode"]) == IntegrationModeDirect {
		return IntegrationModeDirect
	}
	return IntegrationModeGateway
}

// SetIntegrationMode writes the mode. Only the two known values are accepted;
// anything else is a caller mistake rather than a value to normalise away.
func SetIntegrationMode(d Document, mode string) error {
	if mode != IntegrationModeGateway && mode != IntegrationModeDirect {
		return errors.New("invalid_integration_mode")
	}
	d["integrationMode"] = mode
	return nil
}

// KimiK3CompatibilityKey is the stored opt-in that offers every saved model
// under a Kimi-compatible id, so an existing K3 conversation can be switched to
// any of them.
const KimiK3CompatibilityKey = "kimiK3Compatibility"

// KimiK3Compatibility reads the effective opt-in. It applies only in gateway
// mode: Direct Mode has no local catalog to rename, and a stored `true` left
// behind by a mode change must not leak into a path that cannot honour it. The
// gateway default is on, because every saved model is offered from the one
// `kimi` group; only a document that explicitly stores `false` turns it off,
// which is what the compatibility regression tests use.
func KimiK3Compatibility(d Document) bool {
	if IntegrationMode(d) != IntegrationModeGateway {
		return false
	}
	enabled, ok := d[KimiK3CompatibilityKey].(bool)
	if ok {
		return enabled
	}
	return true
}

const AutoTakeoverKey = "autoTakeover"

func AutoTakeover(d Document) bool {
	value := d[AutoTakeoverKey]
	return value == nil || value == true
}

func Rows(v any) []any { r, _ := v.([]any); return r }
func Object(v any) map[string]any {
	switch m := v.(type) {
	case map[string]any:
		return m
	case Document:
		return map[string]any(m)
	}
	return nil
}
func KeyEnv(id string) string {
	return "KIMI_WORK_" + strings.Trim(envReplace.ReplaceAllString(strings.ToUpper(id), "_"), "_") + "_KEY"
}
func BaseURL(raw string) (string, error) {
	return ValidateBaseURL(raw)
}

func ValidateBaseURL(raw string) (string, error) {
	return protocol.ValidateBaseURL(raw)
}

// Connection wire protocols. One supplier address speaks exactly one of them:
// the declaration belongs to the connection, every model on it follows it, and
// the routing id behind a model never decides the wire against it.
const (
	ConnectionProtocolChat      = "chat"
	ConnectionProtocolResponses = "responses"
)

// ParseConnectionProtocols reads the wires a connection declares. A document
// saved before a connection named a protocol has none — and one written by an
// older release may still name both — so this reader never fails on a shape it
// can serve: those documents keep the per-model routing they always had. Only
// values this build does not know at all are refused here; requiring exactly one
// wire is the save path's job (MergeConnections), because that is where a
// document is created.
func ParseConnectionProtocols(c map[string]any) ([]string, error) {
	raw, exists := c["protocols"]
	if !exists || raw == nil {
		return nil, nil
	}
	var rows []string
	switch values := raw.(type) {
	case []any:
		rows = make([]string, 0, len(values))
		for _, value := range values {
			rows = append(rows, String(value))
		}
	case []string:
		rows = values
	default:
		return nil, errors.New("invalid_connection_protocols")
	}
	for _, protocol := range rows {
		if protocol != ConnectionProtocolChat && protocol != ConnectionProtocolResponses {
			return nil, errors.New("invalid_connection_protocols")
		}
	}
	return rows, nil
}

// ConnectionProtocol is the single wire this connection declares, or the empty
// string for a connection saved before declarations existed. A shape this build
// refuses to save is also read as undeclared: a document written by an older
// release must keep importing exactly as it did.
func ConnectionProtocol(c map[string]any) string {
	protocols, err := ParseConnectionProtocols(c)
	if err != nil || len(protocols) != 1 {
		return ""
	}
	return protocols[0]
}

func Validate(d Document) error { return validate(d, false) }

func validate(d Document, normalize bool) error {
	connections := map[string]map[string]any{}
	envs := map[string]bool{}
	if raw, exists := d["integrationMode"]; exists && raw != nil {
		if mode := String(raw); mode != IntegrationModeGateway && mode != IntegrationModeDirect {
			return errors.New("invalid_integration_mode")
		}
	}
	if raw, exists := d[KimiK3CompatibilityKey]; exists && raw != nil {
		if _, ok := raw.(bool); !ok {
			return errors.New("invalid_kimi_k3_compatibility")
		}
	}
	if raw, exists := d[AutoTakeoverKey]; exists && raw != nil {
		if _, ok := raw.(bool); !ok {
			return errors.New("invalid_auto_takeover")
		}
	}
	if _, ok := d["connections"].([]any); !ok {
		return errors.New("invalid_connections")
	}
	if len(Rows(d["connections"])) > 32 {
		return errors.New("invalid_connections")
	}
	for _, v := range Rows(d["connections"]) {
		c := Object(v)
		id := String(c["id"])
		if !idPattern.MatchString(id) || connections[id] != nil || strings.TrimSpace(String(c["name"])) == "" {
			return errors.New("invalid_connections")
		}
		base, e := BaseURL(String(c["baseURL"]))
		if e != nil {
			return e
		}
		if normalize {
			c["baseURL"] = base
		}
		env := String(c["apiKeyEnv"])
		if env == "" {
			env = KeyEnv(id)
			if normalize {
				c["apiKeyEnv"] = env
			}
		}
		if !envPattern.MatchString(env) || envs[env] {
			return errors.New("invalid_connections")
		}
		// A connection saved before this rule may carry no protocol at all, and an
		// older release may have stored both wires; both are read as they always
		// were, so an upgrade never refuses to start or blocks an unrelated save.
		// Requiring exactly one is enforced where a connection is saved.
		if _, e := ParseConnectionProtocols(c); e != nil {
			return e
		}
		if _, e := ValidateProxyPolicy(c["proxyPolicy"]); e != nil {
			return e
		}
		connections[id] = c
		envs[env] = true
	}
	if _, ok := d["models"].([]any); !ok {
		return errors.New("invalid_models")
	}
	models, err := protocol.ValidateModelsAny(Rows(d["models"]))
	if err != nil {
		return err
	}
	for _, raw := range Rows(d["models"]) {
		m := Object(raw)
		if id := String(m["id"]); id != strings.TrimSpace(id) {
			return errors.New("invalid_models")
		}
		for _, effort := range Rows(m["reasoningEfforts"]) {
			if !effortPattern.MatchString(String(effort)) {
				return errors.New("invalid_models")
			}
		}
		_, hasDefault := m["defaultEffort"]
		if m["reasoning"] != true && (len(Rows(m["reasoningEfforts"])) > 0 || hasDefault) {
			return errors.New("invalid_models")
		}
		if modalities, exists := m["inputModalities"]; exists {
			hasText := false
			for _, modality := range Rows(modalities) {
				hasText = hasText || modality == "text"
			}
			if !hasText {
				return errors.New("invalid_models")
			}
		}
	}
	for _, m := range models {
		if m.ConnectionID != nil && connections[*m.ConnectionID] == nil {
			return errors.New("connection_unavailable")
		}
		for _, standby := range m.Failover {
			if connections[standby.ConnectionID] == nil {
				return errors.New("connection_unavailable")
			}
		}
	}
	if err := validateBudgetDocument(d["budget"]); err != nil {
		return err
	}
	if err := validateProxyDocument(d[ProxySettingsKey], normalize); err != nil {
		return err
	}
	if err := validateResilienceDocument(d[ResilienceSettingsKey]); err != nil {
		return err
	}
	if value, present := d[PromptPredictionKey]; present {
		obj := Object(value)
		if _, ok := obj["enabled"].(bool); !ok || len(obj) != 1 {
			return errors.New("invalid_prompt_prediction_settings")
		}
	}
	if err := validateSidebarMenuDocument(d[SidebarMenuSettingsKey]); err != nil {
		return err
	}
	if err := validateExtBridgeDocument(d[ExtBridgeSettingsKey]); err != nil {
		return err
	}
	if err := validateCompatibleModelIDs(models); err != nil {
		return err
	}
	return nil
}

// validateCompatibleModelIDs refuses a catalog where a saved model id is
// exactly the generated compatible id of a different model. The generated id is
// a fixed function of the logical id, so such a pair would make the Kimi
// catalog emit one key twice and would let one model shadow the other on the
// inference route. Every model is covered, because the compatible catalog keys
// all of them by that id. It is refused whether or not the opt-in is on,
// because turning it off must not silently reinterpret a name a saved alias
// already used.
func validateCompatibleModelIDs(models []protocol.Model) error {
	owner := map[string]string{}
	for _, model := range models {
		owner[protocol.KimiCompatibleModelID(model.ID)] = model.ID
	}
	for _, model := range models {
		if generatedBy, taken := owner[model.ID]; taken && generatedBy != model.ID {
			return errors.New("kimi_k3_model_id_conflict")
		}
	}
	return nil
}

// validateBudgetDocument checks the stored policy. The panel refuses an
// unenforceable policy before saving; a hand-edited file is refused here so the
// gateway never starts with a document it cannot read.
func validateBudgetDocument(raw any) error {
	if raw == nil {
		return nil
	}
	if _, err := protocol.ParseBudget(raw); err != nil {
		return errors.New("invalid_budget")
	}
	return nil
}

// MergeBudget replaces the budget document with the validated input. A nil or
// empty input removes it, which is how the panel turns budgeting off again.
func MergeBudget(d Document, input any) error {
	if input == nil {
		delete(d, "budget")
		return nil
	}
	switch input.(type) {
	case Document, map[string]any:
	default:
		return errors.New("invalid_budget")
	}
	object := Object(input)
	for key := range object {
		if !budgetFields[key] {
			return errors.New("invalid_budget")
		}
	}
	normalized, err := NormalizeBudget(object)
	if err != nil {
		return err
	}
	if normalized == nil {
		delete(d, "budget")
		return nil
	}
	d["budget"] = normalized
	return nil
}

func MergeModels(d Document, input []any) error {
	return mergeModels(d, input, false)
}

func MergeModelsPruningReferences(d Document, input []any) error {
	return mergeModels(d, input, true)
}

func mergeModels(d Document, input []any, prune bool) error {
	old := map[string]map[string]any{}
	for _, v := range Rows(d["models"]) {
		m := Object(v)
		old[String(m["id"])] = m
	}
	out := make([]any, 0, len(input))
	originals := map[string]bool{}
	for _, v := range input {
		row := Object(v)
		id := String(row["id"])
		original := String(row["originalId"])
		if original == "" {
			original = id
		} else if old[original] == nil {
			return errors.New("model_original_unavailable")
		}
		if originals[original] {
			return errors.New("invalid_models")
		}
		originals[original] = true
		merged := map[string]any{}
		for k, v := range old[original] {
			merged[k] = v
		}
		for k, v := range row {
			if modelFields[k] {
				if v == nil {
					delete(merged, k)
				} else {
					merged[k] = v
				}
			}
		}
		tools, toolsProvided := row["tools"]
		applyModelDefaults(merged, toolsProvided && tools == nil)
		out = append(out, merged)
	}
	if prune {
		changes, _, err := pruneModelReferences(d, out)
		if err != nil {
			return subagentModelUseError(d["subagents"], old, out)
		}
		applyModelReferenceChanges(d, changes)
	} else if _, err := NormalizeSubagents(d["subagents"], out); err != nil {
		return subagentModelUseError(d["subagents"], old, out)
	}
	d["models"] = out
	return nil
}

func pruneModelReferences(d Document, models []any) (Document, bool, error) {
	surviving := make(map[string]bool, len(models))
	for _, model := range models {
		surviving[String(Object(model)["id"])] = true
	}
	orphan := func(value any) bool {
		id := strings.TrimSpace(String(value))
		return id != "" && !surviving[id]
	}
	changes := Document{}
	if orphan(d["k3CompatibleModelId"]) {
		changes["k3CompatibleModelId"] = nil
	}
	value := d["subagents"]
	policy := Object(value)
	mode := String(policy["mode"])
	reset := (mode == "force" || mode == "pool") && orphan(policy["model"])
	changed := false
	if !reset && (mode == "force" || mode == "pool") {
		policy = maps.Clone(policy)
		if id := String(policy["model"]); id != strings.TrimSpace(id) {
			policy["model"] = strings.TrimSpace(id)
			changed = true
		}
		if mode == "pool" {
			rows := Rows(policy["models"])
			pool := make([]any, 0, len(rows))
			for _, row := range rows {
				entry := Object(row)
				if orphan(entry["id"]) {
					continue
				}
				if id := String(entry["id"]); id != strings.TrimSpace(id) {
					entry = maps.Clone(entry)
					entry["id"] = strings.TrimSpace(id)
					row = entry
					changed = true
				}
				pool = append(pool, row)
			}
			if len(pool) != len(rows) {
				reset = len(pool) == 0
				changed = true
			}
			policy["models"] = pool
			if roles := Object(policy["roles"]); roles != nil {
				keptRoles := maps.Clone(roles)
				for role, id := range roles {
					if orphan(id) {
						delete(keptRoles, role)
						changed = true
					}
				}
				policy["roles"] = keptRoles
			}
		}
		if changed {
			value = policy
		}
	}
	if reset {
		value = Document{"mode": "inherit"}
	}
	normalized, err := NormalizeSubagents(value, models)
	if err != nil {
		return nil, false, err
	}
	if reset {
		changes["subagents"] = value
	} else if changed {
		changes["subagents"] = normalized
	}
	return changes, reset, nil
}

func applyModelReferenceChanges(d, changes Document) {
	for key, value := range changes {
		if value == nil {
			delete(d, key)
		} else {
			d[key] = value
		}
	}
}

type ConnectionRemoval struct {
	ConnectionID     string   `json:"connectionId"`
	Models           []string `json:"models"`
	FailoverStripped []string `json:"failoverStripped"`
	SubagentsReset   bool     `json:"subagentsReset"`
	CredentialRefs   []string `json:"-"`
}

func DeleteConnection(d Document, id string, cascade bool) (ConnectionRemoval, error) {
	if !idPattern.MatchString(id) {
		return ConnectionRemoval{}, errors.New("invalid_connections")
	}
	var connection map[string]any
	rows := Rows(d["connections"])
	connections := make([]any, 0, len(rows))
	for _, row := range rows {
		if c := Object(row); c["id"] == id {
			connection = c
		} else {
			connections = append(connections, row)
		}
	}
	if connection == nil {
		return ConnectionRemoval{}, errors.New("connection_unavailable")
	}
	result := ConnectionRemoval{ConnectionID: id, Models: []string{}, FailoverStripped: []string{}}
	for _, field := range []string{"apiKeyRef", "providerLoginRef", "apiKeyEnv"} {
		if ref := String(connection[field]); ref != "" && !slices.Contains(result.CredentialRefs, ref) {
			result.CredentialRefs = append(result.CredentialRefs, ref)
		}
	}
	rows = Rows(d["models"])
	if !cascade {
		inUse := &ModelUseError{Code: "connection_in_use"}
		for _, row := range rows {
			model := Object(row)
			if slices.Contains(modelConnections(model), id) {
				inUse.add(model)
			}
		}
		if len(inUse.Models) > 0 {
			return ConnectionRemoval{}, inUse
		}
		d["connections"] = connections
		return result, nil
	}

	models := make([]any, 0, len(rows))
	for _, row := range rows {
		model := Object(row)
		modelID := String(model["id"])
		if model["connectionId"] == id {
			result.Models = append(result.Models, modelID)
			continue
		}
		failover := Rows(model["failover"])
		if len(failover) > 0 {
			kept := make([]any, 0, len(failover))
			for _, entry := range failover {
				if Object(entry)["connectionId"] != id {
					kept = append(kept, entry)
				}
			}
			if len(kept) != len(failover) {
				result.FailoverStripped = append(result.FailoverStripped, modelID)
				model = maps.Clone(model)
				if len(kept) == 0 {
					delete(model, "failover")
				} else {
					model["failover"] = kept
				}
				row = model
			}
		}
		models = append(models, row)
	}
	changes, reset, err := pruneModelReferences(d, models)
	if err != nil {
		return ConnectionRemoval{}, err
	}
	applyModelReferenceChanges(d, changes)
	d["models"] = models
	d["connections"] = connections
	result.SubagentsReset = reset
	return result, nil
}

var connectionMergeFields = map[string]bool{"id": true, "name": true, "providerPresetId": true, "baseURL": true, "apiKeyEnv": true, "protocols": true, "proxyPolicy": true}

func MergeConnections(d Document, input []any) (map[string]*string, error) {
	out := make([]any, 0, len(input))
	keys := map[string]*string{}
	ids := map[string]bool{}
	narrowedToChat := map[string]bool{}
	// existing is the catalog before this save: its rows are what an omitted
	// protocol is carried forward from, and what tells a new connection from an
	// edited one.
	existing := map[string]map[string]any{}
	for _, v := range Rows(d["connections"]) {
		old := Object(v)
		existing[String(old["id"])] = old
	}
	for _, v := range input {
		row := Object(v)
		if row == nil || ids[String(row["id"])] {
			return nil, errors.New("invalid_connections")
		}
		c := map[string]any{}
		for k, v := range row {
			if connectionMergeFields[k] {
				c[k] = v
			} else if k != "apiKey" {
				return nil, errors.New("invalid_connections")
			}
		}
		id := String(c["id"])
		// The protocol is the supplier's, so a save must state it once. What an
		// existing connection already declares is carried forward when the save
		// does not restate it, which is what lets an unrelated edit save without
		// the panel resending a choice it did not change. A legacy row stored with
		// both wires is carried forward too — keeping it readable is what lets an
		// old document be edited at all — but a save that states two is refused.
		protocols, e := ParseConnectionProtocols(c)
		if e != nil {
			return nil, e
		}
		if len(protocols) > 1 {
			return nil, errors.New("invalid_connection_protocols")
		}
		if previous := existing[id]; previous != nil && len(protocols) == 1 && protocols[0] == ConnectionProtocolChat {
			narrowedToChat[id] = ConnectionProtocol(previous) != ConnectionProtocolChat
		}
		if len(protocols) == 0 && existing[id] != nil {
			if protocols, e = ParseConnectionProtocols(existing[id]); e != nil {
				return nil, e
			}
		}
		if len(protocols) == 0 {
			if existing[id] == nil {
				return nil, errors.New("connection_protocol_required")
			}
			delete(c, "protocols")
		} else {
			rows := make([]any, 0, len(protocols))
			for _, protocol := range protocols {
				rows = append(rows, protocol)
			}
			c["protocols"] = rows
		}
		if rawPolicy, provided := row["proxyPolicy"]; provided {
			policy, e := ValidateProxyPolicy(rawPolicy)
			if e != nil {
				return nil, e
			}
			if policy == "" {
				delete(c, "proxyPolicy")
			} else {
				c["proxyPolicy"] = policy
			}
		} else if old := existing[id]; old != nil {
			if oldPolicy, ok := old["proxyPolicy"]; ok && oldPolicy != nil {
				if policy, e := ValidateProxyPolicy(oldPolicy); e == nil && policy != "" {
					c["proxyPolicy"] = policy
				}
			}
		}
		env := String(c["apiKeyEnv"])
		if env == "" {
			env = KeyEnv(id)
			c["apiKeyEnv"] = env
		}
		if old := existing[id]; old != nil && old["apiKeyEnv"] == env {
			for _, field := range []string{"apiKeyRef", "providerLoginRef"} {
				if ref, exists := old[field]; exists {
					c[field] = ref
				}
			}
		}
		if v, ok := row["apiKey"]; ok {
			if v == nil {
				keys[env] = nil
			} else {
				s, ok := v.(string)
				if !ok || strings.ContainsAny(s, "\r\n\x00") {
					return nil, errors.New("invalid_connections")
				}
				keys[env] = &s
			}
		}
		ids[id] = true
		out = append(out, c)
	}
	removed := &ModelUseError{Code: "connection_in_use"}
	narrowed := &ModelUseError{Code: "invalid_connection_protocol_in_use"}
	for _, v := range Rows(d["models"]) {
		model := Object(v)
		for _, id := range modelConnections(model) {
			if !ids[id] {
				removed.add(model)
			}
			if narrowedToChat[id] && String(model["protocol"]) == ConnectionProtocolResponses {
				narrowed.add(model)
			}
		}
	}
	if len(removed.Models) > 0 {
		return nil, removed
	}
	if len(narrowed.Models) > 0 {
		return nil, narrowed
	}
	d["connections"] = out
	return keys, nil
}

type ModelUseError struct {
	Code   string
	Models []string
}

func (e *ModelUseError) Error() string { return e.Code }

func (e *ModelUseError) add(row map[string]any) {
	for _, key := range []string{"name", "upstreamModelId", "id"} {
		if label := strings.TrimSpace(String(row[key])); label != "" {
			for _, prior := range e.Models {
				if prior == label {
					return
				}
			}
			e.Models = append(e.Models, label)
			return
		}
	}
}

func subagentModelUseError(value any, previous map[string]map[string]any, next []any) *ModelUseError {
	policy := Object(value)
	refs := []string{String(policy["model"])}
	for _, row := range Rows(policy["models"]) {
		refs = append(refs, String(Object(row)["id"]))
	}
	for _, role := range []string{"plan", "coder", "explore"} {
		refs = append(refs, String(Object(policy["roles"])[role]))
	}
	available := map[string]bool{}
	for _, value := range next {
		row := Object(value)
		available[String(row["id"])] = row["tools"] == true
	}
	err := &ModelUseError{Code: "subagent_model_in_use"}
	for _, id := range refs {
		if id != "" && !available[id] {
			err.add(previous[id])
		}
	}
	if len(err.Models) == 0 {
		err.add(previous[refs[0]])
	}
	return err
}

var errorPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,100}$`)

func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if errorPattern.MatchString(s) {
		return s
	}
	return "operation_failed"
}
