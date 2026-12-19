// Modified by dllp007king on 2026-12-19: added fork realtime throughput collector.
// Part of the new-api fork; upstream new-api is Copyright (C) QuantumNous and
// contributors and licensed under GNU AGPL v3.0 (see LICENSE and NOTICE).
package perfmetrics

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// Live monitor: an in-memory sliding window of relay throughput so the
// dashboard can show current token generation, preprocessing speeds and cache
// hit rate without waiting for hourly buckets to flush.
//
// Granularity: 250ms buckets kept for 120s. The API returns series points at
// 500ms resolution, and the dashboard polls at 500ms for a fluid live curve.
const (
	liveBucketMs      = 250
	liveSeriesSeconds = 120
	liveRingSlots     = liveSeriesSeconds * 1000 / liveBucketMs
	liveSeriesStepMs  = 250
	liveSeriesPoints  = liveSeriesSeconds * 1000 / liveSeriesStepMs

	// LiveOutputSeriesWindowSeconds is the rolling window for each output
	// curve point.
	LiveOutputSeriesWindowSeconds = 1
	// LiveOutputRecentWindowSeconds backs the idle fallback speed, completed
	// counts and the 1-minute output token total.
	LiveOutputRecentWindowSeconds = 60
	// LivePrefillWindowSeconds is the rolling window for preprocessing speed
	// and TTFT; it is the same window as the output curve so the two curves
	// can be compared directly (prefill high while output is idle, and vice
	// versa).
	LivePrefillWindowSeconds = LiveOutputSeriesWindowSeconds
	// LiveCacheWindowSeconds is the window for the cache hit rate.
	LiveCacheWindowSeconds = 30
	// prefillWindowSlots is the number of 250ms buckets in the prefill window.
	prefillWindowSlots = LivePrefillWindowSeconds * 1000 / liveBucketMs
)

type LiveSeriesPoint struct {
	Ts         int64   `json:"ts"` // unix milliseconds
	OutputTps  float64 `json:"output_tps"`
	PrefillTps float64 `json:"prefill_tps"`
}

type LiveModelStat struct {
	ModelName           string    `json:"model_name"`
	ActiveRequests      int       `json:"active_requests"`
	ActiveStreams       int       `json:"active_streams"`
	OutputTps           float64   `json:"output_tps"`
	PrefillTps          float64   `json:"prefill_tps"`
	LiveOutputTps       float64   `json:"live_output_tps"`
	LivePrefillTps      float64   `json:"live_prefill_tps"`
	CompletedOutputTps  float64   `json:"completed_output_tps"`
	CompletedPrefillTps float64   `json:"completed_prefill_tps"`
	AvgTtftMs           float64   `json:"avg_ttft_ms"`
	CacheHitRate        float64   `json:"cache_hit_rate"`
	CacheHitTokens      int64     `json:"cache_hit_tokens"`
	CachePromptTokens   int64     `json:"cache_prompt_tokens"`
	OutputTokens        int64     `json:"output_tokens"` // generated in the last minute
	PromptTokens        int64     `json:"prompt_tokens"` // effective (uncached) prefill tokens
	CompletedRequests   int64     `json:"completed_requests"`
	FailedRequests      int64     `json:"failed_requests"`
	OutputSeries        []float64 `json:"output_series"` // aligned with snapshot series ts
}

type LiveSnapshot struct {
	Timestamp            int64             `json:"timestamp"`
	OutputSeriesWindow   int               `json:"output_series_window_seconds"`
	OutputRecentWindow   int               `json:"output_recent_window_seconds"`
	PrefillWindowSeconds int               `json:"prefill_window_seconds"`
	CacheWindowSeconds   int               `json:"cache_window_seconds"`
	SeriesSeconds        int               `json:"series_seconds"`
	ActiveRequests       int               `json:"active_requests"`
	ActiveStreams        int               `json:"active_streams"`
	OutputTps            float64           `json:"output_tps"`
	PrefillTps           float64           `json:"prefill_tps"`
	AvgTtftMs            float64           `json:"avg_ttft_ms"`
	PrefillCount         int64             `json:"prefill_count"`
	CacheHitRate         float64           `json:"cache_hit_rate"`
	CacheHitTokens       int64             `json:"cache_hit_tokens"`
	CachePromptTokens    int64             `json:"cache_prompt_tokens"`
	OutputTokens         int64             `json:"output_tokens"` // generated in the last minute
	PromptTokens         int64             `json:"prompt_tokens"` // effective (uncached) prefill tokens
	CompletedRequests    int64             `json:"completed_requests"`
	FailedRequests       int64             `json:"failed_requests"`
	Models               []LiveModelStat   `json:"models"`
	Series               []LiveSeriesPoint `json:"series"`
}

