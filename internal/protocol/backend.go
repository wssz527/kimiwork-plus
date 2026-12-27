package protocol

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// RequestOptions is everything one forwarded request needs beyond its body.
type RequestOptions struct {
	// Headers are the whitelisted session headers from the client.
	Headers map[string]string
	// ConnectionID selects the endpoint; nil means the legacy single upstream.
	ConnectionID *string
	// Model is the catalog row this attempt is served as. A row naming a Messages
	// upstream is served from that conversion path; every other row keeps the
	// OpenAI wire it always had. A failover attempt passes a copy whose
	// `UpstreamProtocol` is the candidate's own, so one model can span two wires.
	Model           *Model
	PromptCacheKey  string
	sessionDocument *Document
}

// UpstreamResponse is a reply this process has to forward byte for byte.
type UpstreamResponse struct {
	Status int
	Header http.Header
	Body   io.ReadCloser
}

// Endpoint is one upstream base URL with one credential. An empty ID is the
// legacy `upstream` block, which existing callers keep addressing as nil.
type Endpoint struct {
	ID             string
	BaseURL        string
	APIKey         string
	Authorize      func(*http.Request) error
	Protocols      []string
	SessionHeader  string
	UserAgent      string
	OptionalAPIKey bool
	ProxyPolicy    string
	ProxyURL       string
}

// declaredProtocol is the one wire this connection's supplier speaks. An empty
// answer means the connection was saved before a connection named a protocol,
// and that document keeps the per-model routing it always had.
func (e *Endpoint) declaredProtocol() string {
	if e == nil || len(e.Protocols) != 1 {
		return ""
	}
	return e.Protocols[0]
}

