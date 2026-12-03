package netclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestKnownSmallDownloadsUseOneFullRequest(t *testing.T) {
	for _, size := range []int{0, 1, minMultipartSize - 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			payload := bytes.Repeat([]byte("x"), size)
			sum := sha256.Sum256(payload)
			calls := 0
			client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Header.Get("Range") != "" {
					t.Fatalf("known small file sent Range: %s", req.Header.Get("Range"))
				}
				return protocolResponse(req, 200, string(payload)), nil
			})}
			dest := filepath.Join(t.TempDir(), "payload")
			if err := DownloadURL(context.Background(), client, 8, int64(size), "https://example.com/payload", hex.EncodeToString(sum[:]), dest, nil); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(dest)
			if err != nil || !bytes.Equal(got, payload) || calls != 1 {
				t.Fatalf("calls=%d content differs=%v err=%v", calls, !bytes.Equal(got, payload), err)
			}
		})
	}
}

func TestKnownLargeDownloadStillUsesMultipart(t *testing.T) {
	payload := bytes.Repeat([]byte("a"), 4*minMultipartSize)
	sum := sha256.Sum256(payload)
	var calls atomic.Int32
	client := &http.Client{Transport: protocolTransport(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		var start, end int
		if _, err := fmt.Sscanf(req.Header.Get("Range"), "bytes=%d-%d", &start, &end); err != nil {
			return nil, fmt.Errorf("large file lost range request: %w", err)
		}
		resp := protocolResponse(req, 206, string(payload[start:end+1]))
		resp.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		return resp, nil
	})}
	dest := filepath.Join(t.TempDir(), "payload")
	if err := DownloadURL(context.Background(), client, 4, int64(len(payload)), "https://example.com/payload", hex.EncodeToString(sum[:]), dest, nil); err != nil {
		t.Fatal(err)
	}
	if calls.Load() < 2 {
		t.Fatal("large download did not use multipart")
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("download differs: %v", err)
	}
}

func TestHashVerificationHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := verifyFileSHA256(ctx, "must-not-be-opened", strings.Repeat("0", 64)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled verification attempted file IO: %v", err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	source := &cancelHashReader{cancel: cancel}
	_, err := io.Copy(io.Discard, downloadContextReader{ctx: ctx, source: source})
	if !errors.Is(err, context.Canceled) || source.reads != 1 {
		t.Fatalf("hash reader continued after cancellation: reads=%d err=%v", source.reads, err)
	}
}

type cancelHashReader struct {
	cancel context.CancelFunc
	reads  int
}

func (r *cancelHashReader) Read(p []byte) (int, error) {
	r.reads++
	p[0] = 'x'
	r.cancel()
	return 1, nil
}

func TestSingleStreamCancellationBeforeRenamePreservesDestination(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dest := filepath.Join(t.TempDir(), "payload")
	if err := os.WriteFile(dest, []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	body := &cancelAtEOFReader{cancel: cancel}
	err := saveSingleStream(ctx, body, 1, "", dest, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("final read cancellation ignored: %v", err)
	}
	got, readErr := os.ReadFile(dest)
	if readErr != nil || string(got) != "original" {
		t.Fatalf("canceled download replaced destination: %q %v", got, readErr)
	}
}

type cancelAtEOFReader struct{ cancel context.CancelFunc }

func (r *cancelAtEOFReader) Read(p []byte) (int, error) {
	p[0] = 'x'
	r.cancel()
	return 1, io.EOF
}