type liveBucket struct {
	ts               int64
	outTokens        int64
	genTokens        int64
	genMs            int64
	prefillPrompt    int64 // uncached prompt tokens, split over the prefill interval
	prefillTtftMs    int64 // prefill interval milliseconds, split the same way
	prefillCount     int64 // finished prefill events whose first token landed here
	prefillEventTtft int64 // full TTFT of those events
	cachePrompt      int64
	cachedTokens     int64
	completed        int64
	failed           int64
}

type liveRing struct {
	buckets [liveRingSlots]liveBucket
}

func slotOf(ms int64) int64 {
	if ms < 0 {
		return 0
	}
	return ms - ms%liveBucketMs
}

func ringIndex(slot int64) int {
	idx := int((slot / liveBucketMs) % liveRingSlots)
	if idx < 0 {
		idx += liveRingSlots
	}
	return idx
}

func (r *liveRing) at(slot int64) *liveBucket {
	b := &r.buckets[ringIndex(slot)]
	if b.ts != slot {
		*b = liveBucket{ts: slot}
	}
	return b
}

func (r *liveRing) get(slot int64) *liveBucket {
	b := &r.buckets[ringIndex(slot)]
	if b.ts != slot {
		return nil
	}
	return b
}

type liveModel struct {
	ring     liveRing
	lastSeen int64
}

type liveRequest struct {
	model        string
	start        time.Time
	promptTokens int64
	firstTokenAt time.Time
	chunks       int64
}

type liveState struct {
	mu      sync.Mutex
	overall liveRing
	models  map[string]*liveModel
	active  map[*relaycommon.RelayInfo]*liveRequest
}

var live = &liveState{
	models: make(map[string]*liveModel),
	active: make(map[*relaycommon.RelayInfo]*liveRequest),
}

func (s *liveState) modelLocked(name string, slot int64) *liveModel {
	m, ok := s.models[name]
	if !ok {
		m = &liveModel{}
		s.models[name] = m
	}
	if slot > m.lastSeen {
		m.lastSeen = slot
	}
	return m
}

func (s *liveState) recordOutputLocked(model string, slot int64, delta int64) {
	if delta == 0 {
		return
	}
	apply := func(b *liveBucket) {
		next := b.outTokens + delta
		if next < 0 {
			next = 0
		}
		b.outTokens = next
	}
	apply(s.overall.at(slot))
	apply(s.modelLocked(model, slot).ring.at(slot))
}

// recordPrefillLocked records one finished prefill event over the interval
// [startMs, endMs] (request start to first content token). The event's uncached
// prompt tokens and its TTFT are split across the 250ms buckets the interval
// covers, so a rolling window sees the preprocessing phase as the plateau it
// actually occupied instead of a single spike at the first token. The windowed
// ratio sum(prompt)/sum(ttft) stays equal to promptTokens ÷ TTFT in tok/s.
func (s *liveState) recordPrefillLocked(model string, startMs int64, endMs int64, promptTokens int64, ttftMs int64) {
	if promptTokens <= 0 || ttftMs <= 0 || endMs <= startMs {
		return
	}
	endSlot := slotOf(endMs)
	startSlot := slotOf(startMs)
	oldest := endSlot - int64(liveRingSlots-1)*liveBucketMs
	if startSlot < oldest {
		startSlot = oldest
	}
	totalMs := endMs - startMs
	// Tokens allocated to buckets before the retained window are dropped here
	// (a prefill spanning more than the 120s ring; the rolling window could not
	// show them anyway).
	allocated := int64(0)
	if startSlot > startMs {
		allocated = promptTokens * (startSlot - startMs) / totalMs
	}
	m := s.modelLocked(model, endSlot)
	for slot := startSlot; slot <= endSlot; slot += liveBucketMs {
		lo, hi := slot, slot+liveBucketMs
		if lo < startMs {
			lo = startMs
		}
		if hi > endMs {
			hi = endMs
		}
		overlap := hi - lo
		if overlap <= 0 {
			continue
		}
		next := promptTokens * (hi - startMs) / totalMs
		part := next - allocated
		allocated = next
		apply := func(b *liveBucket) {
			b.prefillPrompt += part
			b.prefillTtftMs += overlap
		}
		apply(s.overall.at(slot))
		apply(m.ring.at(slot))
	}
	// The finished event's count and full TTFT sit in the bucket where its
	// first token arrived, so avg TTFT and prefill count reflect whole events.
	mark := func(b *liveBucket) {
		b.prefillCount++
		b.prefillEventTtft += ttftMs
	}
	mark(s.overall.at(endSlot))
	mark(m.ring.at(endSlot))
}

