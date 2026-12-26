/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
export type PerformanceSummary = {
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
}

export type PerformanceSeriesPoint = {
  ts: number
  avg_ttft_ms: number
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
}

export type PerformanceGroup = {
  group: string
  avg_ttft_ms: number
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
  series: PerformanceSeriesPoint[]
}

export type PerformanceMetricsData = {
  success: boolean
  message?: string
  data: {
    summary?: PerformanceSummary | null
    series?: PerformanceSeriesPoint[]
    window_start?: number
    window_end?: number
    model_name: string
    series_schema?: string
    groups: PerformanceGroup[]
  }
}

export type SuccessRatePoint = { ts: number; success_rate: number }

export type PerfModelSummary = {
  model_name: string
  avg_latency_ms: number
  success_rate: number
  avg_tps: number
  recent_success_series?: SuccessRatePoint[]
  request_count?: number
}

export type PerfSummaryAllData = {
  success: boolean
  message?: string
  data: {
    summary?: PerformanceSummary | null
    window_start?: number
    window_end?: number
    models: PerfModelSummary[]
    recent_success_series?: Record<string, SuccessRatePoint[]>
  }
}

export type PerfLiveSeriesPoint = {
  ts: number
  output_tps: number
  prefill_tps: number
}

export type PerfLiveModelStat = {
  model_name: string
  active_requests: number
  active_streams: number
  // output_tps / prefill_tps: live rate, falling back to the completed
  // aggregate when idle. completed_*_tps are the 60s completed aggregates
  // used as the model-table main values; live_*_tps are instantaneous.
  // completed_requests / failed_requests are 60s-window counts;
  // cache_hit_rate is over the last 30s; output_tokens is the last 1 minute.
  output_tps: number
  prefill_tps: number
  live_output_tps: number
  live_prefill_tps: number
  completed_output_tps: number
  completed_prefill_tps: number
  avg_ttft_ms: number
  cache_hit_rate: number
  cache_hit_tokens: number
  cache_prompt_tokens: number
  output_tokens: number
  prompt_tokens: number
  completed_requests: number
  failed_requests: number
  output_series: number[]
}

export type PerfLiveSnapshot = {
  timestamp: number
  output_series_window_seconds: number
  output_recent_window_seconds: number
  prefill_window_seconds: number
  cache_window_seconds: number
  series_seconds: number
  active_requests: number
  active_streams: number
  output_tps: number
  prefill_tps: number
  avg_ttft_ms: number
  prefill_count: number
  cache_hit_rate: number
  cache_hit_tokens: number
  cache_prompt_tokens: number
  output_tokens: number
  prompt_tokens: number
  completed_requests: number
  failed_requests: number
  models: PerfLiveModelStat[]
  series: PerfLiveSeriesPoint[]
}

export type PerfLiveMetricsData = {
  success: boolean
  message?: string
  data: PerfLiveSnapshot
}
