package protocol

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Failover only covers failures a standby can actually fix: the connection never
// opened, or the upstream answered "not now" (429 and the 5xx family). A request
// is never re-sent once the upstream has answered, because it may already have
// been billed there.

// RetryableStatuses are the upstream statuses a standby may answer instead.
var RetryableStatuses = map[int]bool{
	429: true, // rate limited
	500: true, // internal error
	502: true, // bad gateway
	503: true, // unavailable
	504: true, // gateway timeout
	529: true, // vendor overloaded
}

// RetryableStatus reports whether a status means "this connection could not
// serve it now" rather than "this request is wrong".
func RetryableStatus(status int) bool { return RetryableStatuses[status] }

// singleCandidateTransientStatus matches transient proxy/overload statuses safe
// for one short-backoff retry when no standby route is configured.
func singleCandidateTransientStatus(status int) bool {
	return status == 502 || status == 503 || status == 529
}

// ResiliencePolicy configures opt-in transient retry rescue and human-readable
// upstream error alerts. Zero value keeps legacy gateway behavior unchanged.
type ResiliencePolicy struct {
	Enabled        bool `json:"enabled"`
	RetryTransient bool `json:"retryTransient"`
	NotifyErrors   bool `json:"notifyErrors"`
}

// GatewayAlert is a human-readable notification describing a failed upstream
// call or a recovered transient retry. It never carries raw prompts or keys.
type GatewayAlert struct {
	At           string `json:"at"`
	Code         string `json:"code"`
	HTTPStatus   int    `json:"httpStatus,omitempty"`
	Model        string `json:"model,omitempty"`
	ConnectionID string `json:"connectionId,omitempty"`
	Title        string `json:"title"`
	Message      string `json:"message"`
	ActionHint   string `json:"actionHint,omitempty"`
	Recovered    bool   `json:"recovered,omitempty"`
}

const (
	singleCandidateRetryDelay = 150 * time.Millisecond
	resilienceMaxRetries      = 2
	resilienceMaxRetryBudget  = 15 * time.Second
	maxAlertBodyBytes         = 16 << 10
)