func (s *liveState) recordGenSampleLocked(model string, slot int64, tokens int64, genMs int64) {
	if tokens <= 0 || genMs <= 0 {
		return
	}
	apply := func(b *liveBucket) {
		b.genTokens += tokens
		b.genMs += genMs
	}
	apply(s.overall.at(slot))
	apply(s.modelLocked(model, slot).ring.at(slot))
}

func (s *liveState) recordCacheSampleLocked(model string, slot int64, promptTokens int64, cachedTokens int64) {
	if promptTokens <= 0 {
		return
	}
	if cachedTokens < 0 {
		cachedTokens = 0
	}
	if cachedTokens > promptTokens {
		cachedTokens = promptTokens
	}
	apply := func(b *liveBucket) {
		b.cachePrompt += promptTokens
		b.cachedTokens += cachedTokens
	}
	apply(s.overall.at(slot))
	apply(s.modelLocked(model, slot).ring.at(slot))
}

func (s *liveState) recordCompletedLocked(model string, slot int64, success bool) {
	apply := func(b *liveBucket) {
		b.completed++
		if !success {
			b.failed++
		}
	}
	apply(s.overall.at(slot))
	apply(s.modelLocked(model, slot).ring.at(slot))
}

// LiveRequestStart registers one relay request after billing prepared its
// prompt token estimate. It is safe to call for every relayed request.
func LiveRequestStart(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	model := info.OriginModelName
	if model == "" {
		return
	}
	start := info.StartTime
	if start.IsZero() {
		start = time.Now()
	}
	req := &liveRequest{
		model:        model,
		start:        start,
		promptTokens: int64(info.GetEstimatePromptTokens()),
	}
	live.mu.Lock()
	live.active[info] = req
	live.mu.Unlock()
}

// liveStreamOutputProbe mirrors the OpenAI chat/completions stream delta
// fields that carry generated output (content, reasoning, tool calls, ...).
type liveStreamOutputProbe struct {
	Choices []struct {
		Text  json.RawMessage `json:"text"`
		Delta struct {
			Content          json.RawMessage `json:"content"`
			ReasoningContent json.RawMessage `json:"reasoning_content"`
			Reasoning        json.RawMessage `json:"reasoning"`
			ReasoningDetails json.RawMessage `json:"reasoning_details"`
			Refusal          json.RawMessage `json:"refusal"`
			ToolCalls        json.RawMessage `json:"tool_calls"`
			FunctionCall     json.RawMessage `json:"function_call"`
			Audio            json.RawMessage `json:"audio"`
			Annotations      json.RawMessage `json:"annotations"`
			Images           json.RawMessage `json:"images"`
		} `json:"delta"`
	} `json:"choices"`
}

func liveNonEmptyJSONValue(raw json.RawMessage) bool {
	b := bytes.TrimSpace(raw)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) || bytes.Equal(b, []byte(`""`)) {
		return false
	}
	if len(b) >= 2 && ((b[0] == '[' && b[len(b)-1] == ']') || (b[0] == '{' && b[len(b)-1] == '}')) {
		return len(bytes.TrimSpace(b[1:len(b)-1])) > 0
	}
	return true
}

