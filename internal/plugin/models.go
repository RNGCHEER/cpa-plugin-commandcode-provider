package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// registrationResult is the plugin.register / plugin.reconfigure payload.
type registrationResult struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginapi.Metadata `json:"metadata"`
	Capabilities  capabilities       `json:"capabilities"`
}

// capabilities declares only what this plugin implements.
type capabilities struct {
	ModelProvider         bool                         `json:"model_provider"`
	AuthProvider          bool                         `json:"auth_provider"`
	Executor              bool                         `json:"executor"`
	ExecutorModelScope    pluginapi.ExecutorModelScope `json:"executor_model_scope"`
	ExecutorInputFormats  []string                     `json:"executor_input_formats"`
	ExecutorOutputFormats []string                     `json:"executor_output_formats"`
	ManagementAPI         bool                         `json:"management_api"`
}

// registrationEnvelope renders the register/reconfigure answer. Every format
// the host may hand us is translated to the one upstream transport this port
// speaks (OpenAI chat-completions), so the executor declares all three on
// both edges.
func registrationEnvelope() ([]byte, error) {
	formats := []string{"openai", "claude", "openai-response"}
	result := registrationResult{
		SchemaVersion: 6,
		Metadata: pluginapi.Metadata{
			Name:             PluginName,
			Version:          PluginVersion,
			Author:           "RNGCHEER",
			GitHubRepository: GitHubRepository,
			ConfigFields: []pluginapi.ConfigField{
				{Name: "enabled", Type: pluginapi.ConfigFieldTypeBoolean, Description: "Enable this plugin (host also honors plugins.configs." + PluginName + ".enabled)."},
				{Name: "base-url", Type: pluginapi.ConfigFieldTypeString, Default: DefaultBaseURL, Description: "CommandCode provider base URL (https://api.commandcode.ai/provider/v1)."},
				{Name: "enable-zdr", Type: pluginapi.ConfigFieldTypeBoolean, Default: false, Description: "Opt in to zero data retention (x-cmd-zdr: 1). CMD_ZDR=1 and COMMANDCODE_ZDR=1 override this setting."},
				{Name: "endpoint-overrides", Type: pluginapi.ConfigFieldTypeObject, Description: "Per-model auto, responses or chat-completions routing. Claude models always use Messages."},
				{Name: "catalog-url", Type: pluginapi.ConfigFieldTypeString, Description: "Model catalog URL override (default {base-url}/models)."},
				{Name: "api-keys", Type: pluginapi.ConfigFieldTypeArray, Description: "Ordered CommandCode API key pool; supports ${ENV_VAR}. The selected auth record is tried first, then this pool."},
				{Name: "plan-filter", Type: pluginapi.ConfigFieldTypeEnum, EnumValues: []string{"", "go", "goat", "pro", "provider", "max"}, Description: "Hide models whose minimum plan is above this tier (empty keeps all)."},
				{Name: "visible-models", Type: pluginapi.ConfigFieldTypeArray, Description: "Allowlist of catalog model ids to publish (empty keeps all)."},
				{Name: "exclude-hidden", Type: pluginapi.ConfigFieldTypeBoolean, Default: true, Description: "Drop the catalog's hidden model rows."},
				{Name: "request-timeout", Type: pluginapi.ConfigFieldTypeString, Default: "5m", Description: "Per-attempt upstream request timeout."},
				{Name: "allow-http", Type: pluginapi.ConfigFieldTypeBoolean, Default: false, Description: "Permit http:// base URLs (local testing only)."},
				{Name: "model-prefix", Type: pluginapi.ConfigFieldTypeObject, Description: "Client-visible model id prefix (enabled/value; default commandcode)."},
			},
		},
		Capabilities: capabilities{
			ModelProvider:         true,
			AuthProvider:          true,
			Executor:              true,
			ExecutorModelScope:    pluginapi.ExecutorModelScopeBoth,
			ExecutorInputFormats:  formats,
			ExecutorOutputFormats: formats,
			ManagementAPI:         true,
		},
	}
	return okEnvelope(result)
}

