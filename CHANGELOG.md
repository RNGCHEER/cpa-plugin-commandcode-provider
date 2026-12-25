# Changelog

## 0.3.3

- Sync model capabilities with Pi v0.8.13 and DSH v0.21.6 (command-code@1.100.3), including Claude 5.6, Gemini Helium, SubQ Savant 1.5 and HY4.1 Flash. Refresh fallback Go plan metadata from DSH.
- Send CommandCode-Session-Id on streaming and non-streaming inference. Reuse the host session identity when available and keep the same ID across credential retries.

## 0.3.2 — 2026-12-11

- Sync Pi v0.8.9 and DSH v0.19.11 catalog capabilities, including GLM-5.4, Ergo 1.0, Step 5 and MiMo V2.6. Update the Go fallback from the December 9 catalog; live rows, plans and endpoint declarations remain authoritative.
- Distinguish same-name free variants in both CPA model registration and the quota-page model list without changing IDs.
- Show confirmed daily spend, tokens and requests on credential refresh via the official usage summary. Optional usage failures do not prevent the existing quota display or key import.

## 0.3.1 — 2026-11-29

- Sync model capabilities with patlux/pi-commandcode-provider v0.8.8 (7d71cc788b3feb2242786b9ae48adf96ea9719f8, command-code@1.93.5). Add image input and reasoning efforts for Gemini 4 Neon and Inkling 2 Mini, and drop stale overrides for Inkling 2 Small free.
- Explain model-specific Provider API plan refusals in both streaming and non-streaming responses. Public catalog entries do not guarantee access for a specific account.

## 0.3.0 — 2026-11-23

- Align inference with pi-commandcode-provider v0.8.7 (upstream commit 7a061352df4172b7bcb72405b518a473bfb8dca7). Requires Provider API entitlement; 403 upgrade_required no longer invokes the private CLI gateway.
- Route Claude models to Messages, prefer Responses when advertised, and use Chat Completions otherwise. Add validated per-model endpoint-overrides.
- Use CPA SDK request/response translators for tools, images and client protocols. Translate Chat Completions to standard Responses without Codex-specific request defaults.
- Import command-code@1.91.1 capability metadata; retain live catalog discovery and cap output budgets by context size.
- Fill missing Go plan metadata from the official 62-model Go page snapshot retrieved on 2026-11-23. Existing live plan metadata wins; snapshot IDs are never added to the advertised catalog.
- Add opt-in enable-zdr and CMD_ZDR / COMMANDCODE_ZDR environment support.
- Apply model-scoped GLM-5.3 and Mistral Large 4 Responses request repairs. Recover GLM-5.3 plaintext reasoning only when no canonical reasoning has already arrived.
- Validate stored credentials against whoami during auth.refresh; revoked keys fail with 401 invalid_token while temporary failures remain distinct.

Migration: existing auth files and key/plan management remain available. Legacy generate-url, cli-version and working-dir values no longer affect inference. Go plan model availability does not grant Provider API entitlement.

Validation: go test ./..., go vet ./..., and shared-library builds in GitHub Actions. Mocked protocol tests cover model routing, tools/images, split SSE chunks, response conversion, ZDR, Go metadata, and entitlement denials. Live inference requires an entitled account and was not exercised by this update.