// liveChunkCarriesToken reports whether one streamed SSE data payload carries
// generated output. OpenAI-compatible streams open with an empty role frame
// (delta: {"role":"assistant","content":""}) before the first token exists and
// close with a usage-only frame (delta: {}); counting those as tokens made the
// first-token time 3ms and the preprocessing speed millions of tok/s. Frames of
// other upstream formats (no "choices" array) keep the previous behaviour.
func liveChunkCarriesToken(data string) bool {
	trimmed := strings.TrimSpace(data)
	if trimmed == "" {
		return false
	}
	if !strings.Contains(trimmed, `"choices"`) {
		return true
	}
	var probe liveStreamOutputProbe
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return true
	}
	for _, choice := range probe.Choices {
		if liveNonEmptyJSONValue(choice.Text) ||
			liveNonEmptyJSONValue(choice.Delta.Content) ||
			liveNonEmptyJSONValue(choice.Delta.ReasoningContent) ||
			liveNonEmptyJSONValue(choice.Delta.Reasoning) ||
			liveNonEmptyJSONValue(choice.Delta.ReasoningDetails) ||
			liveNonEmptyJSONValue(choice.Delta.Refusal) ||
			liveNonEmptyJSONValue(choice.Delta.ToolCalls) ||
			liveNonEmptyJSONValue(choice.Delta.FunctionCall) ||
			liveNonEmptyJSONValue(choice.Delta.Audio) ||
			liveNonEmptyJSONValue(choice.Delta.Annotations) ||
			liveNonEmptyJSONValue(choice.Delta.Images) {
			return true
		}
	}
	return false
}

// LiveStreamChunk counts one streamed SSE data frame that carries generated
// output as one generated token and starts TTFT on the first such frame. Exact
// usage reported by upstream corrects the estimate when the request ends.
func LiveStreamChunk(info *relaycommon.RelayInfo, data string) {
	if info == nil || !liveChunkCarriesToken(data) {
		return
	}
	now := time.Now()
	slot := slotOf(now.UnixMilli())
	live.mu.Lock()
	req, ok := live.active[info]
	if !ok {
		live.mu.Unlock()
		return
	}
	if req.firstTokenAt.IsZero() {
		req.firstTokenAt = now
	}
	req.chunks++
	live.recordOutputLocked(req.model, slot, 1)
	live.mu.Unlock()
}

// LiveRequestFinish removes the active entry, reconciles the streamed chunk
// estimate with the settled usage (output tokens, uncached prompt tokens and
// cached tokens) and records completion stats.
func LiveRequestFinish(info *relaycommon.RelayInfo, sample Sample, success bool) {
	if info == nil {
		return
	}
	now := time.Now()
	slot := slotOf(now.UnixMilli())
	live.mu.Lock()
	defer live.mu.Unlock()
	req, ok := live.active[info]
	if !ok {
		return
	}
	delete(live.active, info)
	live.recordCompletedLocked(req.model, slot, success)
	if !req.firstTokenAt.IsZero() && sample.OutputTokens > 0 {
		genMs := now.Sub(req.firstTokenAt).Milliseconds()
		if genMs > 0 {
			live.recordGenSampleLocked(req.model, slot, sample.OutputTokens, genMs)
		}
	}
	if sample.OutputTokens > 0 && req.chunks > 0 {
		live.recordOutputLocked(req.model, slot, sample.OutputTokens-req.chunks)
	}

	if sample.PromptTokens > 0 {
		prompt := sample.PromptTokens
		cached := sample.CachedTokens
		if cached < 0 {
			cached = 0
		}
		if cached > prompt {
			cached = prompt
		}
		live.recordCacheSampleLocked(req.model, slot, prompt, cached)
		effective := prompt - cached

		if effective > 0 && !req.firstTokenAt.IsZero() {
			ttftMs := req.firstTokenAt.Sub(req.start).Milliseconds()
			startMs := req.start.UnixMilli()
			endMs := req.firstTokenAt.UnixMilli()
			if ttftMs > 0 && endMs-startMs < liveRingSlots*liveBucketMs {
				live.recordPrefillLocked(req.model, startMs, endMs, effective, ttftMs)
			}
		}
	} else if req.promptTokens > 0 && !req.firstTokenAt.IsZero() {
		// No upstream usage: keep the prompt estimate as a fallback sample.
		ttftMs := req.firstTokenAt.Sub(req.start).Milliseconds()
		startMs := req.start.UnixMilli()
		endMs := req.firstTokenAt.UnixMilli()
		if ttftMs > 0 && endMs-startMs < liveRingSlots*liveBucketMs {
			live.recordPrefillLocked(req.model, startMs, endMs, req.promptTokens, ttftMs)
		}
	}
}