// handleModels serves model.static and model.for_auth. Both return the same
// filtered catalog: the plugin owns one upstream, so per-credential discovery
// adds nothing beyond what the static list already carries.
func (m *Manager) handleModels(_ []byte) ([]byte, error) {
	cfg, client := m.snapshot()
	rows := m.catalog.snapshot()
	if len(rows) == 0 {
		// First call (or restart): fetch once so /v1/models is warm; on
		// failure an empty list is a valid "not ready yet" answer and the
		// background loop will retry.
		fetched, err := m.catalog.fetchCatalog(context.Background(), cfg, client)
		if err != nil {
			m.bridge.Log("warn", "commandcode: model catalog unavailable", map[string]any{"reason": err.Error()})
		}
		rows = fetched
	}
	visible := cfg.visible(rows)
	names := catalogDisplayNames(rows)
	models := make([]pluginapi.ModelInfo, 0, len(visible))
	for _, row := range visible {
		info := pluginapi.ModelInfo{
			ID:                         cfg.clientModelID(row.ID),
			Object:                     "model",
			OwnedBy:                    ProviderID,
			DisplayName:                names[row.ID],
			ContextLength:              row.ContextLength,
			SupportedGenerationMethods: []string{"chat", "completions", "generate"},
			UserDefined:                false,
		}
		if row.MaxOutputTokens > 0 {
			info.MaxCompletionTokens = row.MaxOutputTokens
		}
		if len(row.ReasoningEfforts) > 0 {
			info.Thinking = &pluginapi.ThinkingSupport{Levels: append([]string(nil), row.ReasoningEfforts...)}
		} else if upstreamCapabilities.Reasoning[row.ID] {
			info.Thinking = &pluginapi.ThinkingSupport{}
		}
		if supportsImage(row) {
			info.SupportedInputModalities = append([]string(nil), row.InputModalities...)
		}
		models = append(models, info)
	}
	return okEnvelope(pluginapi.ModelResponse{Provider: ProviderID, Models: models})
}

// displayName prefers the catalog's display label, then the row name, then
// the raw id.
func displayName(row catalogModel) string {
	if label := strings.TrimSpace(row.Display.Label); label != "" {
		return label
	}
	if name := strings.TrimSpace(row.Name); name != "" {
		return name
	}
	return row.ID
}

// Compare the full catalog so hiding a paid twin does not rename the free row.
func catalogDisplayNames(rows []catalogModel) map[string]string {
	names := make(map[string]string, len(rows))
	for _, row := range rows {
		names[row.ID] = displayName(row)
	}
	for _, row := range rows {
		paidID, free := strings.CutSuffix(row.ID, ":free")
		if free && names[paidID] == displayName(row) {
			names[row.ID] += " (Free)"
		}
	}
	return names
}

// supportsImage reports whether the catalog row advertises image input.
func supportsImage(row catalogModel) bool {
	for _, modality := range row.InputModalities {
		if modality == "image" {
			return true
		}
	}
	return false
}

// ---- management (quota page) -------------------------------------------------

// managementRegistration declares the plugin's own routes and resource page.
func managementRegistration() ([]byte, error) {
	return okEnvelope(struct {
		Routes    []pluginapi.ManagementRoute `json:"routes"`
		Resources []pluginapi.ResourceRoute   `json:"resources"`
	}{
		Routes: []pluginapi.ManagementRoute{
			{Method: http.MethodPost, Path: "/plugins/" + PluginName + "/quota-usage"},
			{Method: http.MethodPost, Path: "/plugins/" + PluginName + "/inspect-key"},
			{Method: http.MethodPost, Path: "/plugins/" + PluginName + "/catalog"},
			{Method: http.MethodPost, Path: "/plugins/" + PluginName + "/import-key"},
		},
		Resources: []pluginapi.ResourceRoute{
			{Path: "/quota", Menu: "CommandCode 密钥与套餐", Description: "Import CommandCode keys, pick the plan tier and choose the models it can use."},
		},
	})
}