func resilienceTransientStatus(status int) bool {
	return status == http.StatusTooManyRequests ||
		status == http.StatusBadGateway ||
		status == http.StatusServiceUnavailable ||
		status == 529
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil {
		if secs <= 0 {
			return 0
		}
		if secs > int(resilienceMaxRetryBudget/time.Second) {
			return resilienceMaxRetryBudget + time.Second
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(trimmed); err == nil {
		if d := when.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func defaultRetryBackoff(attempt int, retryAfter time.Duration) time.Duration {
	delay := time.Second
	if attempt >= 2 {
		delay = 3 * time.Second
	}
	if retryAfter > 0 {
		delay = retryAfter
	}
	return delay
}

func nextResilienceDelay(attempt int, retryAfter, remaining time.Duration, override func(int, time.Duration) time.Duration) (time.Duration, bool) {
	if remaining <= 0 || retryAfter > remaining {
		return 0, false
	}
	var delay time.Duration
	if override != nil {
		delay = override(attempt, retryAfter)
	} else {
		delay = defaultRetryBackoff(attempt, retryAfter)
	}
	if delay < 0 {
		delay = 0
	}
	if delay > remaining {
		delay = remaining
	}
	return delay, true
}

func waitSingleRetryBackoff(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// ClassifyUpstreamAlert maps an upstream HTTP error response or transport error
// into an actionable, human-readable GatewayAlert.
func ClassifyUpstreamAlert(status int, body []byte, err error, model, connID string) *GatewayAlert {
	if errors.Is(err, context.Canceled) {
		return nil
	}
	if err == nil && (status == 0 || (status >= 200 && status < 300)) {
		return nil
	}
	alert := &GatewayAlert{
		At:           time.Now().UTC().Format(time.RFC3339),
		HTTPStatus:   status,
		Model:        model,
		ConnectionID: connID,
	}
	text := strings.ToLower(extractAlertSearchText(body))
	label := model
	if label == "" {
		label = "当前模型"
	}

	switch {
	case status == http.StatusPaymentRequired || (status >= 400 && containsAny(text, "insufficient_balance", "insufficient_quota", "insufficient credit", "quota exceeded", "exceeded your current quota", "low balance", "balance is too low", "balance insufficient", "out of credits", "余额不足")):
		alert.Code = "insufficient_balance"
		alert.Title = "服务商余额不足"
		alert.Message = fmt.Sprintf("模型 %s 调用失败（HTTP %d），服务商账户余额或配额不足。", label, status)
		alert.ActionHint = "请前往服务商控制台检查账户余额或额度，或切换到备用服务商。"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		alert.Code = "auth_failed"
		alert.Title = "API Key 失效或无权限"
		alert.Message = fmt.Sprintf("模型 %s 鉴权失败（HTTP %d），API Key 可能已失效或无权访问该模型。", label, status)
		alert.ActionHint = "请在连接设置中检查并重新填写有效的 API Key，确认账号已开通对应模型权限。"
	case status == http.StatusTooManyRequests:
		alert.Code = "rate_limited"
		alert.Title = "触发服务商限流"
		alert.Message = fmt.Sprintf("模型 %s 请求频率触发服务商限流（HTTP 429）。", label)
		alert.ActionHint = "请稍后重试、降低并发频率，或为该模型配置备用连接。"
	case status == http.StatusBadRequest && containsAny(text, "image", "vision", "multimodal"):
		alert.Code = "vision_unsupported"
		alert.Title = "当前模型不支持图片输入"
		alert.Message = fmt.Sprintf("模型 %s 拒绝了包含图片或多模态内容的请求（HTTP 400）。", label)
		alert.ActionHint = "请移除对话中的图片附件，或切换到支持视觉输入的模型。"
	case status == http.StatusBadRequest && containsAny(text, "context_length", "maximum context", "too long", "token limit"):
		alert.Code = "context_exceeded"
		alert.Title = "对话长度超出模型上限"
		alert.Message = fmt.Sprintf("模型 %s 的上下文长度已超过上限（HTTP 400）。", label)
		alert.ActionHint = "请开启新对话、精简历史上下文，或切换到更大上下文窗口的模型。"
	case status == http.StatusBadRequest && containsAny(text, "tool", "function"):
		alert.Code = "tools_unsupported"
		alert.Title = "当前模型不支持工具调用"
		alert.Message = fmt.Sprintf("模型 %s 不支持当前请求的工具调用参数（HTTP 400）。", label)
		alert.ActionHint = "请切换到支持工具调用的模型，或在模型设置中关闭工具能力。"
	case status >= 500 || err != nil:
		alert.Code = "upstream_unavailable"
		alert.Title = "服务商暂时不可用"
		if status >= 500 {
			alert.Message = fmt.Sprintf("模型 %s 上游服务暂时异常（HTTP %d）。", label, status)
		} else if errors.Is(err, context.DeadlineExceeded) {
			alert.Message = fmt.Sprintf("模型 %s 请求超时，上游服务响应过慢或不可达。", label)
		} else {
			alert.Message = fmt.Sprintf("无法连接到模型 %s 对应的上游服务，请检查网络或代理设置。", label)
		}
		alert.ActionHint = "请稍后重试，或检查网络连接、代理设置与备用服务商配置。"
	default:
		alert.Code = "upstream_error"
		alert.Title = "服务商返回错误"
		alert.Message = fmt.Sprintf("模型 %s 请求被服务商拒绝（HTTP %d）。", label, status)
		alert.ActionHint = "请检查模型参数与服务商状态。"
	}
	return alert
}

func extractAlertSearchText(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	if len(body) > maxAlertBodyBytes {
		body = body[:maxAlertBodyBytes]
	}
	var parts []string
	var envelope struct {
		Error   json.RawMessage `json:"error"`
		Code    string          `json:"code"`
		Type    string          `json:"type"`
		Message string          `json:"message"`
		Detail  string          `json:"detail"`
	}
	if json.Unmarshal(body, &envelope) == nil {
		for _, s := range []string{envelope.Code, envelope.Type, envelope.Message, envelope.Detail} {
			if s != "" {
				parts = append(parts, s)
			}
		}
		if len(envelope.Error) > 0 {
			var errText string
			if json.Unmarshal(envelope.Error, &errText) == nil && errText != "" {
				parts = append(parts, errText)
			} else {
				var nested struct {
					Code    string `json:"code"`
					Type    string `json:"type"`
					Message string `json:"message"`
				}
				if json.Unmarshal(envelope.Error, &nested) == nil {
					for _, s := range []string{nested.Code, nested.Type, nested.Message} {
						if s != "" {
							parts = append(parts, s)
						}
					}
				}
			}
		}
	}
	parts = append(parts, string(body))
	return strings.Join(parts, " ")
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func recoveredAlertMessage(model string, retries, fromStatus int) string {
	label := model
	if label == "" {
		label = "当前模型"
	}
	if fromStatus > 0 {
		return fmt.Sprintf("模型 %s 遇到瞬时错误（HTTP %d），已自动重试 %d 次并恢复成功。", label, fromStatus, retries)
	}
	return fmt.Sprintf("模型 %s 遇到网络瞬断，已自动重试 %d 次并恢复成功。", label, retries)
}

// A failed exchange can return *url.Error after the vendor has consumed the
// request. Only failures proved to occur before any request bytes were sent
// (dial, DNS, or TLS handshake) are safe to retry on a standby.
func retryableError(err error) bool {
	if err == nil {
		return false
	}
	// A cancellation or deadline is the caller's decision, not a broken route.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	var connected *connectedError
	if errors.As(err, &connected) {
		return false
	}
	var preSend *preSendError
	if errors.As(err, &preSend) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	var operation *net.OpError
	if errors.As(err, &operation) && operation.Op == "dial" {
		return true
	}
	var certVerify *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	var sysRoots x509.SystemRootsError
	var recordHdr tls.RecordHeaderError
	var alertErr tls.AlertError
	return errors.As(err, &certVerify) ||
		errors.As(err, &unknownAuth) ||
		errors.As(err, &hostErr) ||
		errors.As(err, &certInvalid) ||
		errors.As(err, &sysRoots) ||
		errors.As(err, &recordHdr) ||
		errors.As(err, &alertErr)
}

// attempt is one request's ordered candidates plus what it learned. The
// connection fields always name the candidate that really answered — a standby
// failure is never reported under the primary's identity.
type attempt struct {
	response     *UpstreamResponse
	usage        *UsageContext
	failure      error
	connectionID *string
	upstreamID   string
	upstreamWire *string
	// tried is how many candidates were attempted. failoverFrom names the
	// connection that was abandoned, and is set only when a retry really happened.
	tried        int
	failoverFrom *string
	// exhausted is true when a retry happened and the last candidate refused too;
	// the client still receives that last reply, but the record says the failover
	// itself ran out rather than pretending it was a single attempt.
	exhausted bool
	// unavailable is true when no configured connection exists in this process,
	// which is a local configuration answer rather than a transport failure.
	unavailable bool
	// recovered records whether resilience transient retry rescued this request.
	recovered           bool
	recoveredRetries    int
	recoveredFromStatus int
}

// tryCandidates forwards one request through the model's ordered candidates.
// It returns as soon as a candidate produced a reply worth passing on, which is
// what guarantees no byte of a discarded reply was ever written downstream.
func (g *Gateway) tryCandidates(ctx context.Context, route string, document *Document,
	selected *Model, headers map[string]string, promptCacheKey string) *attempt {
	candidates := selected.Candidates()
	live := make([]Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate.ConnectionID != nil && !g.config.Backend.Has(candidate.ConnectionID) {
			continue
		}
		live = append(live, candidate)
	}
	result := &attempt{upstreamID: selected.UpstreamID(), upstreamWire: selected.UpstreamProtocol}
	// A primary connection the live process does not hold is a configuration
	// problem — usually an unreadable credential — not a failure a standby may
	// paper over. Every release before failover answered it as
	// `connection_unavailable`, and silently spending at another vendor instead
	// would hide a broken key very well.
	if primary := candidates[0]; primary.ConnectionID != nil && !g.config.Backend.Has(primary.ConnectionID) {
		result.unavailable = true
		result.failure = ErrConnectionUnavailable
		return result
	}
	if len(live) == 0 {
		result.unavailable = true
		result.failure = ErrConnectionUnavailable
		return result
	}
	primary := ""
	if selected.ConnectionID != nil {
		primary = *selected.ConnectionID
	}
	retried := false
	singleRetried := false
	resilienceRetry := g.config.Resilience.Enabled && g.config.Resilience.RetryTransient
	resilienceRetries := 0
	retryDeadline := time.Now().Add(resilienceMaxRetryBudget)
	recoveredFromStatus := 0
	for index := 0; index < len(live); index++ {
		candidate := live[index]
		// The exact model name is set per attempt: a standby may front the same
		// weights under a different id, and the document is rewritten, never
		// appended to.
		document.SetString("model", candidate.UpstreamID)
		result.tried++
		result.connectionID = candidate.ConnectionID
		result.upstreamID = candidate.UpstreamID
		result.upstreamWire = candidate.UpstreamProtocol
		result.usage = g.resolveUsageContext(route, selected, candidate, headers, promptCacheKey)
		// The attempt carries the candidate's own wire format. A standby that
		// speaks Messages while the primary speaks chat is served from the right
		// conversion path instead of being forced through the primary's.
		attemptModel := *selected
		attemptModel.UpstreamProtocol = candidate.UpstreamProtocol
		reply, err := g.config.Backend.Request(ctx, route, document.Bytes(), RequestOptions{
			Headers: headers, ConnectionID: candidate.ConnectionID, Model: &attemptModel,
			PromptCacheKey: promptCacheKey, sessionDocument: document})
		if err != nil {
			result.failure = err
			if resilienceRetry {
				if ctx.Err() == nil && retryableError(err) {
					if index < len(live)-1 {
						retried = true
						continue
					}
					if resilienceRetries < resilienceMaxRetries {
						nextAttempt := resilienceRetries + 1
						if delay, ok := nextResilienceDelay(nextAttempt, 0, time.Until(retryDeadline), g.config.RetryBackoff); ok {
							resilienceRetries++
							recoveredFromStatus = 0

							if waitSingleRetryBackoff(ctx, delay) {
								index = -1
								continue
							}
							result.failure = ctx.Err()
						}
					}
				}
				if retried {
					result.failoverFrom = &primary
				}
				return result
			}
			if ctx.Err() == nil && retryableError(err) && len(live) == 1 && !singleRetried {
				singleRetried = true
				if waitSingleRetryBackoff(ctx, singleCandidateRetryDelay) {
					index--
					continue
				}
			}
			if ctx.Err() != nil || !retryableError(err) || index == len(live)-1 {
				if retried {
					result.failoverFrom = &primary
				}
				return result
			}
			retried = true
			continue
		}
		result.failure = nil
		if resilienceRetry {
			if RetryableStatus(reply.Status) && index < len(live)-1 {
				_ = reply.Body.Close()
				retried = true
				continue
			}
			if ctx.Err() == nil && resilienceTransientStatus(reply.Status) && resilienceRetries < resilienceMaxRetries {
				retryAfter := parseRetryAfter(reply.Header.Get("Retry-After"), g.config.Now())
				nextAttempt := resilienceRetries + 1
				if delay, ok := nextResilienceDelay(nextAttempt, retryAfter, time.Until(retryDeadline), g.config.RetryBackoff); ok {
					recoveredFromStatus = reply.Status
					_ = reply.Body.Close()
					resilienceRetries++

					if waitSingleRetryBackoff(ctx, delay) {
						index = -1
						continue
					}
					result.failure = ctx.Err()
					result.response = nil
					if retried {
						result.failoverFrom = &primary
					}
					return result
				}
			}
			if retried && RetryableStatus(reply.Status) {
				result.exhausted = true
			}
			if retried && (result.connectionID == nil || *result.connectionID != primary || result.exhausted) {
				result.failoverFrom = &primary
			}
			if resilienceRetries > 0 && reply.Status >= 200 && reply.Status < 300 {
				result.recovered = true
				result.recoveredRetries = resilienceRetries
				result.recoveredFromStatus = recoveredFromStatus
			}
			result.response = reply
			return result
		}
		if len(live) == 1 && !singleRetried && ctx.Err() == nil && singleCandidateTransientStatus(reply.Status) {
			_ = reply.Body.Close()
			singleRetried = true
			if waitSingleRetryBackoff(ctx, singleCandidateRetryDelay) {
				index--
				continue
			}
			result.failure = ctx.Err()
			result.response = nil
			return result
		}
		if RetryableStatus(reply.Status) && index < len(live)-1 {
			// Nothing of this reply has been forwarded, so its body is closed
			// rather than read and the next candidate is tried.
			_ = reply.Body.Close()
			retried = true
			continue
		}
		if retried && RetryableStatus(reply.Status) {
			result.exhausted = true
		}
		if retried {
			// A standby really answered. The record must name the connection that
			// failed as well as the one that answered, or the user cannot tell that
			// a route is broken.
			result.failoverFrom = &primary
		}
		result.response = reply
		return result
	}
	return result
}

// resolveUsageContext asks the caller's resolver for the identity of one
// attempt. It runs per candidate because the provider account belongs to the
// connection that really answers, which may be the standby.
func (g *Gateway) resolveUsageContext(route string, selected *Model, candidate Candidate,
	headers map[string]string, promptCacheKey string) *UsageContext {
	if g.config.UsageSink == nil || g.config.ResolveUsageContext == nil {
		return nil
	}
	request := UsageContextRequest{Protocol: route, Model: selected.ID, ModelID: candidate.UpstreamID,
		ConnectionID: candidate.ConnectionID, UpstreamProtocol: candidate.UpstreamProtocol,
		Headers: headers, PromptCacheKey: promptCacheKey, At: g.config.Now().UnixMilli()}
	var resolved *UsageContext
	func() {
		defer func() { _ = recover() }()
		if context, err := g.config.ResolveUsageContext(request); err == nil {
			resolved = &context
		}
	}()
	return resolved
}