// LiveRequestCancel drops an active entry for ignored requests (cancelled,
// business rejection) without counting a completed sample.
func LiveRequestCancel(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	live.mu.Lock()
	delete(live.active, info)
	live.mu.Unlock()
}

type liveTotals struct {
	active              int
	activeStreams       int
	liveOutputSum       float64
	outTokens           int64
	genTokens           int64
	genMs               int64
	prefillPrompt       int64
	prefillTtftMs       int64
	prefillCount        int64
	prefillEventTtft    int64
	recentPrefillTokens int64
	recentPrefillTtftMs int64
	recentPrefillCount  int64
	recentPrefillTtft   int64
	cachePrompt         int64
	cachedTokens        int64
	completed           int64
	failed              int64
}

func (t *liveTotals) addOutputWindow(ring *liveRing, from, to int64) {
	for slot := from; slot <= to; slot += liveBucketMs {
		b := ring.get(slot)
		if b == nil {
			continue
		}
		t.outTokens += b.outTokens
		t.genTokens += b.genTokens
		t.genMs += b.genMs
		t.completed += b.completed
		t.failed += b.failed
	}
}

// addPrefillWindow sums the buckets of the rolling prefill window. Prefill
// token/ms slices were split over the intervals prefill actually occupied, so
// the windowed ratio is the real preprocessing speed (same 1s window as the
// output curve).
func (t *liveTotals) addPrefillWindow(ring *liveRing, from, to int64) {
	for slot := from; slot <= to; slot += liveBucketMs {
		b := ring.get(slot)
		if b == nil {
			continue
		}
		t.prefillPrompt += b.prefillPrompt
		t.prefillTtftMs += b.prefillTtftMs
		t.prefillCount += b.prefillCount
		t.prefillEventTtft += b.prefillEventTtft
	}
}

func (t *liveTotals) addPrefillRecentWindow(ring *liveRing, from, to int64) {
	for slot := from; slot <= to; slot += liveBucketMs {
		b := ring.get(slot)
		if b == nil {
			continue
		}
		t.recentPrefillTokens += b.prefillPrompt
		t.recentPrefillTtftMs += b.prefillTtftMs
		t.recentPrefillCount += b.prefillCount
		t.recentPrefillTtft += b.prefillEventTtft
	}
}

func (t *liveTotals) addCacheWindow(ring *liveRing, from, to int64) {
	for slot := from; slot <= to; slot += liveBucketMs {
		b := ring.get(slot)
		if b == nil {
			continue
		}
		t.cachePrompt += b.cachePrompt
		t.cachedTokens += b.cachedTokens
	}
}

func (t *liveTotals) liveOutputTps() float64 {
	if t.liveOutputSum <= 0 {
		return 0
	}
	return round2(t.liveOutputSum)
}

func (t *liveTotals) completedOutputTps() float64 {
	if t.genTokens > 0 && t.genMs > 0 {
		return round2(float64(t.genTokens) * 1000 / float64(t.genMs))
	}
	return 0
}

func (t *liveTotals) outputTps() float64 {
	if t.liveOutputSum > 0 {
		return round2(t.liveOutputSum)
	}
	return t.completedOutputTps()
}

func (t *liveTotals) livePrefillTps() float64 {
	return t.completedPrefillTps()
}

// completedPrefillTps mirrors completedOutputTps's idle fallback: the
// token-weighted rate of prefill events completed in the recent window
// (unweighted sum(tokens)/sum(ttft), no half-life decay). The preprocessing
// chart curve itself stays a 1s rolling window, same as the output curve.
func (t *liveTotals) completedPrefillTps() float64 {
	if t.recentPrefillTokens <= 0 || t.recentPrefillTtftMs <= 0 {
		return 0
	}
	return round2(float64(t.recentPrefillTokens) * 1000 / float64(t.recentPrefillTtftMs))
}

func (t *liveTotals) prefillTps() float64 {
	return t.completedPrefillTps()
}

func (t *liveTotals) avgTtftMs() float64 {
	if t.recentPrefillCount <= 0 || t.recentPrefillTtft <= 0 {
		return 0
	}
	return math.Round(float64(t.recentPrefillTtft) / float64(t.recentPrefillCount))
}