// handleManagement serves the quota page (resource) and its data endpoint
// (management route). Data requests are forwarded to the host's auth list so
// every credential can be shown without the page knowing file paths.
func (m *Manager) handleManagement(req pluginapi.ManagementRequest) (pluginapi.ManagementResponse, error) {
	if req.Method == http.MethodGet && (strings.HasSuffix(req.Path, "/quota") || strings.HasSuffix(req.Path, "/quota/")) {
		return pluginapi.ManagementResponse{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": []string{"text/html; charset=utf-8"}},
			Body:       []byte(quotaPageHTML),
		}, nil
	}
	switch {
	case strings.HasSuffix(req.Path, "/quota-usage"):
		var body struct {
			AuthIndex string `json:"auth_index"`
		}
		if len(req.Body) > 0 {
			_ = json.Unmarshal(req.Body, &body)
		}
		return m.quotaUsage(context.Background(), strings.TrimSpace(body.AuthIndex))
	case strings.HasSuffix(req.Path, "/inspect-key"):
		var body struct {
			APIKey string `json:"api_key"`
			Label  string `json:"label"`
		}
		if len(req.Body) > 0 {
			_ = json.Unmarshal(req.Body, &body)
		}
		return m.inspectKey(context.Background(), strings.TrimSpace(body.APIKey))
	case strings.HasSuffix(req.Path, "/catalog"):
		return m.catalogView(context.Background())
	case strings.HasSuffix(req.Path, "/import-key"):
		var body struct {
			APIKey string `json:"api_key"`
			Label  string `json:"label"`
		}
		if len(req.Body) > 0 {
			_ = json.Unmarshal(req.Body, &body)
		}
		return m.importKey(context.Background(), strings.TrimSpace(body.APIKey), strings.TrimSpace(body.Label))
	}
	return pluginapi.ManagementResponse{StatusCode: http.StatusNotFound, Body: []byte("{\"error\":\"not found\"}")}, nil
}

// quotaUsage renders one credential's account snapshot (or the list of all
// credentials when no index is given). Credentials come from TWO sources so
// the page never shows "no credentials" when only api-keys are configured:
// the plugin's own api-keys pool (config) and the host's auth records
// (auths/ files). Both are enumerated; each card's id addresses either a
// config key (key_id, a non-secret sha256 digest) or an auth record
// (auth_index). Account state is read through the host HTTP client, so keys
// never appear in the page's own transport.
func (m *Manager) quotaUsage(ctx context.Context, target string) (pluginapi.ManagementResponse, error) {
	cfg, client := m.snapshot()
	entries, err := m.hostAuthList(ctx)
	if err != nil {
		entries = nil // host auth list unavailable: still serve config keys
	}
	if target == "" {
		return managementJSON(http.StatusOK, map[string]any{"cards": m.quotaCards(cfg, entries)}), nil
	}
	// Resolve the target: a config key digest first, then an auth record.
	if key := quotaKeyByHash(cfg, target); key != "" {
		usage, label, email, errUsage := fetchQuota(ctx, client, cfg, key, true)
		if errUsage != nil {
			return managementJSON(http.StatusOK, map[string]any{"key_id": target, "label": "CommandCode credential " + target[:12], "error": errUsage.Error()}), nil
		}
		_ = label
		return managementJSON(http.StatusOK, map[string]any{"key_id": target, "label": label, "email": email, "usage": usage}), nil
	}
	entry, ok := findAuthEntry(entries, target)
	if !ok {
		return managementJSON(http.StatusNotFound, map[string]any{"error": "unknown credential"}), nil
	}
	key, err := m.hostAuthKey(ctx, target)
	if err != nil || key == "" {
		return managementJSON(http.StatusOK, map[string]any{"auth_index": target, "error": "credential key unavailable"}), nil
	}
	usage, label, email, errUsage := fetchQuota(ctx, client, cfg, key, true)
	if errUsage != nil {
		return managementJSON(http.StatusOK, map[string]any{"auth_index": target, "label": entry.Label, "error": errUsage.Error()}), nil
	}
	_ = label
	return managementJSON(http.StatusOK, map[string]any{
		"auth_index": target,
		"label":      firstNonEmpty(entry.Label, entry.Name),
		"email":      firstNonEmpty(email, entry.Email),
		"usage":      usage,
	}), nil
}

