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

Modified by dllp007king on 2026-12-19: added fork realtime monitoring UI.

For commercial licensing, please contact support@quantumnous.com
*/
import { useQuery } from '@tanstack/react-query'
import {
  Activity,
  Cpu,
  Database,
  Gauge,
  RadioTower,
  Timer,
} from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import {
  Area,
  AreaChart,
  CartesianGrid,
  ComposedChart,
  Line,
  XAxis,
  YAxis,
} from 'recharts'

import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from '@/components/ui/chart'
import { IconBadge, type IconBadgeTone } from '@/components/ui/icon-badge'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { getDashboardPerfMetricsLive } from '@/features/performance-metrics/api'
import type { PerfLiveModelStat } from '@/features/performance-metrics/types'
import { requireServerSuccess } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

const LIVE_REFRESH_MS = 500
const TOGGLES_STORAGE_KEY = 'dashboard_realtime_series_toggles_v1'
const TOTAL_SERIES_KEY = '__total__'

// No-sample convention: callers pass null when a metric has no sample in its
// window (e.g. no active and no completed requests). Formatters render null /
// non-finite as '—' so "no data" is never mistaken for a real 0; a genuine
// measured 0 still renders as 0 / 0ms / 0.
function formatSpeed(tps: number | null | undefined): string {
  if (tps == null || !Number.isFinite(tps)) return '—'
  if (tps <= 0) return '0'
  if (tps >= 1000) return `${(tps / 1000).toFixed(1)}k`
  return tps.toFixed(tps < 10 ? 2 : 1)
}

function formatTtft(ms: number | null | undefined): string {
  if (ms == null || !Number.isFinite(ms)) return '—'
  if (ms <= 0) return '0ms'
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)}s`
  return `${Math.round(ms)}ms`
}

function formatTokens(tokens: number | null | undefined): string {
  if (tokens == null || !Number.isFinite(tokens)) return '—'
  if (tokens >= 1_000_000) return `${(tokens / 1_000_000).toFixed(2)}M`
  if (tokens >= 10_000) return `${(tokens / 1000).toFixed(1)}k`
  return `${Math.round(tokens)}`
}

function formatCacheHitRate(rate: number | null | undefined): string {
  if (rate == null || !Number.isFinite(rate)) return '—'
  return `${rate.toFixed(1)}%`
}

// A per-model metric has no sample when nothing is active and nothing has
// completed in the window; completed_requests / active_requests are the
// backend's 60s-window / instantaneous counters for that judgement.
function modelHasSample(model: PerfLiveModelStat): boolean {
  return model.active_requests > 0 || model.completed_requests > 0
}

function formatClock(ms: number): string {
  const d = new Date(ms)
  const pad = (n: number) => String(n).padStart(2, '0')
  const tenths = Math.floor(d.getMilliseconds() / 100)
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}.${tenths}`
}

function speedBarWidth(value: number, max: number): string {
  if (max <= 0 || value <= 0) return '0%'
  return `${Math.max(3, Math.round((value / max) * 100))}%`
}