func (t *liveTotals) cacheHitRate() float64 {
	if t.cachePrompt <= 0 {
		return 0
	}
	return round2(float64(t.cachedTokens) / float64(t.cachePrompt) * 100)
}

func outputSeriesRing(ring *liveRing, endSlot int64) []float64 {
	points := make([]float64, liveSeriesPoints)
	windowSlots := int64(LiveOutputSeriesWindowSeconds * 1000 / liveBucketMs)
	for i := 0; i < liveSeriesPoints; i++ {
		pointSlot := endSlot - int64(liveSeriesPoints-1-i)*liveSeriesStepMs
		var sum int64
		for k := int64(0); k < windowSlots; k++ {
			if b := ring.get(pointSlot - k*liveBucketMs); b != nil {
				sum += b.outTokens
			}
		}
		points[i] = round2(float64(sum) / float64(LiveOutputSeriesWindowSeconds))
	}
	return points
}

func prefillSeriesRing(ring *liveRing, endSlot int64) []float64 {
	points := make([]float64, liveSeriesPoints)
	windowSlots := int64(LivePrefillWindowSeconds * 1000 / liveBucketMs)
	for i := 0; i < liveSeriesPoints; i++ {
		pointSlot := endSlot - int64(liveSeriesPoints-1-i)*liveSeriesStepMs
		// Same rolling window as outputSeriesRing: prefill token/ms slices
		// were spread over the interval prefill occupied, so the ratio is the
		// real preprocessing speed at that instant (0 outside prefill phases).
		var prompt, ttft int64
		for k := int64(0); k < windowSlots; k++ {
			if b := ring.get(pointSlot - k*liveBucketMs); b != nil {
				prompt += b.prefillPrompt
				ttft += b.prefillTtftMs
			}
		}
		if prompt > 0 && ttft > 0 {
			points[i] = round2(float64(prompt) * 1000 / float64(ttft))
		}
	}
	return points
}

