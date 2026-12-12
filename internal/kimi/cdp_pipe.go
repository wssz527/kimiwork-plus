package kimi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// The official Kimi desktop speaks CDP over file descriptors 3 and 4 of its own
// process when it is started with -remote-debugging-pipe. Frames are JSON
// terminated by a NUL byte; there is no HTTP endpoint and no listening port.
// Everything here keeps that shape: no debug port is ever opened, and the pipe
// exists only for the child this package started.

const (
	// DefaultCallTimeout bounds one request. A page that stops answering must
	// not hold a caller forever.
	DefaultCallTimeout = 10 * time.Second
	// MaxFrameBytes bounds one inbound frame. The translation payload and page
	// snapshots are the largest legitimate messages.
	MaxFrameBytes = 4 << 20
	// MaxPendingCalls bounds concurrency so a stuck page cannot exhaust memory.
	MaxPendingCalls = 128
)

var (
	ErrPipeClosed    = errors.New("cdp_pipe_closed")
	ErrPipeBusy      = errors.New("cdp_pipe_busy")
	ErrPipeTimeout   = errors.New("cdp_pipe_timeout")
	ErrProtocolError = errors.New("cdp_protocol_error")
	// ErrSessionInvalid is the protocol answer for a session or target that no
	// longer exists: the page was reloaded, replaced or closed. It is a transport
	// fact, not a changed page contract.
	ErrSessionInvalid  = errors.New("cdp_session_invalid")
	ErrMessageTooLarge = errors.New("cdp_pipe_message_too_large")
)

// sessionInvalidMarkers are the Chromium messages that mean the session or its
// target is gone. They are matched on the protocol error text because CDP does
// not give these cases their own code.
var sessionInvalidMarkers = []string{
	"session with given id not found",
	"no target with given id found",
	"target closed",
	"inspected target navigated or closed",
	"cannot find context with specified id",
	"execution context was destroyed",
	"session closed",
	"not attached to an active page",
}

// Pipe is a CDP transport over a pair of byte streams. In production these are
// the child's fd4 (read) and fd3 (write); in tests they are pipes.
type Pipe struct {
	readable io.ReadCloser
	writable io.WriteCloser

	mu      sync.Mutex
	writing chan struct{}
	pending map[int]*call
	nextID  int
	closed  bool
	reason  string

	events   chan Event
	done     chan struct{}
	closeOne sync.Once
}

type call struct {
	resolve chan Result
}

// Result is a CDP response body.
type Result struct {
	Result          map[string]any `json:"result"`
	Error           map[string]any `json:"error"`
	SessionID       string         `json:"sessionId"`
	ExceptionDetail map[string]any `json:"exceptionDetails"`
}

func (r Result) evaluatedValue() (any, error) {
	if len(r.ExceptionDetail) > 0 || r.Result["exceptionDetails"] != nil {
		return nil, ErrRendererUnconfirmed
	}
	remote, ok := r.Result["result"].(map[string]any)
	if !ok {
		return nil, ErrRendererUnconfirmed
	}
	return remote["value"], nil
}

// Event is an unsolicited CDP message.
type Event struct {
	Method    string         `json:"method"`
	Params    map[string]any `json:"params"`
	SessionID string         `json:"sessionId"`
}

// NewPipe starts reading from readable and writes to writable. Dispose closes
// both streams and releases the reader goroutine.
func NewPipe(readable io.ReadCloser, writable io.WriteCloser) *Pipe {
	pipe := &Pipe{
		readable: readable,
		writable: writable,
		writing:  make(chan struct{}, 1),
		pending:  map[int]*call{},
		events:   make(chan Event, 512),
		done:     make(chan struct{}),
	}
	go pipe.readLoop()
	return pipe
}

// Events delivers unsolicited messages until the pipe closes.
func (p *Pipe) Events() <-chan Event { return p.events }

// Done is closed when the transport ends, for any reason.
func (p *Pipe) Done() <-chan struct{} { return p.done }

// closeReason reads the termination reason under the lock.
func (p *Pipe) closeReason() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reason
}

// Closed reports whether the transport has ended and why.
func (p *Pipe) Closed() (bool, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed, p.reason
}

func (p *Pipe) readLoop() {
	defer close(p.events)
	reader := bufio.NewReaderSize(p.readable, 64<<10)
	for {
		frame, err := readCDPFrame(reader)
		if err != nil {
			reason := ErrPipeClosed
			if errors.Is(err, ErrMessageTooLarge) {
				reason = ErrMessageTooLarge
			}
			p.dispose(reason.Error())
			return
		}
		p.dispatch(string(frame))
	}

}

func readCDPFrame(reader *bufio.Reader) ([]byte, error) {
	var frame bytes.Buffer
	for {
		remaining := MaxFrameBytes - frame.Len()
		if remaining < reader.Size() {
			for range remaining {
				value, err := reader.ReadByte()
				if err != nil {
					return nil, err
				}
				if value == 0 {
					return frame.Bytes(), nil
				}
				frame.WriteByte(value)
			}
			return nil, ErrMessageTooLarge
		}
		chunk, err := reader.ReadSlice(0)
		switch err {
		case bufio.ErrBufferFull:
			frame.Write(chunk)
		case nil:
			payload := chunk[:len(chunk)-1]
			if frame.Len() == 0 {
				return payload, nil
			}
			frame.Write(payload)
			return frame.Bytes(), nil
		default:
			return nil, err
		}
	}
}

