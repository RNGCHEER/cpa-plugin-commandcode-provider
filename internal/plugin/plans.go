package plugin

import "strings"

// Shared constants and plan-tier tables for the CommandCode provider port.
//
// The plan tier of every model and every subscription is read from the
// upstream catalog's `minimumPlan` field (GET {base}/models?view=client)
// and from `/alpha/billing/subscriptions` respectively, so no vendored
// snapshot is needed for routing. The tables below exist only for the quota
// page's display (plan label and monthly credit allowance) and are the same
// figures the official CommandCode CLI publishes.

const (
	// ProviderID is the single provider key served by this plugin. It must
	// match the auth record provider key so the host can select a credential.
	ProviderID = "commandcode"

	// PluginName is the plugin ID (dynamic-library file name) reported in
	// registration metadata.
	PluginName = "commandcode-provider"

	// GitHubRepository is reported in registration metadata; the plugin store
	// polls it for releases.
	GitHubRepository = "https://github.com/RNGCHEER/cpa-plugin-commandcode-provider"

	// DefaultBaseURL is the CommandCode OpenAI-compatible provider surface.
	DefaultBaseURL = "https://api.commandcode.ai/provider/v1"

	// DefaultCLIVersion is the x-command-code-version header sent to the CLI
	// gateway (/alpha/generate). It must track the published command-code npm
	// package, so it is configurable (plugins.configs.<id>.cli-version).
	DefaultCLIVersion = "1.100.3"
)

// PluginVersion is the release version reported in registration metadata. It is
// a variable rather than a constant so a release build can stamp it from the
// tag with
//
//	-ldflags "-X github.com/RNGCHEER/cpa-plugin-commandcode-provider/internal/plugin.PluginVersion=<version>"
//
// which keeps the reported metadata in step with the release asset names
// (commandcode-provider_<version>_<goos>_<goarch>.zip).
var PluginVersion = "0.3.3"

// planTier orders the plan tiers cheapest first: Go -> GOAT -> Pro -> Provider -> Max.
// A model whose minimum plan has a lower or equal weight is servable by a
// subscription whose tier weight is at least the model's weight.
var planTier = map[string]int{
	"individual-go":       0,
	"individual-go-v1":    0,
	"individual-goat":     1,
	"individual-pro":      2,
	"individual-pro-v1":   2,
	"individual-provider": 3,
	"individual-max":      4,
	"individual-ultra":    4,
	"teams-pro":           2,
}

// planLabel renders a subscription plan id for the quota page. Longest-prefix
// wins, so "individual-go-v1" resolves before "individual-go".
var planLabel = map[string]string{
	"individual-go":       "Go",
	"individual-go-v1":    "Go",
	"individual-goat":     "GOAT",
	"individual-pro":      "Pro",
	"individual-pro-v1":   "Pro",
	"individual-provider": "Provider",
	"individual-max":      "Max",
	"individual-ultra":    "Ultra",
	"teams-pro":           "Teams Pro",
}

// planAllowance is the plan's monthly credit allowance in USD (vendor table).
// An unknown plan simply shows the remaining credits without a denominator.
var planAllowance = map[string]float64{
	"individual-go":       10,
	"individual-go-v1":    10,
	"individual-goat":     70,
	"individual-pro":      30,
	"individual-pro-v1":   80,
	"individual-provider": 15,
	"individual-max":      150,
	"individual-ultra":    300,
	"teams-pro":           40,
}

// planWeight resolves a plan id to its tier weight using longest-prefix match.
// An unknown plan reports -1 so callers can treat it as "no tier known".
func planWeight(planID string) int {
	id := normalizePlanID(planID)
	if id == "" {
		return -1
	}
	if w, ok := planTier[id]; ok {
		return w
	}
	best, bestLen := -1, 0
	for key, weight := range planTier {
		if len(key) > bestLen && len(id) >= len(key) && id[:len(key)] == key && (len(id) == len(key) || id[len(key)] == '-') {
			best, bestLen = weight, len(key)
		}
	}
	return best
}

// planInfo resolves a plan id to its display name and monthly allowance.
func planInfo(planID string) (string, float64) {
	id := normalizePlanID(planID)
	if id == "" {
		return "", 0
	}
	if name, ok := planLabel[id]; ok {
		return name, planAllowance[id]
	}
	best, bestLen := "", 0
	for key := range planLabel {
		if len(key) > bestLen && len(id) >= len(key) && id[:len(key)] == key && (len(id) == len(key) || id[len(key)] == '-') {
			best, bestLen = key, len(key)
		}
	}
	if best == "" {
		return "", 0
	}
	return planLabel[best], planAllowance[best]
}

// normalizePlanID lower-cases a plan id and folds underscores to dashes, the
// same normalization the official CLI applies before its prefix lookups.
func normalizePlanID(planID string) string {
	out := make([]byte, 0, len(planID))
	for i := 0; i < len(planID); i++ {
		c := planID[i]
		switch {
		case c >= 'A' && c <= 'Z':
			out = append(out, c+('a'-'A'))
		case c == '_':
			out = append(out, '-')
		default:
			out = append(out, c)
		}
	}
	trimmed := string(out)
	for len(trimmed) > 0 && (trimmed[0] == ' ' || trimmed[0] == '\t') {
		trimmed = trimmed[1:]
	}
	for len(trimmed) > 0 && (trimmed[len(trimmed)-1] == ' ' || trimmed[len(trimmed)-1] == '\t') {
		trimmed = trimmed[:len(trimmed)-1]
	}
	return trimmed
}

// planAliasForWeight maps a tier weight back to the short picker alias used by
// the config surface (plan-filter) and the management page.
func planAliasForWeight(weight int) string {
	switch weight {
	case 0:
		return "go"
	case 1:
		return "goat"
	case 2:
		return "pro"
	case 3:
		return "provider"
	case 4:
		return "max"
	}
	return ""
}

// planAliasForID maps a full plan id (individual-go-v1, teams-pro, ...) to the
// short picker alias.
func planAliasForID(planID string) string {
	return planAliasForWeight(planWeight(planID))
}

// planDisplayName renders a plan id for the model picker; unknown or missing
// plan metadata renders as an empty label.
func planDisplayName(planID string) string {
	name, _ := planInfo(planID)
	return name
}

// planWeightByLabel resolves a display label ("Go", "GOAT", "Pro", ...) back to
// its tier weight. It is the fallback used when the account API reports a plan
// id this build does not know.
func planWeightByLabel(label string) int {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "go":
		return 0
	case "goat":
		return 1
	case "pro", "teams pro":
		return 2
	case "provider":
		return 3
	case "max", "ultra":
		return 4
	}
	return -1
}

// maskAPIKey renders a credential as a prefix/suffix hint so the management
// page can show which key is configured without ever carrying the secret.
func maskAPIKey(key string) string {
	key = strings.TrimSpace(key)
	switch {
	case key == "":
		return ""
	case len(key) <= 10:
		return key[:1] + "***"
	case len(key) <= 18:
		return key[:4] + "***" + key[len(key)-2:]
	default:
		return key[:7] + "***" + key[len(key)-4:]
	}
}
