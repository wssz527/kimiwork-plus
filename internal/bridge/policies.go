package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"

	"github.com/wssz527/kimiwork-plus/internal/core"
	"github.com/wssz527/kimiwork-plus/internal/kimi"
)

type nativePolicies struct {
	mu           sync.Mutex
	dir          string
	home         string
	subagents    *kimi.SubagentConfig
	context      *kimi.ContextPolicyConfig
	kernelTuning *kimi.KernelTuningConfig
	services     *kimi.ServicesConfig
	configured   core.Document
	capabilities kimi.SubagentCapabilities
	// lastSubagentStatus is what the most recent Configure asked for. Inspect
	// only sees the file, so a policy that could not be written left no trace for
	// it; keeping the update result is what lets State report the wait.
	lastSubagentStatus kimi.SubagentStatus
	observed           [6]fileStamp
	cachedSubagents    core.Document
	cachedContext      kimi.ContextStatus
	cachedKernelTuning kimi.KernelTuningStatus
	cachedSearch       core.Document
}

func newNativePolicies(dir, home string) (*nativePolicies, error) {
	p := &nativePolicies{dir: dir, home: home}
	var err error
	p.subagents, err = kimi.NewSubagentConfig(dir, home)
	if err != nil {
		return nil, err
	}
	p.context, err = kimi.NewContextPolicyConfig(dir, home)
	if err != nil {
		return nil, err
	}
	p.kernelTuning, err = kimi.NewKernelTuningConfig(dir, home)
	if err != nil {
		return nil, err
	}
	p.services, err = kimi.NewServicesConfig(dir, home)
	return p, err
}

func (p *nativePolicies) setHome(home string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.home == home {
		return false, nil
	}
	subagents, err := kimi.NewSubagentConfig(p.dir, home)
	if err != nil {
		return false, err
	}
	contextPolicy, err := kimi.NewContextPolicyConfig(p.dir, home)
	if err != nil {
		return false, err
	}
	kernelTuning, err := kimi.NewKernelTuningConfig(p.dir, home)
	if err != nil {
		return false, err
	}
	services, err := kimi.NewServicesConfig(p.dir, home)
	if err != nil {
		return false, err
	}
	p.home = home
	p.subagents = subagents
	p.context = contextPolicy
	p.kernelTuning = kernelTuning
	p.services = services
	p.cachedSubagents = nil
	// The previous home's status described a file this instance can no longer
	// see, and the next Configure writes the one that applies here.
	p.lastSubagentStatus = kimi.SubagentStatus{}
	return true, nil
}

func (p *nativePolicies) setCapabilities(caps kimi.SubagentCapabilities) {
	p.mu.Lock()
	p.capabilities = caps
	p.cachedSubagents = nil
	p.mu.Unlock()
}
func decodeStrict(in any, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(out)
}
func nativeSubagentPolicy(d core.Document) kimi.SubagentPolicy {
	p := kimi.SubagentPolicy{Mode: core.String(d["mode"]), ModelAlias: core.String(d["modelAlias"]), Effort: core.String(d["effort"])}
	for _, v := range core.Rows(d["models"]) {
		row := core.Object(v)
		p.Models = append(p.Models, kimi.SubagentPoolEntry{ModelAlias: core.String(row["modelAlias"]), Description: core.String(row["description"])})
	}
	return p
}
func applySubagentAliases(d core.Document, aliases map[string]string) core.Document {
	if len(aliases) == 0 || d == nil {
		return d
	}
	out := core.Document{}
	for k, v := range d {
		out[k] = v
	}
	if modelID := core.String(d["model"]); modelID != "" {
		if alias := aliases[modelID]; alias != "" {
			out["modelAlias"] = alias
		}
	}
	if rows := core.Rows(d["models"]); len(rows) > 0 {
		updated := make([]any, 0, len(rows))
		for _, v := range rows {
			row := core.Object(v)
			copied := core.Document{}
			for k, val := range row {
				copied[k] = val
			}
			if id := core.String(row["id"]); id != "" {
				if alias := aliases[id]; alias != "" {
					copied["modelAlias"] = alias
				}
			}
			updated = append(updated, copied)
		}
		out["models"] = updated
	}
	return out
}

