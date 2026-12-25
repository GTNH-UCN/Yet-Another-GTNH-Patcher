package netclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"
)

var errDownloadIdle = errors.New("下载响应连续 60 秒未收到数据")

// 每个响应独立计时，避免 HTTP/2 上其他下载的流量掩盖当前分片停滞。
func doDownloadRequest(client *http.Client, req *http.Request, idle time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	resp, err := client.Do(req.Clone(ctx))
	if err != nil {
		cancel(nil)
		// CDN 重定向可能携带短期签名。保留可解包的网络错误，日志中不显示凭据。
		if u, ok := err.(*url.Error); ok {
			safe := *u
			safe.URL = req.URL.Scheme + "://" + req.URL.Host + req.URL.EscapedPath()
			return nil, &safe
		}
		return nil, err
	}
	body := &idleReadCloser{body: resp.Body, ctx: ctx, cancel: cancel, idle: idle, deadline: time.Now().Add(idle)}
	body.mu.Lock()
	body.timer = time.AfterFunc(idle, body.expire)
	body.mu.Unlock()
	resp.Body = body
	return resp, nil
}

type idleReadCloser struct {
	body     io.ReadCloser
	ctx      context.Context
	cancel   context.CancelCauseFunc
	idle     time.Duration
	mu       sync.Mutex
	timer    *time.Timer
	deadline time.Time
	stopped  bool
}

func (b *idleReadCloser) expire() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	// Reset 时旧回调可能已经排队；以最新读取时间为准，不能提前取消。
	if remaining := time.Until(b.deadline); remaining > 0 {
		b.timer.Reset(remaining)
		return
	}
	b.stopped = true
	b.cancel(errDownloadIdle)
}

func (b *idleReadCloser) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	b.mu.Lock()
	if !b.stopped {
		if err != nil {
			b.stopped = true
			b.timer.Stop()
		} else if n > 0 {
			b.deadline = time.Now().Add(b.idle)
			b.timer.Reset(b.idle)
		}
	}
	b.mu.Unlock()
	if errors.Is(context.Cause(b.ctx), errDownloadIdle) {
		return n, errDownloadIdle
	}
	return n, err
}

func (b *idleReadCloser) Close() error {
	b.mu.Lock()
	b.stopped = true
	b.timer.Stop()
	b.mu.Unlock()
	b.cancel(nil)
	return b.body.Close()
}
