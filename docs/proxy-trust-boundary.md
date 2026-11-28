# 反代信任边界（Proxy Trust Boundary）

本文档记录 FindMyClassmate 在反向代理（Cloudflare + Nginx）部署形态下的客户端 IP 信任边界与完整性防线。它是 `FMC_TRUST_PROXY_HEADERS` 功能（应用层回环门 + 部署层改写）的可审计描述：**任何部署此功能的实例必须同时满足本文档的应用层与部署层两层约束**。

## 1. 威胁模型

反代场景下，到达应用的请求 `RemoteAddr` 恒为回环/网桥地址（本部署为 Nginx 从 `127.0.0.1` 回源），应用无法从 TCP 层区分来源。若应用无条件信任转发头（`CF-Connecting-IP` / `X-Real-IP` / `X-Forwarded-For`），直连源站 443（绕过 Cloudflare）的攻击者可以携带任意伪造值，使限流键随伪造 IP 变换（换头即换桶），限流完全失效，进而全量枚举名单。

实测（2026-11-17，首尔）：修复前直连 `443` + `CF-Connecting-IP: 203.0.113.99`，应用访问日志出现 `203.0.*.*`（伪造值被采信）。

## 2. 应用层边界（代码内，`server/ip.go`）

- `FMC_TRUST_PROXY_HEADERS` 默认关闭：不信任任何转发头，限流键取 `RemoteAddr`。
- 开启时仅当 `RemoteAddr` 是回环（`127.0.0.0/8`、`::1`，即本地反代唯一入口）才读取转发头：`CF-Connecting-IP → X-Real-IP → X-Forwarded-For 首值`，每个候选经 `net.ParseIP` 校验，非法即回退；全无效回退 `RemoteAddr`。
- 非回环来源一律忽略转发头回退 `RemoteAddr`（直连来源无法让 RemoteAddr 成为回环）。
- 实现：`clientIPFromRequest`（限流键与访问日志脱敏共用）。

应用层回环门**不能单独成立**：它只证明连接来自本机反代，不证明转发头是反代写的。转发头可信度由部署层保证。

## 3. 部署层防线（首尔现状）

> 本节在 2026-11-28 重构过一次，请勿按 11-17 的旧形态重建。
> 11-17 的原始方案是「网络层只放 Cloudflare 回源」（ufw 仅 CF 段 + stream `deny all` + 站点覆盖透传头）。该方案在 11-28 被主人明确要求取消，原因是它让域名无法脱离 Cloudflare 直连。取而代之的是**不设来源白名单、但严格鉴定真实 IP** 的信任链。

| 层 | 配置 | 位置 |
|---|---|---|
| ① ufw | 443/tcp `ALLOW Anywhere`；80/22 同为 Anywhere。**不再有 Cloudflare 段白名单** | `ufw status` |
| ② nginx stream | 443 `listen` 启用 `proxy_protocol on`，把 TCP 握手的真实来源写入连接元数据；`stream-cf-allow.conf` 的 `include` 已注释（文件保留，可随时翻案） | `/etc/nginx/nginx.conf` stream 块 |
| ③ 来源鉴定 | `geo $cf_source` 判定 TCP 来源是否真在 Cloudflare 网段；`map $cf_source $client_ip` 仅对判为 CF 的来源采信 `$http_cf_connecting_ip`，其余一律用 `$remote_addr` | `/etc/nginx/conf.d/proxy-protocol-trust.conf` |
| ④ 站点层 | 三个 10443 监听统一 `listen 127.0.0.1:10443 ssl proxy_protocol` + `real_ip_header proxy_protocol`；转发头统一用 `$client_ip` | `/etc/nginx/sites-available/{find,api,maibot}.wenxi.dev` |

**为什么这比白名单更可靠**：白名单只回答「谁可以进门」，PROXY protocol 回答「进来的是谁」。前者一旦关闭 Cloudflare 就断网，后者在任何来源下都能拿到不可伪造的真实地址；Cloudflare 用户仍能拿到 CF 传递的真实客户端 IP（因为只有真在 CF 网段的来源才被允许采信该头）。

**实测验收（2026-11-28）**：本机绕过代理直连源站返 200（改造前 21 秒超时），应用记真实出口 `218.66.*.*`；经 CF 访问返 200，应用记真实客户端 `52.221.*.*`（非 CF 节点 IP）；直连并伪造 `CF-Connecting-IP: 9.9.9.9` 被识破，应用记真实连接来源 `127.0.*.*`。

**PROXY protocol 的连带约束**：
- stream 层原 `ssh-debain001.wenxi.dev -> 127.0.0.1:22` 的 SNI 分流与 PROXY 头不兼容（sshd 不认），已注释；历史日志访问 0 次。
- **直接连接 10443 而不带 PROXY 头会握手失败**，本机调试一律走 443 而非 10443。
- 配置备份：`/root/acl-off-20261128_000532/`（门禁拆除前）、`/root/proxyproto-20261128_004619/`（信任链改造前）。

## 4. 验证命令

```bash
# 正向：经 CF 访问，应用日志应显示真实客户端 IP 脱敏（如 218.66.*.*），而非 CF 节点 IP
curl -s https://find.wenxi.dev/api/schools
docker logs findmyclassmate | grep "GET /api/schools" | tail -2

# 反向：直连源站并伪造 CF 头，应用日志必须记真实连接来源（127.0.*.*），伪造值不得被采信
curl -sk --resolve find.wenxi.dev:443:101.33.78.136 \
  -H "CF-Connecting-IP: 9.9.9.9" https://find.wenxi.dev/api/schools
docker logs findmyclassmate | grep "GET /api/schools" | tail -1   # 期望 127.0.*.*，不是 9.9.*.*

# 直连可用性：绕过代理直接打源站，应 200（白名单时代这里会超时）
curl -s --noproxy '*' --resolve find.wenxi.dev:443:101.33.78.136 https://find.wenxi.dev/api/health
```

## 5. Cloudflare 网段变更运维

信任链依赖 Cloudflare 官方网段表，需定期同步（或接入 cron）：

```bash
curl -s https://www.cloudflare.com/ips-v4 -o /tmp/cf4.txt
curl -s https://www.cloudflare.com/ips-v6 -o /tmp/cf6.txt
# 重新生成 /etc/nginx/conf.d/proxy-protocol-trust.conf 的 geo 段（每段一行 "    <段> 1;"）
# 注意：每条必须独立成行且文件以换行结尾，否则相邻两条会粘连成一条无效规则（首版即踩此坑）
nginx -t && systemctl reload nginx
```

**网段过期的影响有界**：新网段未被收录时，这些来源会被判为非 CF，转发头不被采信、退回真实 TCP 来源。可用性不受影响，只是拿不到精确客户端 IP（多个用户可能并到一个桶）。

## 6. 应用层与部署层的关系

- 部署层（第 2、3 节）负责「拿到不可伪造的真实来源」，应用层回环门负责「只在来源可信时才读转发头」。
- 应用层回环门是第二道校验：即使部署层被误配置，非回环来源的伪造头仍会被应用拒绝。
- 两层叠加才是完整防线；只部署其一不构成「双层防线」。

## 7. 与限流分桶的关系

限流的**真实客户端 IP 归因**依赖本文档的全部机制；限流的**配额划分**则是另一件事，见 README「部署安全边界」里的静态资源独立配额条目。两者共同决定「一个用户能打多少请求」，但改动时互不牵连——改信任链不动桶参数，改桶参数不动信任链。