package plugin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type dailyUsage struct {
	Cost      *float64 `json:"totalCost,omitempty"`
	Credits   *float64 `json:"totalCredits,omitempty"`
	Requests  *int64   `json:"totalCount,omitempty"`
	TokensIn  *int64   `json:"totalTokensIn,omitempty"`
	TokensOut *int64   `json:"totalTokensOut,omitempty"`
}

// The summary is optional and gets a short deadline. Require the echoed
// start: older gateways may ignore the since query.
func fetchDailyUsage(ctx context.Context, client interface {
	Do(context.Context, pluginapi.HTTPRequest) (pluginapi.HTTPResponse, error)
}, cfg config, base, key, orgID string, now time.Time) *dailyUsage {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	query := url.Values{"since": {start.UTC().Format(time.RFC3339)}}
	if orgID != "" {
		query.Set("orgId", orgID)
	}
	endpoint := base + "/v1/usage/summary?" + query.Encode()
	timeout := 5 * time.Second
	if cfg.RequestTimeout > 0 && cfg.RequestTimeout < timeout {
		timeout = cfg.RequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := client.Do(ctx, pluginapi.HTTPRequest{
		Method: http.MethodGet, URL: endpoint, Headers: providerHeaders(cfg, key, false, endpoint),
	})
	if err != nil || resp.StatusCode != http.StatusOK {
		return nil
	}
	var summary struct {
		dailyUsage
		Start json.RawMessage `json:"periodStart"`
	}
	if json.Unmarshal(resp.Body, &summary) != nil || !matchesUsageStart(summary.Start, start) {
		return nil
	}
	if summary.Cost == nil && summary.Credits == nil && summary.Requests == nil && summary.TokensIn == nil && summary.TokensOut == nil {
		return nil
	}
	return &summary.dailyUsage
}

func matchesUsageStart(raw json.RawMessage, start time.Time) bool {
	var stamp string
	if json.Unmarshal(raw, &stamp) == nil {
		t, err := time.Parse(time.RFC3339Nano, stamp)
		return err == nil && t.Equal(start)
	}
	var ms int64
	return json.Unmarshal(raw, &ms) == nil && ms == start.UnixMilli()
}