func (p *Pipe) dispatch(payload string) {
	var message struct {
		ID        *int           `json:"id"`
		Method    string         `json:"method"`
		Params    map[string]any `json:"params"`
		SessionID string         `json:"sessionId"`
		Result    map[string]any `json:"result"`
		Error     map[string]any `json:"error"`
	}
	if json.Unmarshal([]byte(payload), &message) != nil {
		// A frame the transport cannot parse is dropped, not fatal: CDP
		// messages are independent and one bad frame must not end a session.
		return
	}
	if message.ID != nil {
		p.mu.Lock()
		waiter, ok := p.pending[*message.ID]
		if ok {
			delete(p.pending, *message.ID)
		}
		p.mu.Unlock()
		if ok {
			waiter.resolve <- Result{Result: message.Result, Error: message.Error, SessionID: message.SessionID}
		}
		return
	}
	switch message.Method {
	case "", "Runtime.consoleAPICalled", "Runtime.exceptionThrown", "Runtime.inspectRequested":
		return
	}
	select {
	case <-p.done:
		return
	default:
	}
	select {
	case <-p.done:
	case p.events <- Event{Method: message.Method, Params: message.Params, SessionID: message.SessionID}:
	default:
		// The event channel is a notification path, not a queue of record. A
		// slow consumer loses an event rather than blocking the reader, and
		// every consumer re-reads state it needs instead of trusting events.
	}
}

// Send issues one CDP call and waits for its response.
func (p *Pipe) Send(ctx context.Context, method string, params map[string]any, sessionID string, timeout time.Duration) (Result, error) {
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	p.mu.Lock()
	if p.closed {
		reason := p.reason
		p.mu.Unlock()
		return Result{}, fmt.Errorf("%w: %s", ErrPipeClosed, reason)
	}
	if len(p.pending) >= MaxPendingCalls {
		p.mu.Unlock()
		return Result{}, ErrPipeBusy
	}
	p.nextID++
	id := p.nextID
	waiter := &call{resolve: make(chan Result, 1)}
	p.pending[id] = waiter
	p.mu.Unlock()

	message := map[string]any{"id": id, "method": method, "params": params}
	if sessionID != "" {
		message["sessionId"] = sessionID
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		p.drop(id)
		return Result{}, ErrProtocolError
	}
	if len(encoded)+1 > MaxFrameBytes {
		p.drop(id)
		return Result{}, ErrMessageTooLarge
	}
	deadline, cancel := context.WithTimeoutCause(ctx, timeout, ErrPipeTimeout)
	defer cancel()
	if err := p.writeFrame(deadline, append(encoded, 0)); err != nil {
		p.drop(id)
		return Result{}, err
	}

	select {
	case result, open := <-waiter.resolve:
		if !open {
			return Result{}, fmt.Errorf("%w: %s", ErrPipeClosed, p.closeReason())
		}
		if result.Error != nil {
			return result, protocolError(result.Error)
		}
		return result, nil
	case <-deadline.Done():
		p.drop(id)
		return Result{}, context.Cause(deadline)
	case <-p.done:
		return Result{}, fmt.Errorf("%w: %s", ErrPipeClosed, p.closeReason())
	}
}

func (p *Pipe) writeFrame(ctx context.Context, frame []byte) error {
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-p.done:
		return fmt.Errorf("%w: %s", ErrPipeClosed, p.closeReason())
	case p.writing <- struct{}{}:
	}
	if err := context.Cause(ctx); err != nil {
		<-p.writing
		return err
	}
	if closed, reason := p.Closed(); closed {
		<-p.writing
		return fmt.Errorf("%w: %s", ErrPipeClosed, reason)
	}
	// A stalled write may have sent a partial NUL-delimited frame. The next
	// call cannot safely reuse that stream.
	stop := context.AfterFunc(ctx, func() { p.dispose(ErrPipeTimeout.Error()) })
	n, err := p.writable.Write(frame)
	interrupted := !stop()
	if interrupted {
		<-p.done
	}
	<-p.writing
	if interrupted {
		return context.Cause(ctx)
	}
	if err != nil || n != len(frame) {
		p.dispose(ErrPipeClosed.Error())
		return fmt.Errorf("%w: write failed", ErrPipeClosed)
	}
	return nil
}

func (p *Pipe) drop(id int) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

// protocolError classifies a CDP error object. A session or target that no
// longer exists is its own fact: the page is gone, which a caller may repair by
// re-attaching, and which must never be reported as a changed contract.
func protocolError(detail map[string]any) error {
	message, _ := detail["message"].(string)
	lowered := strings.ToLower(message)
	for _, marker := range sessionInvalidMarkers {
		if strings.Contains(lowered, marker) {
			return fmt.Errorf("%w: %s", ErrSessionInvalid, message)
		}
	}
	if code, ok := detail["code"].(float64); ok && code == -32001 {
		// -32001 is "session not found" in the CDP protocol.
		return fmt.Errorf("%w: %s", ErrSessionInvalid, message)
	}
	return fmt.Errorf("%w: %s", ErrProtocolError, message)
}

// dispose ends the transport once, rejecting every waiter and closing the
// underlying streams so readLoop exits and closes the events channel.
func (p *Pipe) dispose(reason string) {
	p.closeOne.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.reason = reason
		pending := p.pending
		p.pending = map[int]*call{}
		p.mu.Unlock()
		for _, waiter := range pending {
			close(waiter.resolve)
		}
		close(p.done)
		if p.readable != nil {
			_ = p.readable.Close()
		}
		switch p.writable.(type) {
		case *os.File, *io.PipeWriter:
			// These stream types support concurrent Close, which unblocks a pending Write.
			_ = p.writable.Close()
		default:
			p.writing <- struct{}{}
			if p.writable != nil {
				_ = p.writable.Close()
			}
			<-p.writing
		}
	})
}

// Dispose closes the transport from the caller side.
func (p *Pipe) Dispose() { p.dispose(ErrPipeClosed.Error()) }