// QueryLive returns a snapshot of live overall and per-model rates. The
// configured model names (all enabled gateway models) are always included so
// the dashboard can list and colour every model, not only active ones.
func QueryLive(configuredModels []string) LiveSnapshot {
	now := time.Now()
	nowMs := now.UnixMilli()
	endSlot := slotOf(nowMs)

	outSlots := int64(LiveOutputRecentWindowSeconds * 1000 / liveBucketMs)
	outFrom := endSlot - (outSlots-1)*liveBucketMs
	prefillSlots := int64(LivePrefillWindowSeconds * 1000 / liveBucketMs)
	prefillFrom := endSlot - (prefillSlots-1)*liveBucketMs
	cacheSlots := int64(LiveCacheWindowSeconds * 1000 / liveBucketMs)
	cacheFrom := endSlot - (cacheSlots-1)*liveBucketMs

	live.mu.Lock()
	defer live.mu.Unlock()

	// Drop models that have been idle for a while; their ring is empty anyway
	// once outside every window. Configured models stay in the snapshot below.
	for name, m := range live.models {
		if nowMs-m.lastSeen > 3600*1000 {
			delete(live.models, name)
		}
	}

	byModel := make(map[string]*liveTotals)
	getTotals := func(name string) *liveTotals {
		t, ok := byModel[name]
		if !ok {
			t = &liveTotals{}
			byModel[name] = t
		}
		return t
	}

	for name, m := range live.models {
		t := getTotals(name)
		t.addOutputWindow(&m.ring, outFrom, endSlot)
		t.addPrefillWindow(&m.ring, prefillFrom, endSlot)
		t.addPrefillRecentWindow(&m.ring, outFrom, endSlot)
		t.addCacheWindow(&m.ring, cacheFrom, endSlot)
	}

	overall := &liveTotals{}
	overall.addOutputWindow(&live.overall, outFrom, endSlot)
	overall.addPrefillWindow(&live.overall, prefillFrom, endSlot)
	overall.addPrefillRecentWindow(&live.overall, outFrom, endSlot)
	overall.addCacheWindow(&live.overall, cacheFrom, endSlot)

	for _, req := range live.active {
		overall.active++
		t := getTotals(req.model)
		t.active++
		if !req.firstTokenAt.IsZero() {
			overall.activeStreams++
			t.activeStreams++
			elapsedMs := now.Sub(req.firstTokenAt).Milliseconds()
			if elapsedMs > 0 {
				elapsedSec := float64(elapsedMs) / 1000
				if elapsedSec < 0.2 {
					elapsedSec = 0.2
				}
				rate := float64(req.chunks) / elapsedSec
				overall.liveOutputSum += rate
				t.liveOutputSum += rate
			}
			continue
		}
	}

	snapshot := LiveSnapshot{
		Timestamp:            nowMs,
		OutputSeriesWindow:   LiveOutputSeriesWindowSeconds,
		OutputRecentWindow:   LiveOutputRecentWindowSeconds,
		PrefillWindowSeconds: LivePrefillWindowSeconds,
		CacheWindowSeconds:   LiveCacheWindowSeconds,
		SeriesSeconds:        liveSeriesSeconds,
		ActiveRequests:       overall.active,
		ActiveStreams:        overall.activeStreams,
		OutputTps:            overall.outputTps(),
		PrefillTps:           overall.prefillTps(),
		AvgTtftMs:            overall.avgTtftMs(),
		PrefillCount:         overall.recentPrefillCount,
		CacheHitRate:         overall.cacheHitRate(),
		CacheHitTokens:       overall.cachedTokens,
		CachePromptTokens:    overall.cachePrompt,
		OutputTokens:         overall.outTokens,
		PromptTokens:         overall.recentPrefillTokens,
		CompletedRequests:    overall.completed,
		FailedRequests:       overall.failed,
		Models:               make([]LiveModelStat, 0),
	}

	nameSet := make(map[string]struct{})
	for _, name := range configuredModels {
		if name != "" {
			nameSet[name] = struct{}{}
		}
	}
	for name := range live.models {
		nameSet[name] = struct{}{}
	}
	for name := range byModel {
		nameSet[name] = struct{}{}
	}

	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		t, ok := byModel[name]
		if !ok {
			t = &liveTotals{}
		}
		var series []float64
		if m, exists := live.models[name]; exists {
			series = outputSeriesRing(&m.ring, endSlot)
		} else {
			series = make([]float64, liveSeriesPoints)
		}
		snapshot.Models = append(snapshot.Models, LiveModelStat{
			ModelName:           name,
			ActiveRequests:      t.active,
			ActiveStreams:       t.activeStreams,
			OutputTps:           t.outputTps(),
			PrefillTps:          t.prefillTps(),
			LiveOutputTps:       t.liveOutputTps(),
			LivePrefillTps:      t.livePrefillTps(),
			CompletedOutputTps:  t.completedOutputTps(),
			CompletedPrefillTps: t.completedPrefillTps(),
			AvgTtftMs:           t.avgTtftMs(),
			CacheHitRate:        t.cacheHitRate(),
			CacheHitTokens:      t.cachedTokens,
			CachePromptTokens:   t.cachePrompt,
			OutputTokens:        t.outTokens,
			PromptTokens:        t.recentPrefillTokens,
			CompletedRequests:   t.completed,
			FailedRequests:      t.failed,
			OutputSeries:        series,
		})
	}
	sort.SliceStable(snapshot.Models, func(i, j int) bool {
		a, b := snapshot.Models[i], snapshot.Models[j]
		if a.ActiveRequests != b.ActiveRequests {
			return a.ActiveRequests > b.ActiveRequests
		}
		if a.OutputTps != b.OutputTps {
			return a.OutputTps > b.OutputTps
		}
		if a.PrefillTps != b.PrefillTps {
			return a.PrefillTps > b.PrefillTps
		}
		if a.CompletedRequests != b.CompletedRequests {
			return a.CompletedRequests > b.CompletedRequests
		}
		return a.ModelName < b.ModelName
	})

	overallOutput := outputSeriesRing(&live.overall, endSlot)
	overallPrefill := prefillSeriesRing(&live.overall, endSlot)
	series := make([]LiveSeriesPoint, liveSeriesPoints)
	for i := 0; i < liveSeriesPoints; i++ {
		pointSlot := endSlot - int64(liveSeriesPoints-1-i)*liveSeriesStepMs
		series[i] = LiveSeriesPoint{
			Ts:         pointSlot + liveBucketMs,
			OutputTps:  overallOutput[i],
			PrefillTps: overallPrefill[i],
		}
	}
	snapshot.Series = series
	return snapshot
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}
