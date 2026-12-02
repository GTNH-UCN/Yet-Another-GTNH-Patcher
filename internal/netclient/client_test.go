package netclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/config"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

func TestDownloadMultipartWithRetryAndSHA256(t *testing.T) {
	// 构造 1.5 MiB 测试数据以触发多线程 Range 并发分片
	payload := make([]byte, 1536*1024)
	for i := range payload {
		payload[i] = byte((i*31 + 17) & 0xFF)
	}
	sum := sha256.Sum256(payload)
	expectedSHA := hex.EncodeToString(sum[:])

	var rangeHits atomic.Int32
	var injectedFailure atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if !strings.HasPrefix(rng, "bytes=") {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}

		parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
		start, _ := strconv.Atoi(parts[0])
		end, _ := strconv.Atoi(parts[1])
		if end >= len(payload) {
			end = len(payload) - 1
		}

		// 在非探测分片注入一次瞬时 HTTP 502 错误，验证单分片自动重试与字节计数回滚
		if start > 0 && injectedFailure.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusBadGateway)
			return
		}

		rangeHits.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[start : end+1])
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "downloaded.bin")
	asset := ReleaseAsset{
		Name:   "test.bin",
		URL:    srv.URL + "/asset",
		Size:   int64(len(payload)),
		Digest: "sha256:" + expectedSHA,
	}

	var maxSeenThreads int
	err := DownloadAsset(context.Background(), proxy.State{Mode: config.ProxyModeDirect}, 8, asset, dest, func(p ProgressReport) {
		if p.Threads > maxSeenThreads {
			maxSeenThreads = p.Threads
		}
	})
	if err != nil {
		t.Fatalf("DownloadAsset multipart failed: %v", err)
	}

	if rangeHits.Load() < 3 {
		t.Fatalf("expected multiple concurrent range requests, got %d", rangeHits.Load())
	}
	if maxSeenThreads <= 1 {
		t.Fatalf("expected multi-thread progress reporting, got Threads=%d", maxSeenThreads)
	}

	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("downloaded payload bytes do not match original")
	}

	// 验证 SHA-256 篡改拦截
	badAsset := asset
	badAsset.Digest = "sha256:" + strings.Repeat("0", 64)
	badDest := filepath.Join(t.TempDir(), "bad.bin")
	if err := DownloadAsset(context.Background(), proxy.State{Mode: config.ProxyModeDirect}, 4, badAsset, badDest, nil); err == nil {
		t.Fatal("expected SHA-256 mismatch error, got nil")
	}
}
