package plugin

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type usageTestClient func(pluginapi.HTTPRequest) pluginapi.HTTPResponse

func (f usageTestClient) Do(_ context.Context, req pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error) {
	return f(req), nil
}

func TestFetchDailyUsage(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	const since = "2026-12-10T16:00:00Z"
	start, _ := time.Parse(time.RFC3339, since)
	for _, tc := range []struct {
		name, stamp string
		status      int
		want        bool
	}{
		{"iso", fmt.Sprintf("%q", since), 200, true},
		{"milliseconds", fmt.Sprint(start.UnixMilli()), 200, true},
		{"wrong range", `"2026-12-01T00:00:00Z"`, 200, false},
		{"missing range", "null", 200, false},
		{"unavailable", "null", 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := usageTestClient(func(req pluginapi.HTTPRequest) pluginapi.HTTPResponse {
				u, err := url.Parse(req.URL)
				if err != nil || u.Path != "/v1/usage/summary" || u.Query().Get("since") != since || u.Query().Get("orgId") != "org+1" {
					t.Fatalf("unexpected request: %s", req.URL)
				}
				return pluginapi.HTTPResponse{StatusCode: tc.status, Body: []byte(fmt.Sprintf(`{"periodStart":%s,"totalCost":0,"totalTokensIn":42}`, tc.stamp))}
			})
			got := fetchDailyUsage(context.Background(), client, defaultConfig(), "https://example.test", "test-key", "org+1", now)
			if (got != nil) != tc.want {
				t.Fatalf("usage = %+v, want present: %v", got, tc.want)
			}
			if got != nil && (got.Cost == nil || *got.Cost != 0 || got.TokensIn == nil || *got.TokensIn != 42 || got.Requests != nil) {
				t.Fatalf("incorrect totals: %+v", got)
			}
		})
	}
}