func (p *nativePolicies) Configure(d core.Document) error {
	normalized, err := core.NormalizeSubagents(d["subagents"], core.Rows(d["models"]))
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	aliases := kimi.ReadIntentAliases(p.dir, p.home, core.IntegrationMode(d), kimi.AccountScope(p.home))
	resolved := applySubagentAliases(normalized, aliases)
	p.configured = resolved
	p.cachedSubagents = nil
	p.lastSubagentStatus = p.subagents.Update(nativeSubagentPolicy(resolved), p.capabilities)
	if value := d["context"]; value != nil {
		var policy kimi.ContextPolicy
		if decodeStrict(value, &policy) != nil {
			return errors.New("invalid_context_policy")
		}
		p.context.Update(policy)
	} else if p.context.State().State == kimi.NativeStateFileApplied {
		p.context.Update(kimi.ContextPolicy{Mode: kimi.KernelTuningModeInherit})
	}
	if value := d["kernelTuning"]; value != nil && p.kernelTuning != nil {
		var policy kimi.KernelTuningPolicy
		if decodeStrict(value, &policy) != nil {
			return errors.New("invalid_kernel_tuning")
		}
		p.kernelTuning.Update(policy)
	} else if p.kernelTuning != nil && p.kernelTuning.State().State == kimi.NativeStateFileApplied {
		p.kernelTuning.Update(kimi.KernelTuningPolicy{})
	}
	return nil
}
func (p *nativePolicies) State(d core.Document) core.Document {
	p.mu.Lock()
	defer p.mu.Unlock()
	paths := [...]string{p.subagents.ConfigPath(),
		filepath.Join(p.dir, "native-subagent-config-receipt.json"),
		filepath.Join(p.dir, "native-context-policy-receipt.json"),
		filepath.Join(p.dir, "native-kernel-tuning-receipt.json"),
		filepath.Join(p.dir, "native-services-config-receipt.json"),
		filepath.Join(p.dir, "native-search-services-intent.json")}
	var observed [6]fileStamp
	stale := p.cachedSubagents == nil
	for i, path := range paths {
		observed[i] = stampFile(path)
		stale = stale || !p.observed[i].matches(observed[i])
	}
	if stale {
		p.cachedSubagents = p.subagentsView()
		p.cachedContext = p.context.State()
		if p.kernelTuning != nil {
			p.cachedKernelTuning = p.kernelTuning.State()
		}
		p.cachedSearch = p.servicesView()
		p.observed = observed
	}
	return core.Document{
		"subagents":    cloneDocument(p.cachedSubagents),
		"context":      contextDocument(d, p.cachedContext),
		"kernelTuning": kernelTuningDocument(d, p.cachedKernelTuning),
		"search":       cloneDocument(p.cachedSearch),
	}
}

func (p *nativePolicies) subagentsView() core.Document {
	status := p.subagents.Inspect()
	binding := p.subagents.Binding(nativeSubagentPolicy(p.configured), false)
	// Inspect reads the file, and a policy waiting for its models leaves no
	// managed block behind. Reporting that as "inherit" while the saved mode is
	// force or pool would claim the opposite of what was requested, so the update
	// result stands in until the file agrees.
	if waiting, ok := waitingStatus(p.configured, status, p.lastSubagentStatus); ok {
		status = waiting
		binding.Policy = waiting
		binding.Runtime = kimi.SubagentRuntime{State: kimi.RuntimeWaitingConfig, Mode: waiting.Mode, Reason: waiting.Reason}
	}
	return core.Document{"configured": cloneDocument(p.configured), "policy": status, "runtime": binding.Runtime, "configPath": p.subagents.ConfigPath()}
}

// waitingStatus reports the pending update when the file has nothing to say.
func waitingStatus(configured core.Document, onDisk, last kimi.SubagentStatus) (kimi.SubagentStatus, bool) {
	mode := core.String(configured["mode"])
	if mode != "force" && mode != "pool" {
		return kimi.SubagentStatus{}, false
	}
	if onDisk.State != kimi.NativeStateInherit || last.State != kimi.NativeStateWaiting {
		return kimi.SubagentStatus{}, false
	}
	return last, true
}
func (p *nativePolicies) contextView(d core.Document) core.Document {
	return contextDocument(d, p.context.State())
}

func contextDocument(d core.Document, status kimi.ContextStatus) core.Document {
	policy := d["context"]
	if policy == nil {
		policy = core.Document{"mode": "inherit"}
	}
	return core.Document{"policy": policy, "status": status.State, "reason": status.Reason, "observed": status.Observed}
}

