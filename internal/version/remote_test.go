package version

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type updateRoundTripper func(*http.Request) (*http.Response, error)

func (roundTrip updateRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	return roundTrip(req)
}

func updateResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func updateManifestJSON(t *testing.T) string {
	t.Helper()
	current, err := ParseSemVer(Version)
	if err != nil {
		t.Fatal(err)
	}
	next := fmt.Sprintf("%d.%d.0", current.Major, current.Minor+1)
	body, err := json.Marshal(RemoteManifest{
		LatestVersion: next, PromptVersion: next, ForceVersion: Version,
		Changelog: []string{"验证升级提示与中文更新日志"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestCheckRemoteRawSuccessAvoidsAPI(t *testing.T) {
	body := updateManifestJSON(t)
	var calls int
	client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.String() != "https://raw.githubusercontent.com/owner/repo/main/version.json" {
			t.Fatalf("unexpected endpoint: %s", req.URL)
		}
		if req.Header.Get("Accept") != "application/json" || req.Header.Get("User-Agent") != "Yet-Another-GTNH-Patcher/"+Version {
			t.Fatalf("incorrect Raw headers: %v", req.Header)
		}
		return updateResponse(http.StatusOK, body), nil
	})}
	res, err := CheckRemote(context.Background(), client, "owner/repo", "")
	if err != nil || calls != 1 || res.Level != UpdatePrompt || res.Unpublished {
		t.Fatalf("Raw result: %+v err=%v calls=%d", res, err, calls)
	}
	if res.Manifest.ReleaseURL != "https://github.com/owner/repo/releases/latest" || len(res.Manifest.Changelog) != 1 {
		t.Fatalf("release URL fallback or changelog missing: %+v", res.Manifest)
	}
}

func TestCheckRemoteRawFailureFallsBackToAPI(t *testing.T) {
	for _, failure := range []string{"http", "transport", "invalid JSON"} {
		t.Run(failure, func(t *testing.T) {
			body := updateManifestJSON(t)
			var calls int
			client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					if req.URL.Host != "raw.githubusercontent.com" || req.URL.Path != "/owner/repo/dev/version.json" {
						t.Fatalf("unexpected Raw endpoint: %s", req.URL)
					}
					switch failure {
					case "transport":
						return nil, errors.New("simulated Raw failure")
					case "invalid JSON":
						return updateResponse(http.StatusOK, `{"latest_version":`), nil
					default:
						return updateResponse(http.StatusServiceUnavailable, "unavailable"), nil
					}
				}
				if req.URL.String() != "https://api.github.com/repos/owner/repo/contents/version.json?ref=dev" || req.Header.Get("Accept") != "application/vnd.github.raw+json" {
					t.Fatalf("incorrect API request: %s %v", req.URL, req.Header)
				}
				return updateResponse(http.StatusOK, body), nil
			})}
			res, err := CheckRemote(context.Background(), client, "owner/repo", "dev")
			if err != nil || calls != 2 || res.Level != UpdatePrompt || res.Unpublished {
				t.Fatalf("API fallback result: %+v err=%v calls=%d", res, err, calls)
			}
		})
	}
}

func TestCheckRemoteRejectsInvalidManifest(t *testing.T) {
	for name, body := range map[string]string{
		"JSON":   `{"latest_version":`,
		"policy": `{"latest_version":"0.2.0","prompt_version":"0.3.0","force_version":"0.1.0"}`,
	} {
		t.Run(name, func(t *testing.T) {
			client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
				return updateResponse(http.StatusOK, body), nil
			})}
			if res, err := CheckRemote(context.Background(), client, "owner/repo", "main"); err == nil || res.Unpublished {
				t.Fatalf("invalid manifest accepted: %+v err=%v", res, err)
			}
		})
	}
}

func TestInvalidRawCannotMaskValidCompatibilityCheck(t *testing.T) {
	raw := updateManifestJSON(t)
	var policy RemoteManifest
	if err := json.Unmarshal([]byte(raw), &policy); err != nil {
		t.Fatal(err)
	}
	policy.ForceVersion = policy.LatestVersion
	fallback, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"incomplete object", 200, "{}"},
		{"partial response", 206, raw},
		{"duplicate field", 200, `{"force_version":"0.0.1",` + raw[1:]},
		{"over limit", 200, raw + strings.Repeat(" ", 1<<20) + "!"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.URL.Host == "raw.githubusercontent.com" {
					return updateResponse(tc.status, tc.body), nil
				}
				return updateResponse(200, string(fallback)), nil
			})}
			res, err := CheckRemote(t.Context(), client, "owner/repo", "main")
			if err != nil || calls != 2 || res.Level != UpdateForce {
				t.Errorf("未正确检查备用响应: %+v %v 请求 %d", res, err, calls)
			}
		})
	}
}

func TestCheckRemoteUnpublished(t *testing.T) {
	for _, apiStatus := range []int{http.StatusNotFound, http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(fmt.Sprint(apiStatus), func(t *testing.T) {
			var calls int
			client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return updateResponse(http.StatusNotFound, "missing"), nil
				}
				return updateResponse(apiStatus, "missing or unavailable"), nil
			})}
			res, err := CheckRemote(context.Background(), client, "owner/repo", "main")
			if err != nil || calls != 2 || !res.Unpublished || res.Level != UpdateNone || res.CurrentVersion != Version {
				t.Fatalf("unpublished result: %+v err=%v calls=%d", res, err, calls)
			}
		})
	}
}

func TestCheckRemoteCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
		if err := req.Context().Err(); err != nil {
			return nil, err
		}
		t.Fatal("request context lost cancellation")
		return nil, errors.New("uncanceled request")
	})}
	if _, err := CheckRemote(ctx, client, "owner/repo", "main"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestCheckRemoteCancellationAfterRaw404IsNotUnpublished(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls int
	client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host == "raw.githubusercontent.com" {
			// Raw 确认缺少清单后取消任务，不能把后续取消误报成尚未发布。
			cancel()
			return updateResponse(http.StatusNotFound, "missing"), nil
		}
		return nil, req.Context().Err()
	})}
	res, err := CheckRemote(ctx, client, "owner/repo", "main")
	if !errors.Is(err, context.Canceled) || res.Unpublished {
		t.Fatalf("cancellation became unpublished: %+v err=%v calls=%d", res, err, calls)
	}
	if calls != 1 {
		t.Fatalf("canceled check must not start API fallback, calls=%d", calls)
	}
}

func TestCheckRemote404DoesNotHideOtherEndpointFailure(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		rawStatus, apiStatus int
		rawBody, apiBody     string
	}{
		{"raw missing API malformed", 404, 200, "missing", "{broken"},
		{"raw missing API failure", 404, 500, "missing", "unavailable"},
		{"raw failure API missing", 503, 404, "unavailable", "missing"},
		{"raw malformed API missing", 200, 404, "{broken", "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: updateRoundTripper(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "raw.githubusercontent.com" {
					return updateResponse(tc.rawStatus, tc.rawBody), nil
				}
				return updateResponse(tc.apiStatus, tc.apiBody), nil
			})}
			res, err := CheckRemote(context.Background(), client, "owner/repo", "main")
			if err == nil || res.Unpublished {
				t.Fatalf("endpoint failure reported as absent: result=%+v error=%v", res, err)
			}
		})
	}
}