function loadToggles(): Record<string, boolean> {
  try {
    const raw = window.localStorage.getItem(TOGGLES_STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? parsed : {}
  } catch {
    return {}
  }
}

export function RealtimeMonitor() {
  const { t } = useTranslation()
  const query = useQuery({
    queryKey: ['dashboard-perf-metrics-live'],
    queryFn: async () =>
      requireServerSuccess(await getDashboardPerfMetricsLive()),
    refetchInterval: LIVE_REFRESH_MS,
    staleTime: 0,
    retry: false,
  })

  const snapshot = query.data?.data
  const models = useMemo(() => snapshot?.models ?? [], [snapshot?.models])
  const sortedModelNames = useMemo(
    () =>
      Array.from(new Set(models.map((model) => model.model_name))).sort((a, b) =>
        a.localeCompare(b)
      ),
    [models]
  )

  const colorByModel = useMemo(() => {
    const map = new Map<string, string>()
    const count = sortedModelNames.length
    sortedModelNames.forEach((name, index) => {
      // Evenly spaced hues across [5°, 335°] keep every model distinguishable
      // (no near-duplicate reds) for the configured model roster.
      const hue = count <= 1 ? 210 : 5 + (index * 330) / (count - 1)
      map.set(name, `hsl(${hue.toFixed(1)} 72% 48%)`)
    })
    return map
  }, [sortedModelNames])

  const keyByModel = useMemo(() => {
    const map = new Map<string, string>()
    sortedModelNames.forEach((name, index) => {
      map.set(name, `m${index}`)
    })
    return map
  }, [sortedModelNames])

  const [toggleOverrides, setToggleOverrides] = useState<
    Record<string, boolean>
  >(() => loadToggles())

  const isToggleOn = (key: string) => toggleOverrides[key] ?? true
  const setToggle = (key: string, checked: boolean) => {
    setToggleOverrides((prev) => {
      const next = { ...prev, [key]: checked }
      try {
        window.localStorage.setItem(TOGGLES_STORAGE_KEY, JSON.stringify(next))
      } catch {
        // ignore storage errors (private mode etc.)
      }
      return next
    })
  }

  const outputChartConfig = useMemo<ChartConfig>(() => {
    const config: ChartConfig = {
      total: { label: t('Total'), color: 'var(--foreground)' },
    }
    sortedModelNames.forEach((name, index) => {
      config[`m${index}`] = {
        label: name,
        color: colorByModel.get(name),
      }
    })
    return config
  }, [colorByModel, sortedModelNames, t])

  const prefillChartConfig = useMemo<ChartConfig>(
    () => ({
      prefill_tps: {
        label: t('Preprocessing (tok/s)'),
        color: 'var(--chart-2)',
      },
    }),
    [t]
  )

  const outputChartData = useMemo(() => {
    const points = snapshot?.series ?? []
    const statByKey = new Map<string, PerfLiveModelStat>()
    models.forEach((model) => {
      const key = keyByModel.get(model.model_name)
      if (key) statByKey.set(key, model)
    })
    return points.map((point, index) => {
      const row: Record<string, string | number> = {
        label: formatClock(point.ts),
        total: point.output_tps,
      }
      for (let modelIndex = 0; modelIndex < sortedModelNames.length; modelIndex++) {
        const key = `m${modelIndex}`
        const stat = statByKey.get(key)
        row[key] = stat?.output_series?.[index] ?? 0
      }
      return row
    })
  }, [keyByModel, models, snapshot?.series, sortedModelNames])

  const hasDataByModel = useMemo(() => {
    const map = new Map<string, boolean>()
    models.forEach((model) => {
      map.set(
        model.model_name,
        (model.output_series ?? []).some((value) => value > 0)
      )
    })
    return map
  }, [models])

  const prefillChartData = useMemo(
    () =>
      (snapshot?.series ?? []).map((point) => ({
        label: formatClock(point.ts),
        prefill_tps: point.prefill_tps,
      })),
    [snapshot?.series]
  )

  // No-sample gates for the top cards (null -> '—' via the formatters):
  // generation uses active/completed, prefill/TTFT use the 60s prefill sample
  // count, cache uses the 30s denominator. A real measured 0 still shows 0.
  const hasSnapshotSample =
    !!snapshot &&
    (snapshot.active_requests > 0 || snapshot.completed_requests > 0)
  const hasPrefillSample = !!snapshot && snapshot.prefill_count > 0
  const hasCacheSample = !!snapshot && snapshot.cache_prompt_tokens > 0

  if (query.isError) {
    return (
      <div className='text-muted-foreground rounded-lg border px-4 py-6 text-center text-xs'>
        {t('Live monitor unavailable')}
      </div>
    )
  }

  return (
    <div className='space-y-3 sm:space-y-4'>
      <div className='grid grid-cols-2 gap-3 lg:grid-cols-5'>
        <LiveStatCard
          icon={<Gauge />}
          tone='info'
          label={t('Generation speed')}
          value={formatSpeed(hasSnapshotSample ? snapshot?.output_tps : null)}
          unit='tok/s'
          sub={t('Last {{window}}s · {{done}} done · {{failed}} failed', {
            window: snapshot?.output_recent_window_seconds ?? 60,
            done: snapshot?.completed_requests ?? 0,
            failed: snapshot?.failed_requests ?? 0,
          })}
          loading={query.isLoading}
        />
        <LiveStatCard
          icon={<Cpu />}
          tone='chart-2'
          label={t('Preprocessing speed')}
          value={formatSpeed(hasPrefillSample ? snapshot?.prefill_tps : null)}
          unit='tok/s'
          sub={t('Last {{window}}s · {{tokens}} prompt tokens', {
            window: snapshot?.output_recent_window_seconds ?? 60,
            tokens: formatTokens(snapshot?.prompt_tokens ?? 0),
          })}
          loading={query.isLoading}
        />
        <LiveStatCard
          icon={<Timer />}
          tone='warning'
          label={t('Average TTFT')}
          value={formatTtft(hasPrefillSample ? snapshot?.avg_ttft_ms : null)}
          sub={t('Last {{window}}s · {{count}} prefills measured', {
            window: snapshot?.output_recent_window_seconds ?? 60,
            count: snapshot?.prefill_count ?? 0,
          })}
          loading={query.isLoading}
        />
        <LiveStatCard
          icon={<Database />}
          tone='chart-3'
          label={t('Cache hit rate')}
          value={formatCacheHitRate(
            hasCacheSample ? snapshot?.cache_hit_rate : null
          )}
          sub={t('Last {{window}}s · {{cached}} / {{prompt}} cached', {
            window: snapshot?.cache_window_seconds ?? 30,
            cached: formatTokens(snapshot?.cache_hit_tokens ?? 0),
            prompt: formatTokens(snapshot?.cache_prompt_tokens ?? 0),
          })}
          loading={query.isLoading}
        />
        <LiveStatCard
          icon={<RadioTower />}
          tone='success'
          label={t('Active requests')}
          value={`${snapshot?.active_requests ?? 0}`}
          sub={t('{{streams}} actively generating', {
            streams: snapshot?.active_streams ?? 0,
          })}
          loading={query.isLoading}
        />
      </div>

      <div className='overflow-hidden rounded-lg border'>
        <div className='flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5 sm:px-5'>
          <div className='flex items-center gap-1.5'>
            <IconBadge tone='chart-1' size='xs'>
              <Activity />
            </IconBadge>
            <span className='text-xs font-semibold'>
              {t('Live output speed ({{window}}s rolling)', {
                window: snapshot?.output_series_window_seconds ?? 1,
              })}
            </span>
          </div>
          <span className='text-muted-foreground inline-flex items-center gap-1.5 text-[11px]'>
            <span className='relative flex size-2'>
              <span className='bg-success absolute inline-flex size-full animate-ping rounded-full opacity-60' />
              <span className='bg-success relative inline-flex size-2 rounded-full' />
            </span>
            {t('Live · refreshes every 0.5s')}
          </span>
        </div>
        <div className='px-2 pt-2 sm:px-4'>
          {query.isLoading && !snapshot ? (
            <Skeleton className='h-64 w-full' />
          ) : (
            <ChartContainer
              config={outputChartConfig}
              className='aspect-auto h-64 w-full'
            >
              <ComposedChart
                data={outputChartData}
                margin={{ top: 8, right: 8, bottom: 0, left: 0 }}
              >
                <defs>
                  <linearGradient
                    id='live-total-gradient'
                    x1='0'
                    y1='0'
                    x2='0'
                    y2='1'
                  >
                    <stop
                      offset='5%'
                      stopColor='var(--color-total)'
                      stopOpacity={0.22}
                    />
                    <stop
                      offset='95%'
                      stopColor='var(--color-total)'
                      stopOpacity={0.02}
                    />
                  </linearGradient>
                </defs>
                <CartesianGrid vertical={false} strokeDasharray='3 3' />
                <XAxis
                  dataKey='label'
                  tickLine={false}
                  axisLine={false}
                  tickMargin={8}
                  minTickGap={72}
                />
                <YAxis
                  tickLine={false}
                  axisLine={false}
                  width={46}
                  tickFormatter={(value: number) =>
                    value >= 1000 ? `${(value / 1000).toFixed(1)}k` : `${value}`
                  }
                />
                <ChartTooltip
                  cursor={false}
                  content={<ChartTooltipContent indicator='line' />}
                />
                {isToggleOn(TOTAL_SERIES_KEY) && (
                  <Area
                    dataKey='total'
                    type='monotone'
                    stroke='var(--color-total)'
                    strokeWidth={2}
                    fill='url(#live-total-gradient)'
                    isAnimationActive={false}
                  />
                )}
                {sortedModelNames.map((name, index) => {
                  if (!isToggleOn(name)) return null
                  if (!hasDataByModel.get(name)) return null
                  return (
                    <Line
                      key={name}
                      dataKey={`m${index}`}
                      type='monotone'
                      stroke={colorByModel.get(name)}
                      strokeWidth={1.6}
                      dot={false}
                      isAnimationActive={false}
                    />
                  )
                })}
              </ComposedChart>
            </ChartContainer>
          )}
        </div>
        <div className='flex flex-wrap items-center gap-x-3 gap-y-2 border-t px-4 py-2 sm:px-5'>
          <span className='text-muted-foreground text-[11px] font-medium'>
            {t('Curves')}
          </span>
          <label className='inline-flex cursor-pointer items-center gap-1.5 text-[11px]'>
            <Switch
              size='sm'
              checked={isToggleOn(TOTAL_SERIES_KEY)}
              onCheckedChange={(checked) =>
                setToggle(TOTAL_SERIES_KEY, Boolean(checked))
              }
            />
            <span className='bg-foreground size-2 rounded-full' />
            <span className='font-medium'>{t('Total')}</span>
          </label>
          {sortedModelNames.map((name) => {
            const on = isToggleOn(name)
            return (
              <label
                key={name}
                className={cn(
                  'inline-flex cursor-pointer items-center gap-1.5 text-[11px]',
                  !on && 'opacity-50'
                )}
              >
                <Switch
                  size='sm'
                  checked={on}
                  onCheckedChange={(checked) =>
                    setToggle(name, Boolean(checked))
                  }
                />
                <span
                  className='size-2 rounded-full'
                  style={{ backgroundColor: colorByModel.get(name) }}
                />
                <span className='max-w-[9rem] truncate font-mono text-[11px]'>
                  {name}
                </span>
              </label>
            )
          })}
        </div>
      </div>

      <div className='overflow-hidden rounded-lg border'>
        <div className='flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5 sm:px-5'>
          <div className='flex items-center gap-1.5'>
            <IconBadge tone='chart-2' size='xs'>
              <Cpu />
            </IconBadge>
            <span className='text-xs font-semibold'>
              {t('Live preprocessing speed ({{window}}s rolling)', {
                window: snapshot?.prefill_window_seconds ?? 1,
              })}
            </span>
          </div>
          <div className='text-muted-foreground flex items-center gap-3 text-[11px]'>
            <span className='inline-flex items-center gap-1.5'>
              <span className='bg-chart-2 size-1.5 rounded-full' />
              {t('Preprocessing (tok/s)')}
            </span>
            <span className='font-mono text-[11px] tabular-nums'>
              {formatSpeed(hasPrefillSample ? snapshot?.prefill_tps : null)}{' '}
              tok/s
            </span>
          </div>
        </div>
        <div className='px-2 py-2 sm:px-4'>
          {query.isLoading && !snapshot ? (
            <Skeleton className='h-40 w-full' />
          ) : (
            <ChartContainer
              config={prefillChartConfig}
              className='aspect-auto h-40 w-full'
            >
              <AreaChart
                data={prefillChartData}
                margin={{ top: 8, right: 8, bottom: 0, left: 0 }}
              >
                <defs>
                  <linearGradient
                    id='live-prefill-gradient'
                    x1='0'
                    y1='0'
                    x2='0'
                    y2='1'
                  >
                    <stop
                      offset='5%'
                      stopColor='var(--color-prefill_tps)'
                      stopOpacity={0.3}
                    />
                    <stop
                      offset='95%'
                      stopColor='var(--color-prefill_tps)'
                      stopOpacity={0.02}
                    />
                  </linearGradient>
                </defs>
                <CartesianGrid vertical={false} strokeDasharray='3 3' />
                <XAxis
                  dataKey='label'
                  tickLine={false}
                  axisLine={false}
                  tickMargin={8}
                  minTickGap={72}
                />
                <YAxis
                  tickLine={false}
                  axisLine={false}
                  width={46}
                  tickFormatter={(value: number) =>
                    value >= 1000 ? `${(value / 1000).toFixed(1)}k` : `${value}`
                  }
                />
                <ChartTooltip
                  cursor={false}
                  content={<ChartTooltipContent indicator='line' />}
                />
                <Area
                  dataKey='prefill_tps'
                  type='monotone'
                  stroke='var(--color-prefill_tps)'
                  strokeWidth={2}
                  fill='url(#live-prefill-gradient)'
                  isAnimationActive={false}
                />
              </AreaChart>
            </ChartContainer>
          )}
        </div>
      </div>

      <div className='overflow-hidden rounded-lg border'>
        <div className='flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2.5 sm:px-5'>
          <div className='flex items-center gap-1.5'>
            <IconBadge tone='success' size='xs'>
              <Gauge />
            </IconBadge>
            <span className='text-xs font-semibold'>
              {t('Live speed by model')}
            </span>
          </div>
          <span className='text-muted-foreground inline-flex items-center gap-1.5 text-[11px]'>
            <span className='relative flex size-2'>
              <span className='bg-success absolute inline-flex size-full animate-ping rounded-full opacity-60' />
              <span className='bg-success relative inline-flex size-2 rounded-full' />
            </span>
            {t('Live · refreshes every 0.5s')}
          </span>
        </div>
        <ModelLiveTable
          models={models}
          colorByModel={colorByModel}
          loading={query.isLoading}
        />
        <div className='text-muted-foreground border-t px-4 py-2 text-[11px] sm:px-5'>
          {t(
            'Generation speed is the live sum of active stream rates; when idle it falls back to the request-weighted rate of streams completed in the last {{output_recent}} seconds. In the model table, the main generation and preprocessing values are the 60s completed aggregates (the live rate is only a secondary annotation when a stream is running) and their progress bars use that same value. The output chart shows a {{output_series}}-second rolling aggregate (total plus per-model curves with switches); the preprocessing chart uses the same {{prefill_window}}-second rolling window over the interval each prefill occupied (request start to first content token, skipping role-only and usage-only frames), while the preprocessing table value is the 60s aggregate above. Preprocessing speed = (prompt tokens − cached tokens) ÷ TTFT; cache hit rate = cached tokens ÷ prompt tokens settled in the last {{cache_window}} seconds. The model table output token count is the last 1 minute of streamed output. Only streaming requests are measured for speeds.',
            {
              output_recent: snapshot?.output_recent_window_seconds ?? 60,
              output_series: snapshot?.output_series_window_seconds ?? 1,
              prefill_window: snapshot?.prefill_window_seconds ?? 1,
              cache_window: snapshot?.cache_window_seconds ?? 30,
            }
          )}
        </div>
        <div className='text-muted-foreground/60 flex flex-wrap items-center gap-x-2 gap-y-1 px-1 pt-1 text-[11px]'>
          <span>Frontend design and development by New API contributors.</span>
          <span aria-hidden>·</span>
          <a
            href='https://github.com/QuantumNous/new-api'
            target='_blank'
            rel='noopener noreferrer'
            className='text-primary hover:underline'
          >
            New API
          </a>
          <span aria-hidden>·</span>
          <a
            href='https://github.com/dllp007king/new-api/tree/v1.0.0-rc.53-live.20261226-fix4'
            target='_blank'
            rel='noopener noreferrer'
            className='text-primary hover:underline'
          >
            {t('Modified source')}
          </a>
        </div>
      </div>
    </div>
  )
}

function LiveStatCard(props: {
  icon: React.ReactNode
  tone: IconBadgeTone
  label: string
  value: string
  unit?: string
  sub: string
  loading: boolean
}) {
  return (
    <div className='bg-card rounded-lg border px-4 py-3'>
      <div className='flex items-center gap-1.5'>
        <IconBadge tone={props.tone} size='xs'>
          {props.icon}
        </IconBadge>
        <span className='text-muted-foreground text-[11px] font-medium'>
          {props.label}
        </span>
      </div>
      {props.loading ? (
        <Skeleton className='mt-2 h-7 w-24' />
      ) : (
        <div className='mt-1.5 font-mono text-2xl font-semibold tabular-nums'>
          {props.value}
          {props.unit && (
            <span className='text-muted-foreground ml-1 text-xs font-normal'>
              {props.unit}
            </span>
          )}
        </div>
      )}
      <div className='text-muted-foreground mt-1 truncate text-[11px]'>
        {props.sub}
      </div>
    </div>
  )
}

function ModelLiveTable(props: {
  models: PerfLiveModelStat[]
  colorByModel: Map<string, string>
  loading: boolean
}) {
  const { t } = useTranslation()
  // Stable alphabetical order: the backend re-sorts by activity every poll,
  // which would shuffle rows under the user. Colouring already follows the
  // alphabetical sortedModelNames, so sorting here keeps rows and colours
  // consistent across refreshes.
  const sortedModels = [...props.models].sort((a, b) =>
    a.model_name.localeCompare(b.model_name)
  )
  // Bar maxima use the same primary (completed, 60s) source as the main
  // value, never the live rate.
  const maxOutput = Math.max(
    0,
    ...sortedModels.map((m) =>
      Number.isFinite(m.completed_output_tps) ? m.completed_output_tps : 0
    )
  )
  const maxPrefill = Math.max(
    0,
    ...sortedModels.map((m) =>
      Number.isFinite(m.completed_prefill_tps) ? m.completed_prefill_tps : 0
    )
  )

  if (props.loading && props.models.length === 0) {
    return (
      <div className='space-y-2 p-4'>
        {Array.from({ length: 3 }).map((_, idx) => (
          <Skeleton key={idx} className='h-8 w-full' />
        ))}
      </div>
    )
  }

  return (
    <div className='overflow-x-auto'>
      <table className='w-full min-w-[880px] text-xs'>
        <thead className='text-muted-foreground bg-muted/30'>
          <tr className='border-b'>
            <th className='px-4 py-2 text-left font-medium sm:px-5'>
              {t('Model')}
            </th>
            <th className='px-3 py-2 text-right font-medium'>
              {t('Active requests')}
            </th>
            <th className='px-3 py-2 text-right font-medium'>
              {t('Generation speed')}{' '}
              <span className='font-normal opacity-70'>(60s)</span>
            </th>
            <th className='px-3 py-2 text-right font-medium'>
              {t('Preprocessing speed')}{' '}
              <span className='font-normal opacity-70'>(60s aggregate)</span>
            </th>
            <th className='px-3 py-2 text-right font-medium'>
              {t('Avg TTFT')}{' '}
              <span className='font-normal opacity-70'>(60s)</span>
            </th>
            <th className='px-3 py-2 text-right font-medium'>
              {t('Cache hit rate')}{' '}
              <span className='font-normal opacity-70'>(30s)</span>
            </th>
            <th className='px-3 py-2 text-right font-medium'>
              {t('Output tokens (1m)')}
            </th>
            <th className='px-4 py-2 text-right font-medium sm:px-5'>
              {t('Completed / Failed')}{' '}
              <span className='font-normal opacity-70'>(60s)</span>
            </th>
          </tr>
        </thead>
        <tbody>
          {sortedModels.length === 0 ? (
            <tr>
              <td
                colSpan={8}
                className='text-muted-foreground px-4 py-8 text-center sm:px-5'
              >
                {t('No live traffic yet')}
              </td>
            </tr>
          ) : (
            sortedModels.map((model) => {
              const hasSample = modelHasSample(model)
              return (
              <tr key={model.model_name} className='border-b last:border-b-0'>
                <td className='px-4 py-2.5 sm:px-5'>
                  <div className='flex items-center gap-2'>
                    <span
                      className={cn(
                        'size-2 rounded-full',
                        model.active_requests === 0 && 'opacity-50'
                      )}
                      style={{
                        backgroundColor:
                          props.colorByModel.get(model.model_name) ?? '#64748b',
                      }}
                      aria-hidden='true'
                    />
                    <span className='max-w-[16rem] truncate font-mono text-[11px] font-medium'>
                      {model.model_name}
                    </span>
                  </div>
                </td>
                <td className='px-3 py-2.5 text-right font-mono tabular-nums'>
                  <div>{model.active_requests}</div>
                  {model.active_streams > 0 && (
                    <div className='text-muted-foreground text-[10px]'>
                      {t('{{streams}} streaming', {
                        streams: model.active_streams,
                      })}
                    </div>
                  )}
                </td>
                <td className='px-3 py-2.5 text-right'>
                  <SpeedCell
                    primary={
                      hasSample ? model.completed_output_tps : null
                    }
                    secondary={model.live_output_tps}
                    max={maxOutput}
                    barClassName='bg-chart-1/70'
                  />
                </td>
                <td className='px-3 py-2.5 text-right'>
                  <SpeedCell
                    primary={
                      hasSample ? model.completed_prefill_tps : null
                    }
                    max={maxPrefill}
                    barClassName='bg-chart-2/70'
                  />
                </td>
                <td className='px-3 py-2.5 text-right font-mono tabular-nums'>
                  {formatTtft(hasSample ? model.avg_ttft_ms : null)}
                </td>
                <td className='px-3 py-2.5 text-right font-mono tabular-nums'>
                  <span
                    title={t('{{cached}} / {{prompt}} cached', {
                      cached: formatTokens(model.cache_hit_tokens),
                      prompt: formatTokens(model.cache_prompt_tokens),
                    })}
                  >
                    {formatCacheHitRate(
                      model.cache_prompt_tokens > 0
                        ? model.cache_hit_rate
                        : null
                    )}
                  </span>
                </td>
                <td className='px-3 py-2.5 text-right font-mono tabular-nums'>
                  {formatTokens(hasSample ? model.output_tokens : null)}
                </td>
                <td className='px-4 py-2.5 text-right font-mono tabular-nums sm:px-5'>
                  {model.completed_requests}
                  <span className='text-muted-foreground'>
                    {' / '}
                    <span
                      className={cn(
                        model.failed_requests > 0 && 'text-destructive'
                      )}
                    >
                      {model.failed_requests}
                    </span>
                  </span>
                </td>
              </tr>
              )
            })
          )}
        </tbody>
      </table>
    </div>
  )
}

// Primary is always the completed (60s) aggregate — the same family as the
// top-card output_tps fallback — so the main value and the progress bar share
// one source. The live rate is secondary only, and only when it is running.
function SpeedCell(props: {
  primary: number | null | undefined
  secondary?: number
  max: number
  barClassName: string
}) {
  const barValue =
    props.primary != null && Number.isFinite(props.primary)
      ? props.primary
      : 0
  const showSecondary =
    props.secondary != null &&
    Number.isFinite(props.secondary) &&
    props.secondary > 0
  return (
    <div className='flex flex-col items-end gap-1'>
      <div className='font-mono tabular-nums'>
        {formatSpeed(props.primary)}
        <span className='text-muted-foreground ml-1 text-[10px] font-normal'>
          tok/s
        </span>
        {showSecondary && (
          <span className='text-muted-foreground ml-1 text-[10px] font-normal'>
            (live {formatSpeed(props.secondary)} tok/s)
          </span>
        )}
      </div>
      <div className='bg-muted h-1 w-24 overflow-hidden rounded-full'>
        <div
          className={cn('h-full rounded-full', props.barClassName)}
          style={{ width: speedBarWidth(barValue, props.max) }}
        />
      </div>
    </div>
  )
}
