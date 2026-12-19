# Modifications

This repository is a **modified version** of New API.

- Upstream project: <https://github.com/QuantumNous/new-api>
- Upstream version: `v1.0.0-rc.53` (commit `0143253591179419b6a1a374ee8e350018dd6c66`)
- Modifier: [dllp007king](https://github.com/dllp007king)
- Modification date: 2026-12-19
- License: GNU Affero General Public License v3.0 (AGPLv3). The upstream [`LICENSE`](./LICENSE), [`NOTICE`](./NOTICE), and [`THIRD-PARTY-LICENSES.md`](./THIRD-PARTY-LICENSES.md) are retained unchanged.
- Deployed build corresponding source: <https://github.com/dllp007king/new-api/tree/v1.0.0-rc.53-live.20261219>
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