// quotaCards merges the two credential sources into the page's card list.
// Config keys are listed first (keyed by digest) because that is the
// documented primary setup; auth records follow (keyed by auth_index). A key
// that also has an auth record is deduped by its digest.
func (m *Manager) quotaCards(cfg config, entries []pluginapi.HostAuthFileEntry) []map[string]any {
	seen := map[string]bool{}
	cards := make([]map[string]any, 0, len(cfg.APIKeys)+len(entries))
	for _, key := range cfg.APIKeys {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		hash := authKeyHash(key)
		cards = append(cards, map[string]any{
			"key_id": hash,
			"label":  "CommandCode credential " + hash[:12],
		})
	}
	for _, entry := range entries {
		if entry.Provider != "" && entry.Provider != ProviderID {
			continue
		}
		cards = append(cards, map[string]any{
			"auth_index": entry.AuthIndex,
			"name":       entry.Name,
			"label":      entry.Label,
			"email":      entry.Email,
		})
	}
	return cards
}

// quotaKeyByHash resolves a key digest (target) back to its configured api-key.
func quotaKeyByHash(cfg config, target string) string {
	target = strings.ToLower(strings.TrimSpace(target))
	for _, key := range cfg.APIKeys {
		if authKeyHash(strings.TrimSpace(key)) == target {
			return strings.TrimSpace(key)
		}
	}
	return ""
}

