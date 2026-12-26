package perfmetrics

import (
	"math"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func resetLive(t *testing.T) {
	t.Helper()
	live.mu.Lock()
	live.overall = liveRing{}
	live.models = make(map[string]*liveModel)
	live.active = make(map[*relaycommon.RelayInfo]*liveRequest)
	live.mu.Unlock()
}

func TestLiveChunkCarriesToken(t *testing.T) {
	cases := []struct {
		name string
		data string
		want bool
	}{
		{"role only", `{"choices":[{"delta":{"role":"assistant","content":""},"finish_reason":null}]}`, false},
		{"usage only", `{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`, false},
		{"reasoning", `{"choices":[{"delta":{"reasoning_content":"想一想"}}]}`, true},
		{"content", `{"choices":[{"delta":{"content":"好"}}]}`, true},
		{"tool call", `{"choices":[{"delta":{"tool_calls":[{"index":0}]}}]}`, true},
		{"legacy text", `{"choices":[{"text":"abc"}]}`, true},
		{"claude frame", `{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}`, true},
		{"anthropic ping", `{"type":"ping"}`, false},
		{"anthropic message_start", `{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":10}}}`, false},
		{"anthropic content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, false},
		{"anthropic content_block_stop", `{"type":"content_block_stop","index":0}`, false},
		{"anthropic message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`, false},
		{"anthropic message_stop", `{"type":"message_stop"}`, false},
		{"anthropic empty text_delta", `{"type":"content_block_delta","delta":{"type":"text_delta","text":""}}`, false},
		{"anthropic thinking_delta", `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"hmm"}}`, true},
		{"anthropic empty thinking_delta", `{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":""}}`, false},
		{"anthropic input_json_delta", `{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":"{\"a\""}}`, true},
		{"anthropic empty input_json_delta", `{"type":"content_block_delta","delta":{"type":"input_json_delta","partial_json":""}}`, false},
		{"anthropic signature_delta", `{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"abc"}}`, false},
		{"anthropic error", `{"type":"error","error":{"type":"api_error","message":"x"}}`, false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		if got := liveChunkCarriesToken(tc.data); got != tc.want {
			t.Errorf("%s: liveChunkCarriesToken=%v want %v", tc.name, got, tc.want)
		}
	}
}

// A 600ms prefill keeps the whole span inside the 1s rolling window regardless
// of where the wall clock sits inside a 250ms bucket.
func TestLivePrefillMatchesReadSpeedAndSkipsRoleFrame(t *testing.T) {
	resetLive(t)
	const promptTokens = 4819
	info := &relaycommon.RelayInfo{OriginModelName: "qwen", StartTime: time.Now().Add(-600 * time.Millisecond)}
	info.SetEstimatePromptTokens(promptTokens)
	LiveRequestStart(info)

	// The opening role-only frame must neither start TTFT nor count a token.
	LiveStreamChunk(info, `{"choices":[{"delta":{"role":"assistant","content":""},"finish_reason":null}]}`)
	live.mu.Lock()
	if req := live.active[info]; req == nil || !req.firstTokenAt.IsZero() || req.chunks != 0 {
		live.mu.Unlock()
		t.Fatalf("role-only frame counted as a token: %+v", req)
	}
	live.mu.Unlock()

	LiveStreamChunk(info, `{"choices":[{"delta":{"reasoning_content":"回答"}}]}`)
	LiveStreamChunk(info, `{"choices":[{"delta":{"content":"好"}}]}`)
	LiveStreamChunk(info, `{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":4819,"completion_tokens":2}}`)
	LiveRequestFinish(info, Sample{Model: "qwen", PromptTokens: promptTokens, OutputTokens: 2}, true)

	snap := QueryLive([]string{"qwen"})
	if snap.PrefillWindowSeconds != LiveOutputSeriesWindowSeconds {
		t.Fatalf("prefill window = %d, output window = %d, want the same", snap.PrefillWindowSeconds, LiveOutputSeriesWindowSeconds)
	}
	if snap.PrefillWindowSeconds != 1 {
		t.Fatalf("prefill window = %d, want 1s", snap.PrefillWindowSeconds)
	}
	if snap.AvgTtftMs < 580 || snap.AvgTtftMs > 700 {
		t.Fatalf("avg ttft = %v ms, want ~600", snap.AvgTtftMs)
	}
	want := round2(float64(promptTokens) * 1000 / snap.AvgTtftMs)
	if math.Abs(snap.PrefillTps-want)/want > 0.005 {
		t.Fatalf("prefill tps = %v, want ~%v (prompt/ttft)", snap.PrefillTps, want)
	}
	if snap.PromptTokens != promptTokens {
		t.Fatalf("prompt tokens in window = %d, want %d", snap.PromptTokens, promptTokens)
	}
	if snap.OutputTokens != 2 {
		t.Fatalf("output tokens = %d, want 2 (role/usage frames must not count)", snap.OutputTokens)
	}
	if snap.PrefillCount != 1 {
		t.Fatalf("prefill count = %d, want 1", snap.PrefillCount)
	}
}

// Cached prompt tokens are subtracted and the cache hit rate keeps its own 30s
// window, independent of the 1s prefill window.
func TestLivePrefillUsesUncachedTokensAndCacheWindowStays30s(t *testing.T) {
	resetLive(t)
	const promptTokens, cachedTokens = 4820, 4766
	info := &relaycommon.RelayInfo{OriginModelName: "qwen", StartTime: time.Now().Add(-600 * time.Millisecond)}
	info.SetEstimatePromptTokens(promptTokens)
	LiveRequestStart(info)
	LiveStreamChunk(info, `{"choices":[{"delta":{"content":"好"}}]}`)
	LiveRequestFinish(info, Sample{Model: "qwen", PromptTokens: promptTokens, CachedTokens: cachedTokens, OutputTokens: 1}, true)

	snap := QueryLive([]string{"qwen"})
	want := round2(float64(promptTokens-cachedTokens) * 1000 / snap.AvgTtftMs)
	if math.Abs(snap.PrefillTps-want)/want > 0.005 {
		t.Fatalf("prefill tps = %v, want ~%v (uncached tokens / ttft)", snap.PrefillTps, want)
	}
	if snap.CacheWindowSeconds != 30 {
		t.Fatalf("cache window = %d, want 30", snap.CacheWindowSeconds)
	}
	if snap.CachePromptTokens != promptTokens || snap.CacheHitTokens != cachedTokens {
		t.Fatalf("cache totals = %d/%d, want %d/%d", snap.CacheHitTokens, snap.CachePromptTokens, cachedTokens, promptTokens)
	}
	if snap.CacheHitRate < 98 {
		t.Fatalf("cache hit rate = %v, want ~98.6", snap.CacheHitRate)
	}
	// The prefill series uses the same 1s rolling window as the output series.
	lastPoints := snap.Series[len(snap.Series)-6:]
	seen := false
	for _, point := range lastPoints {
		if point.PrefillTps > 0 {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("prefill series has no pulse in the most recent points")
	}
}

// Anthropic empty frames must not start TTFT; only a non-empty delta does.
func TestLiveAnthropicEmptyFramesDoNotStartTTFT(t *testing.T) {
	resetLive(t)
	info := &relaycommon.RelayInfo{OriginModelName: "claude", StartTime: time.Now().Add(-500 * time.Millisecond)}
	info.SetEstimatePromptTokens(2000)
	LiveRequestStart(info)
	for _, frame := range []string{
		`{"type":"ping"}`,
		`{"type":"message_start","message":{"usage":{"input_tokens":2000}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`,
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":""}}`,
	} {
		LiveStreamChunk(info, frame)
	}
	live.mu.Lock()
	req := live.active[info]
	if req == nil || !req.firstTokenAt.IsZero() || req.chunks != 0 {
		live.mu.Unlock()
		t.Fatalf("Anthropic empty frame counted as first token: %+v", req)
	}
	live.mu.Unlock()

	LiveStreamChunk(info, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"hi"}}`)
	live.mu.Lock()
	if req := live.active[info]; req == nil || req.firstTokenAt.IsZero() || req.chunks != 1 {
		live.mu.Unlock()
		t.Fatalf("first real text_delta not recorded: %+v", req)
	}
	live.mu.Unlock()
	LiveRequestFinish(info, Sample{Model: "claude", PromptTokens: 2000, OutputTokens: 1}, true)
	if snap := QueryLive([]string{"claude"}); snap.AvgTtftMs < 480 || snap.AvgTtftMs > 650 {
		t.Fatalf("avg ttft = %v, want ~500ms (empty frames must not start it)", snap.AvgTtftMs)
	}
}

// A burst of frames in <200ms must read as tokens/1s, not chunks/0.2s.
func TestLiveBurstDoesNotRead600Tps(t *testing.T) {
	resetLive(t)
	info := &relaycommon.RelayInfo{OriginModelName: "minimax", StartTime: time.Now()}
	info.SetEstimatePromptTokens(100)
	LiveRequestStart(info)
	for i := 0; i < 120; i++ {
		LiveStreamChunk(info, `{"choices":[{"delta":{"content":"x"}}]}`)
	}
	snap := QueryLive([]string{"minimax"})
	if snap.OutputTps > 120.01 || snap.OutputTps < 119.9 {
		t.Fatalf("live output tps = %v, want 120 (1s window), old chunks/0.2s would read 600", snap.OutputTps)
	}
	if len(snap.Models) != 1 || snap.Models[0].LiveOutputTps != snap.OutputTps {
		t.Fatalf("per-model live output tps = %+v, want %v", snap.Models, snap.OutputTps)
	}
}

// Finish residual must be spread over [first,last], not dumped in the finish bucket.
func TestLiveFinishResidualSpreadNotDumped(t *testing.T) {
	resetLive(t)
	info := &relaycommon.RelayInfo{OriginModelName: "minimax", StartTime: time.Now().Add(-3 * time.Second)}
	info.SetEstimatePromptTokens(100)
	LiveRequestStart(info)
	LiveStreamChunk(info, `{"choices":[{"delta":{"content":"x"}}]}`)
	// Pretend generation ran 2.0s..1.5s ago (500ms interval), finish now.
	live.mu.Lock()
	req := live.active[info]
	req.firstTokenAt = time.Now().Add(-2 * time.Second)
	req.lastTokenAt = time.Now().Add(-1500 * time.Millisecond)
	live.mu.Unlock()
	LiveRequestFinish(info, Sample{Model: "minimax", PromptTokens: 100, OutputTokens: 101}, true)
	snap := QueryLive([]string{"minimax"})
	if snap.OutputTokens != 101 {
		t.Fatalf("output tokens in 60s = %d, want 101 (1 chunk + 100 residual)", snap.OutputTokens)
	}
	endSlot := slotOf(time.Now().UnixMilli())
	live.mu.Lock()
	cur := live.overall.get(endSlot)
	got := int64(0)
	if cur != nil {
		got = cur.outTokens
	}
	live.mu.Unlock()
	if got > 1 {
		t.Fatalf("finish bucket outTokens = %d, want <=1 (only the live chunk; residual must be spread over the generation interval)", got)
	}
}

func TestRecordOutputSpreadLockedDistributes(t *testing.T) {
	resetLive(t)
	base := slotOf(time.Now().UnixMilli()) - 1000
	live.mu.Lock()
	live.recordOutputSpreadLocked("m", base, base+1000, 100)
	live.mu.Unlock()
	for k := int64(0); k < 4; k++ {
		live.mu.Lock()
		b := live.overall.get(base + k*liveBucketMs)
		live.mu.Unlock()
		if b == nil || b.outTokens != 25 {
			t.Fatalf("bucket %d outTokens = %+v, want 25", k, b)
		}
	}
}

// Provisional prefill at first token, corrected at finish; cache-only kept.
func TestLiveProvisionalPrefillCorrectedAndCacheOnlyKept(t *testing.T) {
	resetLive(t)
	info := &relaycommon.RelayInfo{OriginModelName: "qwen", StartTime: time.Now().Add(-600 * time.Millisecond)}
	info.SetEstimatePromptTokens(2000)
	LiveRequestStart(info)
	LiveStreamChunk(info, `{"choices":[{"delta":{"content":"x"}}]}`)

	// Before finish: provisional estimate (2000) is already visible.
	before := QueryLive([]string{"qwen"})
	if before.PrefillTps <= 0 {
		t.Fatalf("provisional prefill tps = %v, want >0 before finish", before.PrefillTps)
	}
	if before.HasPrefillSample {
		t.Fatalf("HasPrefillSample=true before finish, want false (event not finished)")
	}

	// Real usage: all cached. Provisional slices must be removed, but a
	// cache-only event (TTFT counted) must remain.
	LiveRequestFinish(info, Sample{Model: "qwen", PromptTokens: 2000, CachedTokens: 2000, OutputTokens: 1}, true)
	snap := QueryLive([]string{"qwen"})
	if snap.PrefillTps != 0 {
		t.Fatalf("cache-only prefill tps = %v, want 0", snap.PrefillTps)
	}
	if len(snap.Models) != 1 || snap.Models[0].CompletedPrefillTps != 0 || snap.Models[0].PrefillCacheHitCount != 1 {
		t.Fatalf("model cache-only stats = %+v, want completed_prefill_tps 0 and prefill_cache_hit_count 1", snap.Models)
	}
	if snap.PromptTokens != 0 {
		t.Fatalf("recent prefill prompt tokens = %d, want 0 (provisional removed, effective=0)", snap.PromptTokens)
	}
	if !snap.HasPrefillSample || snap.PrefillCount != 1 || snap.PrefillCacheHitCount != 1 {
		t.Fatalf("has_prefill=%v count=%d cache_hit_count=%d, want true/1/1", snap.HasPrefillSample, snap.PrefillCount, snap.PrefillCacheHitCount)
	}
	if snap.CacheHitRate != 100 {
		t.Fatalf("cache hit rate = %v, want 100", snap.CacheHitRate)
	}
	if snap.AvgTtftMs < 580 || snap.AvgTtftMs > 700 {
		t.Fatalf("avg ttft = %v, want ~600 (cache-only event still counts TTFT)", snap.AvgTtftMs)
	}
}

// Provisional estimate corrected down to real effective tokens, once.
func TestLiveProvisionalCorrectedToRealEffective(t *testing.T) {
	resetLive(t)
	info := &relaycommon.RelayInfo{OriginModelName: "qwen", StartTime: time.Now().Add(-600 * time.Millisecond)}
	info.SetEstimatePromptTokens(2000)
	LiveRequestStart(info)
	LiveStreamChunk(info, `{"choices":[{"delta":{"content":"x"}}]}`)
	LiveRequestFinish(info, Sample{Model: "qwen", PromptTokens: 1500, CachedTokens: 500, OutputTokens: 1}, true)
	snap := QueryLive([]string{"qwen"})
	if snap.PromptTokens != 1000 {
		t.Fatalf("recent prefill prompt tokens = %d, want 1000 (real effective, not estimate 2000)", snap.PromptTokens)
	}
	if snap.PrefillCount != 1 {
		t.Fatalf("prefill count = %d, want 1 (provisional must not double-count the event)", snap.PrefillCount)
	}
	want := round2(1000 * 1000 / snap.AvgTtftMs)
	if math.Abs(snap.PrefillTps-want)/want > 0.01 {
		t.Fatalf("prefill tps = %v, want ~%v", snap.PrefillTps, want)
	}
}

// Headline prefill_tps must equal the last series point (same 1s window).
func TestLiveHeadlinePrefillMatchesSeriesLastPoint(t *testing.T) {
	resetLive(t)
	info := &relaycommon.RelayInfo{OriginModelName: "qwen", StartTime: time.Now().Add(-600 * time.Millisecond)}
	info.SetEstimatePromptTokens(3000)
	LiveRequestStart(info)
	LiveStreamChunk(info, `{"choices":[{"delta":{"content":"x"}}]}`)
	LiveRequestFinish(info, Sample{Model: "qwen", PromptTokens: 3000, OutputTokens: 1}, true)
	snap := QueryLive([]string{"qwen"})
	if len(snap.Series) == 0 {
		t.Fatal("empty series")
	}
	last := snap.Series[len(snap.Series)-1]
	if math.Abs(snap.PrefillTps-last.PrefillTps) > 0.011 {
		t.Fatalf("headline prefill_tps=%v vs last series point=%v, want equal (1s window)", snap.PrefillTps, last.PrefillTps)
	}
	if snap.PrefillRecentWindow != 60 {
		t.Fatalf("prefill_recent_window_seconds = %d, want 60 (completed_* fallback window)", snap.PrefillRecentWindow)
	}
}
