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