func findAuthEntry(entries []pluginapi.HostAuthFileEntry, index string) (pluginapi.HostAuthFileEntry, bool) {
	for _, entry := range entries {
		if entry.AuthIndex == index || entry.ID == index || entry.Name == index {
			return entry, true
		}
	}
	return pluginapi.HostAuthFileEntry{}, false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func managementJSON(status int, payload any) pluginapi.ManagementResponse {
	raw, err := json.Marshal(payload)
	if err != nil {
		raw = []byte("{\"error\":\"encode failed\"}")
		status = http.StatusInternalServerError
	}
	return pluginapi.ManagementResponse{
		StatusCode: status,
		Headers:    http.Header{"Content-Type": []string{"application/json"}},
		Body:       raw,
	}
}

// quotaWindow is one usage window as the page renders it.
type quotaWindow struct {
	Status   string  `json:"status"`
	Percent  int     `json:"percent"`
	Used     float64 `json:"used"`
	Cap      float64 `json:"cap"`
	ResetsAt string  `json:"resets_at"`
}

// quotaUsagePayload is the per-credential snapshot the page polls.
type quotaUsagePayload struct {
	Plan             string       `json:"plan"`
	PlanID           string       `json:"plan_id,omitempty"`
	PlanCredits      float64      `json:"plan_credits"`
	CreditsLeft      float64      `json:"credits_left"`
	PurchasedCredits float64      `json:"purchased_credits"`
	Month            *quotaWindow `json:"month"`
	FiveHour         quotaWindow  `json:"five_hour"`
	Weekly           quotaWindow  `json:"weekly"`
	RefreshedAt      string       `json:"refreshed_at"`
	Today            *dailyUsage  `json:"today,omitempty"`
}

// ---- account API shapes (probed live against api.commandcode.ai) -----------

type accountCredits struct {
	Credits struct {
		MonthlyCredits   float64 `json:"monthlyCredits"`
		PurchasedCredits float64 `json:"purchasedCredits"`
		FreeCredits      float64 `json:"freeCredits"`
	} `json:"credits"`
	WindowLimits struct {
		Limited  bool          `json:"limited"`
		FiveHour accountWindow `json:"fiveHour"`
		Weekly   accountWindow `json:"weekly"`
	} `json:"windowLimits"`
}

type accountWindow struct {
	Used     float64 `json:"used"`
	Cap      float64 `json:"cap"`
	Exceeded bool    `json:"exceeded"`
	ResetAt  int64   `json:"resetAt"`
}

type accountSubscription struct {
	Success bool `json:"success"`
	Data    struct {
		PlanID           string `json:"planId"`
		Status           string `json:"status"`
		CurrentPeriodEnd string `json:"currentPeriodEnd"`
	} `json:"data"`
}

type accountWhoami struct {
	Success bool `json:"success"`
	User    struct {
		Email string `json:"email"`
	} `json:"user"`
	Org *struct {
		ID    string `json:"id"`
		Login string `json:"login"`
	} `json:"org"`
}

// accountAPIBase derives <scheme>://<authority> from the provider base URL by
// trimming the /provider/v1 surface, so the account API (<authority>/alpha/*)
// needs no second config key.
func accountAPIBase(baseURL string) (string, error) {
	trimmed := strings.TrimSuffix(strings.TrimSuffix(baseURL, "/"), "/provider/v1")
	trimmed = strings.TrimSuffix(trimmed, "/provider")
	if !strings.HasPrefix(trimmed, "https://") && !strings.HasPrefix(trimmed, "http://") {
		return "", fmt.Errorf("base-url is not an absolute URL")
	}
	return trimmed, nil
}

// fetchQuota reads one key's plan, credits and windows from the account API.
// Plan identity comes from /alpha/billing/subscriptions, credits and windows
// from /alpha/billing/credits, and the mailbox from /alpha/whoami.
func fetchQuota(ctx context.Context, client HostHTTPDoer, cfg config, key string, includeToday bool) (quotaUsagePayload, string, string, error) {
	if client == nil {
		return quotaUsagePayload{}, "", "", fmt.Errorf("host HTTP client unavailable")
	}
	base, err := accountAPIBase(cfg.BaseURL)
	if err != nil {
		return quotaUsagePayload{}, "", "", err
	}
	timeout := cfg.RequestTimeout
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	get := func(path string) ([]byte, error) {
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		headers := providerHeaders(cfg, key, false, base+path)
		resp, errDo := client.Do(reqCtx, pluginapi.HTTPRequest{
			Method:  http.MethodGet,
			URL:     base + path,
			Headers: headers,
		})
		if errDo != nil {
			return nil, fmt.Errorf("account request failed")
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("account request rejected (%d)", resp.StatusCode)
		}
		return resp.Body, nil
	}

	rawCredits, err := get("/alpha/billing/credits")
	if err != nil {
		return quotaUsagePayload{}, "", "", err
	}
	var credits accountCredits
	if err := json.Unmarshal(rawCredits, &credits); err != nil {
		return quotaUsagePayload{}, "", "", fmt.Errorf("account credits response invalid: %w", err)
	}
	usage := quotaUsagePayload{
		CreditsLeft:      credits.Credits.MonthlyCredits,
		PurchasedCredits: credits.Credits.PurchasedCredits,
		FiveHour:         windowFromAccount(credits.WindowLimits.FiveHour, credits.WindowLimits.Limited),
		Weekly:           windowFromAccount(credits.WindowLimits.Weekly, credits.WindowLimits.Limited),
		RefreshedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	label, email, orgID := "", "", ""
	if raw, errSub := get("/alpha/billing/subscriptions"); errSub == nil {
		var sub accountSubscription
		if json.Unmarshal(raw, &sub) == nil && sub.Success {
			usage.PlanID = strings.TrimSpace(sub.Data.PlanID)
			if name, allowance := planInfo(sub.Data.PlanID); name != "" {
				usage.Plan = name
				usage.PlanCredits = allowance
			} else if usage.PlanID != "" {
				usage.Plan = usage.PlanID
			}
		}
	}
	usage.Month = monthWindow(usage.PlanCredits, usage.CreditsLeft, usage.PurchasedCredits)
	if raw, errWho := get("/alpha/whoami?limits=1"); errWho == nil {
		var who accountWhoami
		if json.Unmarshal(raw, &who) == nil {
			email = strings.TrimSpace(who.User.Email)
			label = email
			if who.Org != nil {
				orgID = strings.TrimSpace(who.Org.ID)
				if login := strings.TrimSpace(who.Org.Login); login != "" {
					label = login + " (" + email + ")"
				}
			}
		}
	}
	if includeToday {
		usage.Today = fetchDailyUsage(ctx, client, cfg, base, key, orgID, time.Now())
	}
	return usage, label, email, nil
}

func windowFromAccount(w accountWindow, limited bool) quotaWindow {
	out := quotaWindow{Used: w.Used, Cap: w.Cap, Status: "ok"}
	switch {
	case w.Exceeded:
		out.Status = "exceeded"
	case !limited:
		out.Status = "unlimited"
	}
	if w.Cap > 0 {
		percent := int(w.Used / w.Cap * 100)
		if percent < 0 {
			percent = 0
		}
		if percent > 100 {
			percent = 100
		}
		out.Percent = percent
	}
	if w.ResetAt > 0 {
		out.ResetsAt = time.UnixMilli(w.ResetAt).UTC().Format(time.RFC3339)
	}
	return out
}

// monthWindow renders the plan's monthly credits as a window. The account API
// reports only the REMAINING monthly credits, so the pool is derived the way
// the vendor CLI's own bar does: pool = allowance + purchased. An unknown plan
// has no allowance, so no window is shown (a bar without a denominator would
// be a lie).
func monthWindow(planCredits, creditsLeft, purchased float64) *quotaWindow {
	if planCredits <= 0 {
		return nil
	}
	remaining := creditsLeft + purchased
	pool := planCredits + purchased
	if pool <= remaining {
		pool = remaining
	}
	if pool <= 0 {
		return nil
	}
	used := pool - remaining
	if used < 0 {
		used = 0
	}
	out := &quotaWindow{Used: used, Cap: pool, Status: "ok"}
	if remaining <= 0 {
		out.Status = "exceeded"
	}
	percent := int(used / pool * 100)
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	out.Percent = percent
	return out
}

// ---- key import / plan-aware model picker -----------------------------------

// inspectKey validates one pasted API key against the account API and reports
// the subscription tier plus the catalog models that tier can use. It persists
// nothing: the page decides what to write into the plugin config, so a typo or
// a dead key never touches config.yaml.
func (m *Manager) inspectKey(ctx context.Context, apiKey string) (pluginapi.ManagementResponse, error) {
	if apiKey == "" {
		return managementJSON(http.StatusOK, map[string]any{"ok": false, "error": "api_key is required"}), nil
	}
	cfg, client := m.snapshot()
	usage, label, email, errUsage := fetchQuota(ctx, client, cfg, apiKey, false)
	if errUsage != nil {
		return managementJSON(http.StatusOK, map[string]any{
			"ok":     false,
			"masked": maskAPIKey(apiKey),
			"error":  errUsage.Error(),
		}), nil
	}
	rows := m.catalog.snapshot()
	if len(rows) == 0 {
		if fetched, errFetch := m.catalog.fetchCatalog(ctx, cfg, client); errFetch == nil {
			rows = fetched
		}
	}
	// The plan id carries the tier ("individual-go-v1"); the display label is
	// the fallback for a subscription this build has never seen.
	weight := planWeight(usage.PlanID)
	if weight < 0 {
		weight = planWeightByLabel(usage.Plan)
	}
	return managementJSON(http.StatusOK, map[string]any{
		"ok":             true,
		"masked":         maskAPIKey(apiKey),
		"label":          label,
		"email":          email,
		"plan_id":        usage.PlanID,
		"plan_label":     usage.Plan,
		"plan_credits":   usage.PlanCredits,
		"plan_weight":    weight,
		"plan_alias":     planAliasForWeight(weight),
		"credits_left":   usage.CreditsLeft,
		"purchased":      usage.PurchasedCredits,
		"five_hour":      usage.FiveHour,
		"weekly":         usage.Weekly,
		"allowed_models": allowedModelIDs(cfg, rows, weight),
	}), nil
}

// catalogView hands the page the model catalog with each row's minimum plan, so
// the plan picker and the model checkboxes describe the same tiers the
// registered model list is filtered by.
func (m *Manager) catalogView(ctx context.Context) (pluginapi.ManagementResponse, error) {
	cfg, client := m.snapshot()
	rows := m.catalog.snapshot()
	if len(rows) == 0 {
		if fetched, errFetch := m.catalog.fetchCatalog(ctx, cfg, client); errFetch == nil {
			rows = fetched
		}
	}
	names := catalogDisplayNames(rows)
	models := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		models = append(models, map[string]any{
			"id":           row.ID,
			"label":        names[row.ID],
			"group":        row.Display.Group,
			"description":  row.Display.Description,
			"minimum_plan": row.MinimumPlan,
			"plan_label":   planDisplayName(row.MinimumPlan),
			"plan_weight":  planWeight(row.MinimumPlan),
			"hidden":       row.Hidden,
			"context":      row.ContextLength,
			"max_output":   row.MaxOutputTokens,
			"reasoning":    row.ReasoningEfforts,
			"modalities":   row.InputModalities,
		})
	}
	keys := make([]map[string]any, 0, len(cfg.APIKeys))
	for _, key := range cfg.APIKeys {
		keys = append(keys, map[string]any{"key_id": authKeyHash(key), "masked": maskAPIKey(key)})
	}
	excludeHidden := cfg.ExcludeHidden != nil && *cfg.ExcludeHidden
	prefix := ""
	if cfg.ModelPrefix.Enabled == nil || *cfg.ModelPrefix.Enabled {
		prefix = cfg.ModelPrefix.Value
	}
	return managementJSON(http.StatusOK, map[string]any{
		"models": models,
		"current": map[string]any{
			"plan_filter":    cfg.PlanFilter,
			"plan_alias":     planAliasForID(cfg.PlanFilter),
			"plan_weight":    planWeight(cfg.PlanFilter),
			"visible_models": cfg.VisibleModels,
			"exclude_hidden": excludeHidden,
			"prefix":         prefix,
			"keys":           keys,
		},
	}), nil
}

// allowedModelIDs reuses the registered-model filter for one subscription tier:
// a plan of the given weight sees exactly the models the plugin would publish
// with plan-filter set to that tier.
func allowedModelIDs(cfg config, rows []catalogModel, weight int) []string {
	probe := cfg
	probe.PlanFilter = planFilterAlias(planAliasForWeight(weight))
	probe.VisibleModels = nil
	visible := probe.visible(rows)
	ids := make([]string, 0, len(visible))
	for _, row := range visible {
		ids = append(ids, row.ID)
	}
	return ids
}

// importKey validates one pasted key and persists it as a host auth record
// (auths/<name>.json). CPA only routes a provider request when a credential
// record exists for it, so a key that lives in the plugin config pool alone is
// visible on the quota page but never selected by the scheduler; writing the
// record is what actually makes the key usable.
func (m *Manager) importKey(ctx context.Context, apiKey, label string) (pluginapi.ManagementResponse, error) {
	if apiKey == "" {
		return managementJSON(http.StatusOK, map[string]any{"ok": false, "error": "api_key is required"}), nil
	}
	cfg, client := m.snapshot()
	usage, accountLabel, email, errUsage := fetchQuota(ctx, client, cfg, apiKey, false)
	if errUsage != nil {
		return managementJSON(http.StatusOK, map[string]any{
			"ok":     false,
			"masked": maskAPIKey(apiKey),
			"error":  errUsage.Error(),
		}), nil
	}
	hash := authKeyHash(apiKey)
	name := "commandcode-key-" + hash + ".json"
	if label == "" {
		label = firstNonEmpty(accountLabel, email, "CommandCode credential "+hash[:12])
	}
	storage, errStorage := json.Marshal(authStorage{Type: ProviderID, APIKey: apiKey, Label: label})
	if errStorage != nil {
		return managementJSON(http.StatusInternalServerError, map[string]any{"ok": false, "error": "encode auth storage failed"}), nil
	}
	saved := map[string]any{}
	if result, errSave := m.bridge.do("host.auth.save", map[string]any{"name": name, "json": json.RawMessage(storage)}); errSave != nil {
		return managementJSON(http.StatusOK, map[string]any{
			"ok":     false,
			"masked": maskAPIKey(apiKey),
			"error":  "写入认证文件失败: " + errSave.Error(),
		}), nil
	} else if len(result) > 0 {
		_ = json.Unmarshal(result, &saved)
	}
	rows := m.catalog.snapshot()
	if len(rows) == 0 {
		if fetched, errFetch := m.catalog.fetchCatalog(ctx, cfg, client); errFetch == nil {
			rows = fetched
		}
	}
	weight := planWeight(usage.PlanID)
	if weight < 0 {
		weight = planWeightByLabel(usage.Plan)
	}
	return managementJSON(http.StatusOK, map[string]any{
		"ok":             true,
		"name":           name,
		"auth_index":     saved["auth_index"],
		"label":          label,
		"email":          email,
		"plan_id":        usage.PlanID,
		"plan_label":     usage.Plan,
		"plan_weight":    weight,
		"plan_alias":     planAliasForWeight(weight),
		"plan_credits":   usage.PlanCredits,
		"credits_left":   usage.CreditsLeft,
		"allowed_models": allowedModelIDs(cfg, rows, weight),
	}), nil
}