// ValidateBaseURL enforces that a base URL is configuration, not input:
// credentials in the URL, query strings and fragments are rejected rather than
// quietly stripped.
func ValidateBaseURL(value string) (string, error) {
	parsed, err := url.Parse(value)
	if err != nil {
		return "", ErrInvalidBaseURL
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", ErrInvalidBaseURL
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(value, "#") {
		return "", ErrInvalidBaseURL
	}
	if parsed.Hostname() == "" {
		return "", ErrInvalidBaseURL
	}
	if parsed.Scheme == "http" && !loopbackHost(parsed.Hostname()) {
		return "", ErrInvalidBaseURL
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func loopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	address, err := netip.ParseAddr(host)
	return err == nil && address.Unmap().IsLoopback()
}

func IsLoopbackBaseURL(base string) bool {
	u, err := url.Parse(base)
	return err == nil && loopbackHost(u.Hostname())
}

func SameUpstreamOrigin(base, other string) bool {
	a, err := url.Parse(base)
	if err != nil || a.Hostname() == "" {
		return false
	}
	b, err := url.Parse(other)
	if err != nil || a.Scheme != b.Scheme || !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return upstreamPort(a) == upstreamPort(b)
}

func upstreamPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// HTTPBackend holds every configured connection at once and dispatches each
// request by connection id.
type HTTPBackend struct {
	endpoints      map[string]*Endpoint
	sessionHeaders map[string]struct{}
	models         []Model
	client         *http.Client
	// now is injectable so a test can pin `created_at`.
	now func() int64
}

var defaultBackendClient = &http.Client{Transport: defaultBackendTransport, CheckRedirect: refuseRedirect}

// NewBackend builds a backend from a validated catalog and endpoint table.
// `key` is the map key for the legacy block: the empty string.
func NewBackend(endpoints []Endpoint, models []Model) (*HTTPBackend, error) {
	table := make(map[string]*Endpoint, len(endpoints))
	sessionHeaders := make(map[string]struct{})
	for _, endpoint := range endpoints {
		if endpoint.ID != "" {
			if !connectionIDPattern(endpoint.ID) {
				return nil, ErrInvalidConnection
			}
		}
		base, err := ValidateBaseURL(endpoint.BaseURL)
		if err != nil {
			return nil, err
		}
		copied := endpoint
		copied.BaseURL = base
		if normPolicy, err := validateProxyPolicy(copied.ProxyPolicy); err != nil {
			return nil, err
		} else {
			copied.ProxyPolicy = normPolicy
		}
		copied.ProxyURL = strings.TrimSpace(copied.ProxyURL)
		if copied.ProxyURL != "" && !isLoopbackProxyTarget(base) {
			parsedProxy, err := parseProxyURL(copied.ProxyURL)
			if err != nil {
				return nil, err
			}
			copied.ProxyURL = parsedProxy.String()
		}
		copied.OptionalAPIKey = copied.OptionalAPIKey && IsLoopbackBaseURL(base)
		if copied.OptionalAPIKey && copied.APIKey == "local" {
			copied.APIKey = ""
		}
		if copied.APIKey == "" && !copied.OptionalAPIKey {
			return nil, ErrInvalidAPIKey
		}
		copied.SessionHeader = strings.ToLower(copied.SessionHeader)
		if copied.SessionHeader != "" {
			sessionHeaders[copied.SessionHeader] = struct{}{}
		}
		if copied.ID != "" {
			if _, dup := table[copied.ID]; dup {
				return nil, ErrInvalidConnection
			}
		} else if _, dup := table[""]; dup {
			return nil, ErrInvalidConnection
		}
		table[copied.ID] = &copied
	}
	return &HTTPBackend{endpoints: table, models: models, sessionHeaders: sessionHeaders,
		client: defaultBackendClient, now: func() int64 { return time.Now().Unix() }}, nil
}

// Models returns the catalog this backend serves.
func (b *HTTPBackend) Models() []Model { return b.models }

// Has reports whether this live process can reach a connection.
func (b *HTTPBackend) Has(connectionID *string) bool {
	_, ok := b.endpoints[keyOfConnection(connectionID)]
	return ok
}

// ConnectionIDs lists every named connection, without its credential.
func (b *HTTPBackend) ConnectionIDs() []string {
	out := make([]string, 0, len(b.endpoints))
	for id := range b.endpoints {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

func keyOfConnection(id *string) string {
	if id == nil {
		return ""
	}
	return *id
}

// Connection resolves one endpoint, refusing an unknown id rather than falling
// back to the legacy block.
func (b *HTTPBackend) Connection(connectionID *string) (*Endpoint, error) {
	endpoint, ok := b.endpoints[keyOfConnection(connectionID)]
	if !ok {
		if connectionID == nil {
			return nil, ErrConnectionUnavailable
		}
		return nil, ErrInvalidConnectionID
	}
	return endpoint, nil
}

// Request forwards one Kimi request. `payload` is the already-normalised body
// (model rewritten to the upstream id, instructions applied).
func (b *HTTPBackend) Request(ctx context.Context, route string, payload []byte, options RequestOptions) (*UpstreamResponse, error) {
	if route != ProtocolChat && route != ProtocolResponses {
		return nil, ErrInvalidProtocol
	}
	endpoint, err := b.Connection(options.ConnectionID)
	if err != nil {
		return nil, err
	}
	if options.Model != nil && options.Model.IsAnthropic() {
		// The row's own protocol names the family the connection must speak, so a
		// Chat request served from a Messages row is allowed when the endpoint
		// lists either wire. A Messages upstream stays a row-level format: it is
		// carried by `upstreamProtocol` on the model, not by the connection.
		if len(endpoint.Protocols) > 0 && !contains(endpoint.Protocols, route) &&
			!contains(endpoint.Protocols, options.Model.Protocol) {
			return nil, ErrInvalidProtocol
		}
		return b.anthropic(ctx, route, payload, options, endpoint)
	}
	wire := upstreamWire(route, options.Model, endpoint)
	if wire != route {
		// The only conversion this process performs between the two Kimi routes
		// and the two OpenAI wires is Chat in, Responses out. Everything else is a
		// request the connection cannot answer.
		if route != ProtocolChat || wire != ProtocolResponses {
			return nil, ErrInvalidProtocol
		}
		return b.responsesFromChat(ctx, payload, options, endpoint)
	}
	path := "/chat/completions"
	if route == ProtocolResponses {
		path = "/responses"
	}
	cleaned := cleanOpenAIHistory(payload, route)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.BaseURL+path, bytes.NewReader(cleaned))
	if err != nil {
		return nil, err
	}
	b.requestHeaders(request, endpoint, options, payload, false)
	reply, err := b.do(request, endpoint)
	if err != nil {
		return nil, err
	}
	return &UpstreamResponse{Status: reply.StatusCode, Header: reply.Header, Body: reply.Body}, nil
}

func setUpstreamAuth(header http.Header, key string, anthropic bool) {
	if anthropic {
		header.Set("anthropic-version", AnthropicVersion)
		if key != "" {
			header.Set("x-api-key", key)
		}
	} else if key != "" {
		header.Set("Authorization", "Bearer "+key)
	}
}

func (b *HTTPBackend) requestHeaders(request *http.Request, endpoint *Endpoint, options RequestOptions, payload []byte, anthropic bool) {
	request.Header.Set("Content-Type", "application/json")
	setUpstreamAuth(request.Header, endpoint.APIKey, anthropic)
	for name, value := range options.Headers {
		lower := strings.ToLower(name)
		_, providerOnly := b.sessionHeaders[lower]
		if !providerOnly || lower == endpoint.SessionHeader || lower == "x-session-id" || lower == "session_id" {
			request.Header.Set(name, value)
		}
	}
	if endpoint.UserAgent != "" {
		request.Header.Set("User-Agent", endpoint.UserAgent)
	}
	if endpoint.SessionHeader != "" {
		request.Header.Set(endpoint.SessionHeader, upstreamSessionID(endpoint, request.Header, payload, options))
	}
}

func upstreamSessionID(endpoint *Endpoint, headers http.Header, payload []byte, options RequestOptions) string {
	for _, name := range [...]string{endpoint.SessionHeader, "x-session-id", "session_id"} {
		if value := strings.TrimSpace(headers.Get(name)); value != "" {
			return value
		}
	}
	opening := ""
	if key := validSessionKey(options.PromptCacheKey); key != "" {
		return key
	}
	doc := options.sessionDocument
	if doc == nil {
		doc, _ = ParseDocument(payload)
	}
	if doc != nil {
		key, _ := rawString(doc.values["prompt_cache_key"])
		if key := validSessionKey(key); key != "" {
			return key
		}
		opening = strings.Join(strings.Fields(sessionOpening(doc)), " ")
	}
	sum := sha256.Sum256([]byte(endpoint.ID + "\x00" + opening))
	return "ses_kwp_" + hex.EncodeToString(sum[:8])
}

func validSessionKey(value string) string {
	key := strings.TrimSpace(value)
	if strings.IndexFunc(key, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
		return ""
	}
	return key
}

func sessionOpening(payload *Document) string {
	rows := bytes.TrimSpace(payload.values["messages"])
	if len(rows) == 0 || rows[0] != '[' {
		input := payload.values["input"]
		if text, ok := rawString(input); ok && !bytes.Equal(bytes.TrimSpace(input), []byte("null")) {
			return text
		}
		rows = input
	}
	scanner := json.NewDecoder(bytes.NewReader(rows))
	var system string
	if start, err := scanner.Token(); err == nil && start == json.Delim('[') {
		for scanner.More() {
			var raw json.RawMessage
			if scanner.Decode(&raw) != nil {
				break
			}
			var message map[string]json.RawMessage
			if json.Unmarshal(raw, &message) != nil {
				continue
			}
			role, _ := rawString(message["role"])
			if role != "user" && (role != "system" || system != "") {
				continue
			}
			var content any
			_ = json.Unmarshal(message["content"], &content)
			text := strings.Join(responsesTextParts(content), " ")
			if role == "user" {
				if strings.TrimSpace(text) != "" {
					return text
				}
				break
			}
			if !isManagedMessage(map[string]any{"role": role, "content": content}) {
				system = strings.TrimSpace(text)
			}
		}
	}
	if system != "" {
		return system
	}
	instructions, _ := rawString(payload.values["instructions"])
	return instructions
}

// responsesUpstream decides whether one attempt has to be sent to the OpenAI
// `/responses` wire even though the client spoke Chat. The candidate's own
// override wins, because a failover standby may speak a different wire from the
// row it stands in for; a connection that only offers Chat keeps the Chat path
// so an explicitly chat-only standby is not refused.
func responsesUpstream(model *Model, endpoint *Endpoint) bool {
	if model == nil || model.IsAnthropic() {
		return false
	}
	if model.UpstreamProtocol != nil {
		switch *model.UpstreamProtocol {
		case ProtocolChat:
			return false
		case ProtocolResponses:
			return true
		}
	}
	if model.Protocol != ProtocolResponses {
		return false
	}
	if endpoint != nil && len(endpoint.Protocols) > 0 &&
		!contains(endpoint.Protocols, ProtocolResponses) && contains(endpoint.Protocols, ProtocolChat) {
		return false
	}
	return true
}

// upstreamWire is the wire one attempt is actually sent on. A connection that
// declares a protocol decides it for every model on it: the declaration is the
// supplier's contract, so a Chat request on a Responses connection is bridged
// and a Chat connection is never asked to answer `/responses`, whatever route
// family the model id maps to. A connection saved before declarations existed
// keeps the per-model rule it always had.
func upstreamWire(route string, model *Model, endpoint *Endpoint) string {
	if declared := endpoint.declaredProtocol(); declared != "" {
		return declared
	}
	if route == ProtocolChat && responsesUpstream(model, endpoint) {
		return ProtocolResponses
	}
	return route
}

type connectedError struct{ error }

func (e *connectedError) Unwrap() error { return e.error }

type preSendError struct {
	err error
}

func (e *preSendError) Error() string { return e.err.Error() }
func (e *preSendError) Unwrap() error { return e.err }

func (b *HTTPBackend) clientFor(endpoint *Endpoint) (*http.Client, error) {
	if endpoint == nil {
		if b.client != nil {
			return b.client, nil
		}
		return defaultBackendClient, nil
	}
	if b.client != nil && b.client != defaultBackendClient {
		baseTransport, ok := b.client.Transport.(*http.Transport)
		if !ok {
			return b.client, nil
		}
		if endpoint.ProxyPolicy == "" && endpoint.ProxyURL == "" {
			return b.client, nil
		}
		client, err := HTTPClientForProxy(endpoint.BaseURL, endpoint.ProxyPolicy, endpoint.ProxyURL, baseTransport)
		if err != nil {
			return nil, err
		}
		client.Timeout = b.client.Timeout
		return client, nil
	}
	return HTTPClientForProxy(endpoint.BaseURL, endpoint.ProxyPolicy, endpoint.ProxyURL, nil)
}

func (b *HTTPBackend) do(request *http.Request, endpoint *Endpoint) (*http.Response, error) {
	if endpoint.Authorize != nil {
		if err := endpoint.Authorize(request); err != nil {
			return nil, err
		}
	}
	client, err := b.clientFor(endpoint)
	if err != nil {
		return nil, err
	}
	var gotConn atomic.Bool
	trace := &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) {
			gotConn.Store(true)
		},
	}
	traced := request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	reply, err := client.Do(traced)
	if err != nil {
		var urlErr *url.Error
		if gotConn.Load() {
			return nil, &connectedError{err}
		}
		if _, ok := client.Transport.(*http.Transport); ok && errors.As(err, &urlErr) {
			return nil, &preSendError{err: err}
		}
		return nil, err
	}
	return reply, nil
}

// anthropic converts both directions for one Messages upstream.
func (b *HTTPBackend) anthropic(ctx context.Context, route string, payload []byte, options RequestOptions, endpoint *Endpoint) (*UpstreamResponse, error) {
	var decoded map[string]any
	if err := json.Unmarshal(payload, &decoded); err != nil {
		return nil, ErrInvalidRequest
	}
	body, err := ToAnthropicRequest(route, decoded)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, ErrInvalidRequest
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.BaseURL+"/messages", bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	b.requestHeaders(request, endpoint, options, payload, true)
	reply, err := b.do(request, endpoint)
	if err != nil {
		return nil, err
	}
	if reply.StatusCode < 200 || reply.StatusCode >= 300 {
		// A failed request keeps the vendor's own status and error envelope,
		// rewritten into the shape Kimi already parses.
		raw, _ := io.ReadAll(io.LimitReader(reply.Body, UsageScanLimit))
		_ = reply.Body.Close()
		body := AnthropicErrorBody(raw, reply.StatusCode)
		header := reply.Header.Clone()
		header.Set("Content-Type", "application/json")
		return &UpstreamResponse{Status: reply.StatusCode, Header: header,
			Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	streamed, _ := body["stream"].(bool)
	if !streamed {
		raw, err := io.ReadAll(io.LimitReader(reply.Body, 64*1024*1024))
		_ = reply.Body.Close()
		if err != nil {
			return nil, err
		}
		var message map[string]any
		if json.Unmarshal(raw, &message) != nil || message == nil {
			// A reply this cannot parse is an upstream contract violation, not
			// an empty answer.
			return nil, ErrInvalidUpstreamResponse
		}
		var shaped map[string]any
		if route == ProtocolChat {
			shaped, err = FromAnthropicChat(message, b.now())
		} else {
			shaped, err = FromAnthropicResponses(message, b.now())
		}
		if err != nil {
			return nil, err
		}
		encoded, _ := json.Marshal(shaped)
		header := http.Header{}
		header.Set("Content-Type", "application/json")
		return &UpstreamResponse{Status: reply.StatusCode, Header: header,
			Body: io.NopCloser(bytes.NewReader(encoded))}, nil
	}
	translator, err := NewStreamTranslator(route, 1024*1024)
	if err != nil {
		_ = reply.Body.Close()
		return nil, err
	}
	header := http.Header{}
	header.Set("Content-Type", "text/event-stream")
	return &UpstreamResponse{Status: reply.StatusCode, Header: header,
		Body: &translatedBody{upstream: reply.Body, translator: translator}}, nil
}

// responsesFromChat serves a Chat request from an upstream that only offers the
// OpenAI Responses API. The request is converted after history cleaning, so a
// stored reasoning field can never reach an upstream that rejects it.
func (b *HTTPBackend) responsesFromChat(ctx context.Context, payload []byte, options RequestOptions, endpoint *Endpoint) (*UpstreamResponse, error) {
	cleaned := cleanOpenAIHistory(payload, ProtocolChat)
	var decoded map[string]any
	if err := json.Unmarshal(cleaned, &decoded); err != nil {
		return nil, ErrInvalidRequest
	}
	body, err := ToResponsesFromChat(decoded, options.Model)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, ErrInvalidRequest
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.BaseURL+"/responses", bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	b.requestHeaders(request, endpoint, options, payload, false)
	reply, err := b.do(request, endpoint)
	if err != nil {
		return nil, err
	}
	if reply.StatusCode < 200 || reply.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(reply.Body, UsageScanLimit))
		_ = reply.Body.Close()
		body := ResponsesErrorBody(raw, reply.StatusCode)
		header := reply.Header.Clone()
		header.Set("Content-Type", "application/json")
		return &UpstreamResponse{Status: reply.StatusCode, Header: header,
			Body: io.NopCloser(bytes.NewReader(body))}, nil
	}
	streamed, _ := body["stream"].(bool)
	if !streamed {
		raw, err := io.ReadAll(io.LimitReader(reply.Body, 64*1024*1024))
		_ = reply.Body.Close()
		if err != nil {
			return nil, err
		}
		var response map[string]any
		if json.Unmarshal(raw, &response) != nil || response == nil {
			return nil, ErrInvalidUpstreamResponse
		}
		shaped, err := FromResponsesToChat(response, b.now())
		if err != nil {
			return nil, err
		}
		encoded, _ := json.Marshal(shaped)
		header := http.Header{}
		header.Set("Content-Type", "application/json")
		return &UpstreamResponse{Status: reply.StatusCode, Header: header,
			Body: io.NopCloser(bytes.NewReader(encoded))}, nil
	}
	translator, err := NewResponsesChatTranslator(1024 * 1024)
	if err != nil {
		_ = reply.Body.Close()
		return nil, err
	}
	header := http.Header{}
	header.Set("Content-Type", "text/event-stream")
	return &UpstreamResponse{Status: reply.StatusCode, Header: header,
		Body: &translatedBody{upstream: reply.Body, translator: translator}}, nil
}

// streamTranslator is the byte-level contract every upstream wire conversion
// satisfies, so translatedBody does not depend on which one produced the bytes.
type streamTranslator interface {
	Push(chunk []byte) []byte
	End() []byte
}

// translatedBody pulls the upstream lazily, so a client that goes away cancels
// the upstream body through the gateway's own cancellation instead of draining
// a reply nobody will read.
type translatedBody struct {
	upstream   io.ReadCloser
	translator streamTranslator
	pending    []byte
	terminal   error
	finished   bool
}

func (t *translatedBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	var buffer *[32 * 1024]byte
	if len(t.pending) == 0 && !t.finished {
		buffer = streamBuffers.Get().(*[32 * 1024]byte)
		defer streamBuffers.Put(buffer)
	}
	for len(t.pending) == 0 {
		if t.finished {
			return 0, io.EOF
		}
		if err := t.terminal; err != nil {
			t.finished = true
			if err != io.EOF {
				return 0, err
			}
			t.pending = t.translator.End()
			continue
		}
		n, err := t.upstream.Read(buffer[:])
		t.terminal = err
		if n > 0 {
			t.pending = t.translator.Push(buffer[:n])
		}
	}
	n := copy(p, t.pending)
	t.pending = t.pending[n:]
	if len(t.pending) == 0 {
		t.pending = nil
	}
	return n, nil
}

func (t *translatedBody) Close() error { return t.upstream.Close() }