func officialKernelDefaults() core.Document {
	return core.Document{
		"compactionRatio":     kimi.OfficialCompactionRatio,
		"reservedContext":     kimi.OfficialReservedContext,
		"imageMaxEdgePx":      kimi.OfficialImageMaxEdgePx,
		"imageReadByteBudget": kimi.OfficialImageReadByteBudget,
		"subagentTimeoutMs":   kimi.OfficialSubagentTimeoutMs,
	}
}

func kernelTuningDocument(d core.Document, status kimi.KernelTuningStatus) core.Document {
	policy := d["kernelTuning"]
	if policy == nil {
		policy = core.Document{"imageMode": kimi.KernelTuningModeInherit, "subagentMode": kimi.KernelTuningModeInherit}
	}
	st := status.State
	if st == "" {
		st = kimi.NativeStateInherit
	}
	return core.Document{
		"policy":           policy,
		"status":           st,
		"reason":           status.Reason,
		"observed":         status.Observed,
		"officialDefaults": officialKernelDefaults(),
	}
}

func (s *Service) saveNativeKernelTuning(p *nativePolicies, in core.Document) (any, error) {
	if p == nil {
		return nil, errors.New("native_preview_unavailable")
	}
	s.mutation.Lock()
	defer s.mutation.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.kernelTuning == nil {
		return nil, errors.New("native_preview_unavailable")
	}

	previous, rev, err := s.Store.Read()
	if err != nil {
		return nil, err
	}
	if requested, ok := in["revision"]; ok && requested != rev {
		return nil, core.ErrConflict
	}
	oldKernel := p.kernelTuning.State()
	if resetAll, _ := in["resetAll"].(bool); resetAll {
		p.cachedSubagents = nil
		oldContext := p.context.State()
		if oldContext.State == kimi.NativeStateConflict || oldKernel.State == kimi.NativeStateConflict {
			return core.Document{"context": contextDocument(previous, oldContext), "kernelTuning": kernelTuningDocument(previous, oldKernel)}, nil
		}
		ctxPolicy := kimi.ContextPolicy{Mode: kimi.KernelTuningModeInherit}
		ktPolicy := kimi.KernelTuningPolicy{
			ImageMode:    kimi.KernelTuningModeInherit,
			SubagentMode: kimi.KernelTuningModeInherit,
		}
		ctxRes := p.context.Update(ctxPolicy)
		if ctxRes.State == kimi.NativeStateConflict {
			return core.Document{"context": contextDocument(previous, ctxRes), "kernelTuning": kernelTuningDocument(previous, oldKernel)}, nil
		}
		restoreContext := func() {
			if oldContext.Policy != nil {
				p.context.Update(*oldContext.Policy)
			}
		}
		ktRes := p.kernelTuning.Update(ktPolicy)
		if ktRes.State == kimi.NativeStateConflict {
			restoreContext()
			return core.Document{"context": p.contextView(previous), "kernelTuning": kernelTuningDocument(previous, ktRes)}, nil
		}
		d, _, err := s.Store.Update(rev, func(d core.Document) error {
			d["context"] = core.Document{"mode": kimi.KernelTuningModeInherit}
			delete(d, "kernelTuning")
			return nil
		})
		if err != nil {
			restoreContext()
			if oldKernel.Policy != nil {
				p.kernelTuning.Update(*oldKernel.Policy)
			}
			return nil, err
		}
		return core.Document{
			"context":      p.contextView(d),
			"kernelTuning": kernelTuningDocument(d, p.kernelTuning.State()),
		}, nil
	}

	var policy kimi.KernelTuningPolicy
	if core.Object(in["policy"]) == nil || decodeStrict(in["policy"], &policy) != nil {
		return nil, errors.New("invalid_kernel_tuning")
	}
	if policy.ImageMode == "" {
		policy.ImageMode = kimi.KernelTuningModeInherit
	}
	if policy.SubagentMode == "" {
		policy.SubagentMode = kimi.KernelTuningModeInherit
	}
	p.cachedSubagents = nil
	result := p.kernelTuning.Update(policy)
	if result.State == kimi.NativeStateConflict && result.Reason == "invalid_policy" {
		return nil, errors.New("invalid_kernel_tuning")
	}
	if result.State == kimi.NativeStateConflict {
		return core.Document{"kernelTuning": kernelTuningDocument(core.Document{"kernelTuning": policy}, result)}, nil
	}
	d, _, err := s.Store.Update(rev, func(d core.Document) error {
		if policy.ImageMode == kimi.KernelTuningModeInherit && policy.SubagentMode == kimi.KernelTuningModeInherit {
			delete(d, "kernelTuning")
			return nil
		}
		value := core.Document{
			"imageMode":    policy.ImageMode,
			"subagentMode": policy.SubagentMode,
		}
		if policy.ImageMaxEdgePx != nil {
			value["imageMaxEdgePx"] = *policy.ImageMaxEdgePx
		}
		if policy.SubagentTimeoutMs != nil {
			value["subagentTimeoutMs"] = *policy.SubagentTimeoutMs
		}
		d["kernelTuning"] = value
		return nil
	})
	if err != nil {
		if oldKernel.Policy != nil {
			p.kernelTuning.Update(*oldKernel.Policy)
		} else if oldKernel.State == kimi.NativeStateInherit {
			p.kernelTuning.Update(kimi.KernelTuningPolicy{})
		}
		return nil, err
	}
	return core.Document{"kernelTuning": kernelTuningDocument(d, p.kernelTuning.State())}, nil
}
func (p *nativePolicies) servicesView() core.Document {
	status := p.services.State()
	intent := p.services.Intent()
	rows := core.Document{}
	for name, pair := range map[string]struct {
		intent *kimi.ServiceSettings
		actual *kimi.ServiceOutcome
	}{"search": {intent.Search, status.Search}, "fetch": {intent.Fetch, status.Fetch}} {
		row := core.Document{"enabled": false, "endpoint": "", "keySet": false, "status": status.State, "reason": status.Reason}
		if pair.intent != nil {
			row["enabled"] = pair.intent.Enabled
			row["endpoint"] = pair.intent.BaseURL
			row["keySet"] = pair.intent.APIKey != ""
		}
		if pair.actual != nil {
			row["status"] = pair.actual.State
			row["reason"] = pair.actual.Reason
		}
		rows[name] = row
	}
	return core.Document{"status": status.State, "reason": status.Reason, "services": rows}
}
func (s *Service) saveNativeContext(p *nativePolicies, in core.Document) (any, error) {
	s.mutation.Lock()
	defer s.mutation.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	if services, exists := in["services"]; exists {
		if _, mixed := in["policy"]; mixed {
			return nil, errors.New("invalid_context_policy")
		}
		var input kimi.ServicesInput
		if core.Object(services) == nil || decodeStrict(services, &input) != nil {
			return nil, errors.New("invalid_services")
		}
		p.cachedSubagents = nil
		result := p.services.Update(input)
		if result.State == kimi.NativeStateConflict {
			return nil, errors.New(result.Reason)
		}
		return core.Document{"search": p.servicesView()}, nil
	}
	var policy kimi.ContextPolicy
	if core.Object(in["policy"]) == nil || decodeStrict(in["policy"], &policy) != nil {
		return nil, errors.New("invalid_context_policy")
	}
	_, rev, err := s.Store.Read()
	if err != nil {
		return nil, err
	}
	if requested, ok := in["revision"]; ok && requested != rev {
		return nil, core.ErrConflict
	}
	oldContext := p.context.State()
	p.cachedSubagents = nil
	result := p.context.Update(policy)
	if result.State == kimi.NativeStateConflict && result.Reason == "invalid_policy" {
		return nil, errors.New("invalid_context_policy")
	}
	if result.State == kimi.NativeStateConflict {
		return core.Document{"context": core.Document{"policy": policy, "status": result.State, "reason": result.Reason}}, nil
	}
	d, _, err := s.Store.Update(rev, func(d core.Document) error {
		value := core.Document{"mode": policy.Mode}
		if policy.TriggerRatio != nil {
			value["triggerRatio"] = *policy.TriggerRatio
		}
		if policy.ReservedTokens != nil {
			value["reservedTokens"] = *policy.ReservedTokens
		}
		d["context"] = value
		return nil
	})
	if err != nil {
		if oldContext.Policy != nil {
			p.context.Update(*oldContext.Policy)
		} else if oldContext.State == kimi.NativeStateInherit {
			p.context.Update(kimi.ContextPolicy{Mode: kimi.KernelTuningModeInherit})
		}
		return nil, err
	}
	return core.Document{"context": p.contextView(d)}, nil
}
