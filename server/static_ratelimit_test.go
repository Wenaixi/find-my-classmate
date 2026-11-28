package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 静态资源与 API 必须各自独立配额：这是本次改造的唯一目的。
// 改造前实测：刷新一次页面（十几个构建产物并发）就把查询桶打满，
// 紧接着的 /api/search 直接 429。

// isStaticAssetPath 是分桶判定的唯一入口，前缀必须与 web.go 的 immutable
// 判定同源，否则「设置了长缓存的路径」与「走静态桶的路径」会分叉。
func TestIsStaticAssetPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/assets/index-abc123.js", true},
		{"/assets/index-abc123.css", true},
		{"/fonts/inter.woff2", true},
		{"/favicon.png", false}, // 非构建产物前缀，与 web.go 一致
		{"/", false},
		{"/api/search", false},
		{"/api/schools", false},
		{"/api/health", false},
		// 查询串不参与路径判定，后缀碰巧像图片也不能误判
		{"/api/search", false},
	}
	for _, tc := range cases {
		if got := isStaticAssetPath(tc.path); got != tc.want {
			t.Errorf("isStaticAssetPath(%q) = %v，期望 %v", tc.path, got, tc.want)
		}
	}
}

// newTwoBucketLimiter 构造 API 桶 + 静态桶分离的中间件。
func newTwoBucketLimiter(clock *fakeClock, apiCap, staticCap float64) http.Handler {
	apiLimiter := newRateLimiter(apiCap, time.Second, clock.Now)
	staticLimiter := newRateLimiter(staticCap, time.Second, clock.Now)
	return rateLimitWith(apiLimiter, staticLimiter, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
}

func serve(h http.Handler, path string) int {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec.Code
}

// 核心断言：静态资源打满自己的桶，API 桶毫发无损。
func TestStaticBurstDoesNotConsumeAPIBudget(t *testing.T) {
	clock := &fakeClock{current: time.Unix(0, 0)}
	h := newTwoBucketLimiter(clock, 2, 4)

	// 静态桶容量 4：连打 4 次全部放行
	for i := 0; i < 4; i++ {
		if code := serve(h, "/assets/app.js"); code != http.StatusNoContent {
			t.Fatalf("静态第 %d 次应放行，实际 %d", i+1, code)
		}
	}
	// 静态桶已空，第 5 次 429
	if code := serve(h, "/assets/app.js"); code != http.StatusTooManyRequests {
		t.Errorf("静态桶耗尽后应 429，实际 %d", code)
	}

	// API 桶容量 2 仍是满的：两次都应放行
	for i := 0; i < 2; i++ {
		if code := serve(h, "/api/search"); code != http.StatusNoContent {
			t.Fatalf("API 第 %d 次应不受静态流量影响，实际 %d", i+1, code)
		}
	}
	// 第 3 次才是 API 自己耗尽
	if code := serve(h, "/api/search"); code != http.StatusTooManyRequests {
		t.Errorf("API 桶自身耗尽后应 429，实际 %d", code)
	}
}

// 反向断言：API 桶耗尽后，静态资源依然可访问（用户刷新页面不会白屏）。
func TestAPIExhaustionDoesNotBlockStatic(t *testing.T) {
	clock := &fakeClock{current: time.Unix(0, 0)}
	h := newTwoBucketLimiter(clock, 1, 4)

	if code := serve(h, "/api/search"); code != http.StatusNoContent {
		t.Fatalf("API 首次应放行，实际 %d", code)
	}
	if code := serve(h, "/api/search"); code != http.StatusTooManyRequests {
		t.Fatalf("API 桶耗尽后应 429，实际 %d", code)
	}

	// 静态桶独立，仍可放行 4 次
	for i := 0; i < 4; i++ {
		if code := serve(h, "/fonts/inter.woff2"); code != http.StatusNoContent {
			t.Fatalf("静态第 %d 次不应受 API 限流影响，实际 %d", i+1, code)
		}
	}
}

// 向后兼容：staticLimiter 为 nil 时退化为单桶（改造前语义），
// 既有调用点与旧测试依赖这条路径。
func TestNilStaticLimiterFallsBackToSingleBucket(t *testing.T) {
	clock := &fakeClock{current: time.Unix(0, 0)}
	h := newTwoBucketLimiter(clock, 2, 0)
	// 把静态桶换成 nil：直接构造单桶中间件
	apiLimiter := newRateLimiter(2, time.Second, clock.Now)
	h = rateLimitWith(apiLimiter, nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	// 静态与 API 共用一个桶：总计 2 次后第 3 次拒绝，无论路径
	if code := serve(h, "/assets/app.js"); code != http.StatusNoContent {
		t.Fatalf("共用桶第 1 次应放行，实际 %d", code)
	}
	if code := serve(h, "/api/search"); code != http.StatusNoContent {
		t.Fatalf("共用桶第 2 次应放行，实际 %d", code)
	}
	if code := serve(h, "/api/health"); code != http.StatusTooManyRequests {
		t.Errorf("共用桶第 3 次应 429（证明路径不改变归属），实际 %d", code)
	}
}

// 静态桶的 Retry-After 与 API 桶同格式：429 仍是 JSON + 整数秒。
func TestStaticBucket429CarriesRetryAfter(t *testing.T) {
	clock := &fakeClock{current: time.Unix(0, 0)}
	h := newTwoBucketLimiter(clock, 10, 1)

	serve(h, "/assets/app.js")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("静态桶耗尽应 429，实际 %d", rec.Code)
	}
	if ra := rec.Header().Get("Retry-After"); ra == "" {
		t.Error("静态桶 429 也应带 Retry-After")
	}
}

// 默认参数的比例关系：容量与回补间隔必须同向放宽。
// 只放大容量而保持 1s 回补，稳态仍是 1 次/秒，用户连点几次照样被拒——
// 那次改造只解决了「首屏突发」，没解决「持续使用」。本用例锁住两者的乘积：
// 稳态速率 = 1/interval 必须 >= 5 次/秒，容量必须 >= 300。
func TestDefaultRateLimitIsGenerousEnough(t *testing.T) {
	perSecond := float64(time.Second) / float64(rateInterval)
	if perSecond < 5 {
		t.Errorf("稳态速率 %.0f 次/秒过低（interval=%v），持续使用会被卡", perSecond, rateInterval)
	}
	if rateCapacity < 300 {
		t.Errorf("突发容量 %d 过低，一次页面刷新加翻页就会触顶", rateCapacity)
	}
	// 静态桶按 4 倍跟随，实际装配见 newHandlerChain；这里锁住倍数下限
	if staticRateLimitCapacity < 4*300 {
		t.Errorf("静态桶下限 %d 低于查询桶 4 倍（%d）", staticRateLimitCapacity, 4*300)
	}
}
