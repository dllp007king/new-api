# Realtime throughput monitoring / 实时监控

> Fork addition on branch `feat/dashboard-realtime-monitor`, based on upstream `v1.0.0-rc.53`.

## What it does

`Dashboard → Realtime monitor` is an admin dashboard section that shows live serving speed for the whole gateway and for every enabled model, without writing extra database rows or per-chunk logs.

- **Live cards**: active requests/streams, live output speed, live preprocessing speed, average TTFT, cache hit rate, recent completed requests.
- **Output chart**: total and per-model output tokens/s. Series points are spaced 250 ms; each point is a 1-second rolling aggregate. The page polls every 500 ms (2 Hz) to keep the live endpoint well under its rate limit.
- **Prefill chart**: independent preprocessing curve using the same 1-second rolling window (250 ms step, 480 points) as the output chart. Each completed prefill's uncached prompt tokens and TTFT are spread across the buckets its `[request start, first content token]` interval covered, so the curve shows the preprocessing plateau while output is idle and vice versa. The headline/card value is the unweighted token-weighted `(prompt_tokens − cached_tokens) ÷ TTFT` of prefill events completed in the last 60 s (the same recent fallback window as completed output; no exponential weighting).
- **Model roster**: all models from `model.GetEnabledModels()` (not only models with current traffic). Each model gets a unique hue (5°–335° evenly spaced); curve visibility can be toggled per model and total, persisted in browser `localStorage` under `dashboard_realtime_series_toggles_v1`.
- **Model table**: columns for live/completed output speed, preprocessing speed, active streams, average TTFT, cache hit rate and output tokens in the last minute. Output cells use `live tok/s (completed tok/s)`; preprocessing cells show the unweighted 60 s recent rate directly; empty values show `0` / `0ms` / `0.0%` instead of `—`.

## Metric definitions

| Metric | Definition | Window |
| --- | --- | --- |
| Live output speed | Sum of per-request output token rates for streams still generating; `0` when idle | instantaneous snapshot |
| Completed output speed | Request-weighted `generated_tokens ÷ generation_time` of completed streams | last 60 s |
| Output series point | Tokens generated in rolling bucket ÷ window | 1 s rolling, 250 ms step, 480 points (120 s history) |
| Completed preprocessing | Unweighted token-weighted `(prompt_tokens − cached_tokens) ÷ TTFT` of finished prefills | last 60 s (same idle fallback as completed output) |
| Prefill series point | `Σtokens ÷ Σttft` slices spread over each prefill's `[request start, first content token]` interval | 1 s rolling, 250 ms step, 480 points (same window as output) |
| TTFT | Time from request start to the first content-bearing token (empty role-only / usage-only SSE frames are skipped) | last 60 s completed prefills |
| Cache hit rate | `cached_tokens ÷ prompt_tokens` | last 30 s settled requests |

Only streaming requests contribute to speed metrics; non-streaming requests still appear in settled/completed statistics where applicable. Buckets live in memory only (ring buffer): no new DB tables and no `logs` writes per chunk.

## API

`GET /api/data/perf-metrics/live` — requires admin session or an access token with scope `log:read` (`AdminAuth` + access-token route rule). The route uses a dedicated in-memory rate-limit bucket `LV` (120 requests / 15 s) so 4 Hz dashboard polling does not consume the global API limit (360 / 180 s).

The JSON envelope is `{ "success": true, "data": <snapshot> }`. Snapshot fields:

`timestamp`, `output_series_window_seconds`, `output_recent_window_seconds`, `prefill_window_seconds`, `cache_window_seconds`, `series_seconds`, `active_requests`, `active_streams`, `output_tps`, `prefill_tps`, `avg_ttft_ms`, `prefill_count`, `cache_hit_rate`, `cache_hit_tokens`, `cache_prompt_tokens`, `output_tokens`, `prompt_tokens`, `completed_requests`, `failed_requests`, `models`, `series`.

Each `models[]` entry: `model_name`, `active_requests`, `active_streams`, `output_tps`, `prefill_tps`, `live_output_tps`, `live_prefill_tps`, `completed_output_tps`, `completed_prefill_tps`, `avg_ttft_ms`, `cache_hit_rate`, `cache_hit_tokens`, `cache_prompt_tokens`, `output_tokens`, `prompt_tokens`, `completed_requests`, `failed_requests`, `output_series`.

Each `series[]` point: `{ "ts": <epoch ms>, "output_tps": number, "prefill_tps": number }`; `output_series` in each model is aligned with snapshot `series`.

## Implementation notes

- `pkg/perf_metrics/live.go` — in-memory ring buffer (250 ms buckets, 250 ms series step, 480 points) plus `QueryLive(models)`.
- Hooks: `controller/relay.go` (`LiveRequestStart`), `relay/helper/stream_scanner.go` (`LiveStreamChunk`), `service/quota.go` + `service/text_quota.go` (prompt / cached tokens), `pkg/perf_metrics/metrics.go` (`RecordRelayResult` → `LiveRequestFinish/Cancel`).
- Endpoint: `controller/perf_metrics.go` (`GetLivePerfMetrics`) + `router/api-router.go`; access-token rule in `middleware/access_token_routes.go`; dedicated rate limit in `middleware/rate-limit.go`.
- Frontend: `web/src/features/dashboard/components/realtime/realtime-monitor.tsx`, dashboard section registry, `performance-metrics/{api,types}.ts`, i18n locale entries.

## Build & verify

```bash
# backend unit test
GOWORK=off go test ./pkg/perf_metrics

# frontend
cd web && bun run typecheck && bun run build && cd ..

# build binary
GOWORK=off GOEXPERIMENT=greenteagc CGO_ENABLED=0 go build \
  -ldflags "-s -w -X 'github.com/QuantumNous/new-api/common.Version=$(cat VERSION)'" -o new-api .
```

After deploying, verify the live contract with an admin token / PAT (scope `log:read`):

```bash
curl -sS -H "Authorization: Bearer $ADMIN_TOKEN" \
  http://<gateway>/api/data/perf-metrics/live | python3 -m json.tool | head
```

Upstream upgrades: rebase this branch on the new tag and re-check `StreamScannerHandler`, `RelayInfo.Performance*`, `PromptTokensDetails.CachedTokens`, the dashboard section registry and the live route/access-token/rate-limit hooks.
