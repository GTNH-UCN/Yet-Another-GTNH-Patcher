package netclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

type idleTestBody struct {
	ctx      context.Context
	reads    int
	progress bool
	closed   bool
}

func (b *idleTestBody) Read(p []byte) (int, error) {
	if b.progress && b.reads < 3 {
		time.Sleep(40 * time.Second)
		b.reads++
		p[0] = 'x'
		return 1, nil
	}
	<-b.ctx.Done()
	return 0, b.ctx.Err()
}

func (b *idleTestBody) Close() error { b.closed = true; return nil }

func TestIdleTimeoutStartsAgainAfterEachRead(t *testing.T) {
	for _, progress := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			var body *idleTestBody
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				body = &idleTestBody{ctx: req.Context(), progress: progress}
				resp := protocolResponse(req, 200, "")
				resp.Body = body
				return resp, nil
			})}
			req, _ := http.NewRequest(http.MethodGet, "https://example.com/file", nil)
			start := time.Now()
			resp, err := doDownloadRequest(client, req, downloadIdleTimeout)
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if !errors.Is(err, errDownloadIdle) {
				t.Fatalf("wrong timeout: %v", err)
			}
			want := 60 * time.Second
			if progress {
				want += 120 * time.Second
			}
			if time.Since(start) != want || len(data) != body.reads {
				t.Fatalf("idle deadline: elapsed=%v reads=%d", time.Since(start), body.reads)
			}
			if err := resp.Body.Close(); err != nil || !body.closed {
				t.Fatalf("body cleanup: %v", err)
			}
		})
	}
}

func TestIdleTimerStopsOnEOFAndClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) { return protocolResponse(req, 200, "done"), nil })}
		req, _ := http.NewRequest(http.MethodGet, "https://example.com/file", nil)
		resp, err := doDownloadRequest(client, req, downloadIdleTimeout)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		if err != nil || string(data) != "done" {
			t.Fatalf("read: %q %v", data, err)
		}
		body := resp.Body.(*idleReadCloser)
		time.Sleep(2 * downloadIdleTimeout)
		if context.Cause(body.ctx) != nil {
			t.Fatal("EOF left idle timer active")
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(context.Cause(body.ctx), context.Canceled) {
			t.Fatal("Close did not release request context")
		}
	})
}

func TestIdleRequestCancellationIsNotTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
			resp := protocolResponse(req, 200, "")
			resp.Body = &idleTestBody{ctx: req.Context()}
			return resp, nil
		})}
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com/file", nil)
		resp, err := doDownloadRequest(client, req, downloadIdleTimeout)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		_, err = io.ReadAll(resp.Body)
		if !errors.Is(err, context.Canceled) || errors.Is(err, errDownloadIdle) {
			t.Fatalf("cancel became timeout: %v", err)
		}
		_ = resp.Body.Close()
	})
}

func TestIdleFailureCanRetrySingleStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			resp := protocolResponse(req, 200, "ok")
			if calls == 1 {
				resp.Body = &idleTestBody{ctx: req.Context()}
			}
			return resp, nil
		})}
		// 只验证现有重试入口；暂存目录由 testing 管理，下载成功须释放第一次请求。
		dest := t.TempDir() + "/file"
		if err := downloadSingleWithRetry(context.Background(), client, "https://example.com/file", "*/*", 2, "", dest, nil); err != nil || calls != 2 {
			t.Fatalf("retry: calls=%d err=%v", calls, err)
		}
	})
}

func TestIdleCloseStopsActiveTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
			resp := protocolResponse(req, 200, "")
			resp.Body = &idleTestBody{ctx: req.Context()}
			return resp, nil
		})}
		req, _ := http.NewRequest(http.MethodGet, "https://example.com/file", nil)
		resp, err := doDownloadRequest(client, req, downloadIdleTimeout)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		time.Sleep(2 * downloadIdleTimeout)
		if cause := context.Cause(resp.Body.(*idleReadCloser).ctx); !errors.Is(cause, context.Canceled) {
			t.Fatalf("Close failed to stop active timer: %v", cause)
		}
	})
}
