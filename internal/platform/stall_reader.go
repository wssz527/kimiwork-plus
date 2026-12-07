package platform

import (
	"context"
	"io"
	"time"
)

// StallReader cancels a request when its body stops producing data. A single
// consumer owns the timer, and a timeout retires it before another Read.
type StallReader struct {
	body    io.Reader
	cancel  context.CancelFunc
	timeout time.Duration
	timer   *time.Timer
	expired chan struct{}
	stalled bool
}

func NewStallReader(body io.Reader, timeout time.Duration, cancel context.CancelFunc) *StallReader {
	return &StallReader{body: body, timeout: timeout, cancel: cancel}
}

func (r *StallReader) Read(p []byte) (int, error) {
	if r.timeout <= 0 || r.stalled {
		return r.body.Read(p)
	}
	if r.timer == nil {
		r.expired = make(chan struct{})
		r.timer = time.AfterFunc(r.timeout, func() { r.cancel(); close(r.expired) })
	} else {
		r.timer.Reset(r.timeout)
	}
	n, err := r.body.Read(p)
	if !r.timer.Stop() {
		<-r.expired
		r.stalled = true
	}
	return n, err
}

func (r *StallReader) Stalled() bool { return r.stalled }

func (r *StallReader) Close() {
	if r.timer != nil {
		r.timer.Stop()
	}
}
