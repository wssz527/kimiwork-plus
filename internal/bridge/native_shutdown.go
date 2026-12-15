package bridge

import (
	"context"
	"time"
)

func (n *Native) backgroundContext(parent context.Context) context.Context {
	n.bgMu.Lock()
	defer n.bgMu.Unlock()
	return n.backgroundContextLocked(parent)
}

func (n *Native) backgroundContextLocked(parent context.Context) context.Context {
	if n.rootCtx == nil {
		n.rootCtx, n.rootCancel = context.WithCancel(parent)
	}
	return n.rootCtx
}

func (n *Native) beginBackground() (context.Context, func()) {
	n.bgMu.Lock()
	defer n.bgMu.Unlock()
	ctx := n.backgroundContextLocked(context.Background())
	if ctx.Err() != nil {
		return ctx, nil
	}
	n.bgWG.Add(1)
	return ctx, n.bgWG.Done
}

func (n *Native) startBackground(run func(context.Context)) bool {
	ctx, done := n.beginBackground()
	if done == nil {
		return false
	}
	go func() {
		defer done()
		run(ctx)
	}()
	return true
}

func (n *Native) Close(ctx context.Context) error {
	n.bgMu.Lock()
	if n.closed == nil {
		n.backgroundContextLocked(context.Background())
		n.rootCancel()
		n.closed = make(chan struct{})
		go n.closeBackground(n.closed)
	}
	closed := n.closed
	n.bgMu.Unlock()
	select {
	case <-closed:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (n *Native) closeBackground(closed chan struct{}) {
	defer close(closed)
	n.autoSync.stop()
	if n.autoTakeover != nil {
		n.autoTakeover.stop()
	}
	n.bgWG.Wait()
	if n.controller != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		n.controller.DetachInjection(ctx)
		cancel()
	}
	n.workUsage.Flush()
	n.closeBYOK()
	if n.web != nil {
		n.web.Close()
	}
	n.profileMu.Lock()
	defer n.profileMu.Unlock()
	if n.mcp != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = n.mcp.Close(ctx)
	}
}
