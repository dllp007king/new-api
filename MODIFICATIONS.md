# Modifications

This repository is a **modified version** of New API.

- Upstream project: <https://github.com/QuantumNous/new-api>
- Upstream version: `v1.0.0-rc.53` (commit `0143253591179419b6a1a374ee8e350018dd6c66`)
- Modifier: [dllp007king](https://github.com/dllp007king)
- Modification date: 2026-12-19
- License: GNU Affero General Public License v3.0 (AGPLv3). The upstream [`LICENSE`](./LICENSE), [`NOTICE`](./NOTICE), and [`THIRD-PARTY-LICENSES.md`](./THIRD-PARTY-LICENSES.md) are retained unchanged.
- Deployed build corresponding source: <https://github.com/dllp007king/new-api/tree/v1.0.0-rc.53-live.20261226-fix4>
- Required attribution: **Frontend design and development by New API contributors.**
- Original project link: <https://github.com/QuantumNous/new-api>

## Changes

Fork branch: `feat/dashboard-realtime-monitor`.

Added an admin **Dashboard → Realtime monitor** section and its in-memory collector:

- New files: `pkg/perf_metrics/live.go`, `web/src/features/dashboard/components/realtime/realtime-monitor.tsx`, `docs/realtime-monitoring.md`.
- Backend hooks: `relay/common/relay_info.go`, `relay/helper/stream_scanner.go`, `controller/relay.go`, `service/quota.go`, `service/text_quota.go`, `pkg/perf_metrics/{metrics,types}.go`, `controller/perf_metrics.go`, `router/api-router.go`, `middleware/access_token_routes.go`, `middleware/rate-limit.go`.
- Frontend: `web/src/features/dashboard/{index.tsx,section-registry.tsx}`, `web/src/features/performance-metrics/{api,types}.ts`, `web/src/i18n/locales/*.json`.
- Documentation: `README.md`, `README.zh_CN.md`, `docs/realtime-monitoring.md`.

No database schema changes and no per-chunk log writes. Metrics are held in a bounded in-memory ring buffer.

Modification notices are also recorded in the source headers of new files, in the README fork-addition section, and in the git commit history.

### 2026-12-19 fix1 — preprocessing speed accuracy

- TTFT and output-token counting start on the first content-bearing SSE frame; empty OpenAI role-only opening frames and usage-only closing frames are ignored instead of taken as the first token/throughput.
- Preprocessing speed is `(prompt_tokens − cached_tokens) ÷ TTFT` with no exponential weighting. The prefill chart uses the same 1 s rolling window (250 ms buckets) as the output chart, spreading each finished prefill's tokens/TTFT slices over its `[request start, first content token]` interval so preprocessing plateaus alternate with output peaks. Headline/card values use the unweighted token-weighted rate of prefills completed in the last 60 s (same recent fallback window as output). Active-request `prompt_tokens ÷ elapsed` estimation was removed.
- Added `pkg/perf_metrics/live_test.go` covering frame classification, role-frame TTFT skipping, uncached token subtraction and the 30 s cache window.
- Dashboard live polling halved from 250 ms to 500 ms (2 Hz) to keep the live endpoint far below its 120 requests / 15 s bucket and stop the 429s seen when 250 ms polling overlapped other traffic. Series resolution stays 250 ms buckets, 1 s rolling window.

### 2026-12-26 fix4 — format-aware first token, spike-free decode rate, prefill accounting

- First token is judged by SSE frame type: Anthropic counts only non-empty `content_block_delta` (`text_delta`/`thinking_delta`/`input_json_delta`); `ping`, `message_start`, `content_block_start` and empty deltas no longer fake a first token (previously any frame without `choices` counted). This fixes inflated prefill speeds and missing prefill values on Anthropic-format and MiniMax (Anthropic-semantics) backends.
- Live decode rate now uses a 1 s rolling window instead of `chunks / max(elapsed, 0.2s)`; end-of-request token reconciliation is spread over the request interval instead of dumped into a single bucket, eliminating spurious 600+ tok/s spikes.
- Prefill is recorded provisionally at first token and corrected with real usage at finish; cache-only requests (effective tokens <= 0) keep a sample instead of dropping. Headline `prefill_tps` uses the same 1 s window as the series, falling back to the 60 s completed aggregate.
- Frontend: no-sample values render as `—` instead of `0`; table primary values use 60 s completed aggregates (live rate as secondary annotation only); window labels added to all columns; rows sorted alphabetically instead of reshuffling by activity.
- Dockerfile: Debian apt source switched to the Tsinghua mirror for faster builds.
- Verified with `go test ./pkg/perf_metrics` and live gateway traffic across 13 models (TTFT/decode/prefill within tolerance of client-measured truth).
