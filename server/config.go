package main

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// 后端契约常量：数值的唯一事实源。改动须同步前端 src/config.ts 的对应常量
// （80 字上限、limit 默认值等双端契约常量无法跨语言共享，两处各一份，docs/ARCHITECTURE.md 已注明）。

const (
	// defaultPort 服务监听端口（默认 3078；docker-compose/Dockerfile 的部署端口描述部署形态，不在此收敛）。
	defaultPort = "3078"
	// defaultLimit / maxLimit 分页默认与上限（前端 PAGE_SIZE 同步）。
	defaultLimit = 10
	maxLimit     = 50
	// maxQueryRunes 查询串 rune 上限（前端 MAX_QUERY_LENGTH 同步，App.tsx maxLength 同值）。
	maxQueryRunes = 80
	// rateCapacity / rateInterval 限流令牌桶的默认参数。
	//
	// 2026-11-28 从 60/1s 放宽到 600/100ms（突发 10 倍、稳态 10 倍）。
	// 理由：原值在真实使用中过紧——一次搜索加翻页、加上浏览器并发预取，
	// 正常用户几分钟内就能摸到上限；而本服务的限流目标是「延缓脚本枚举」，
	// 不是「限制正常查询」。放宽后单个用户约 10 次/秒持续可用，
	// 仍远低于脚本全量枚举所需的速度（数百次请求拉完 7088 人）。
	//
	// 这两个值都是**默认值**，部署可用 FMC_RATE_LIMIT_CAPACITY /
	// FMC_RATE_LIMIT_INTERVAL_MS 覆盖，无需重新构建镜像。
	// 若要收紧回去，把环境变量设成 60 与 1000 即可恢复旧行为。
	rateCapacity = 600
	rateInterval = 100 * time.Millisecond
	// assetCacheMaxAge 静态资源长缓存头（构建产物哈希命名，immutable）。
	assetCacheMaxAge = "public, max-age=31536000, immutable"
)

// rateLimitFromEnv 从环境变量读取限流参数，供装配点注入：
// FMC_RATE_LIMIT_CAPACITY 令牌桶容量，默认 rateCapacity；
// FMC_RATE_LIMIT_INTERVAL_MS 补充一个令牌所需的毫秒数，默认 rateInterval。
// 环境变量化从 1.0.0-beta.2 起提供：反代共享桶场景（所有经 Nginx 进来的请求
// RemoteAddr 均为 127.0.0.1，全校共用一个桶）下，运维在 compose 设置环境变量
// 即可放宽，无需重新构建镜像。解析失败或非正数时回退默认值，保证部署误配时
// 服务不崩、行为可预期。
func rateLimitFromEnv() (float64, time.Duration) {
	capacity := float64(rateCapacity)
	if v := os.Getenv("FMC_RATE_LIMIT_CAPACITY"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			capacity = float64(n)
		}
	}
	interval := rateInterval
	if v := os.Getenv("FMC_RATE_LIMIT_INTERVAL_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			interval = time.Duration(n) * time.Millisecond
		}
	}
	return capacity, interval
}

// trustProxyHeaders 是否信任反代转发头（CF-Connecting-IP / X-Real-IP /
// X-Forwarded-For）取真实客户端 IP。反代部署（Nginx / Cloudflare 前置）下所有
// 到达应用的请求 RemoteAddr 都是回环地址，全校共用一个限流桶；开启后按回环来源
// 加转发头取真实 IP，使每个用户独立限流。默认关闭：直连或未正确配置反代时信任
// 转发头会被伪造绕过限流。仅当「连接来自回环」这一前提成立时才读取转发头，
// 由 clientIPFromRequest 执行。
var trustProxyHeaders = envBool("FMC_TRUST_PROXY_HEADERS")

// envBool 解析布尔环境变量：1/true/yes/on 为真，其余为假（含空）。
func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
