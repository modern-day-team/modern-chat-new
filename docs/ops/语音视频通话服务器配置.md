# 语音 / 视频通话服务器配置

本页说明如何部署 **TURN（语音通话中转）** 与 **SFU（视频通话转发）** 服务器，以及需要放行的端口。主站只负责下发 TURN 凭据与 SFU 房间令牌，媒体流不经过主站。

> 部署完成后，请到主站后台「系统设置 → 语音 / 视频通话配置」填写地址，并**在通话服务器上放行对应端口**，否则客户端无法中转/连接。

---

## 1. 需要的端口一览

| 用途 | 协议 | 端口 | 说明 |
|---|---|---|---|
| TURN / STUN | TCP + UDP | `3478` | 语音通话凭据与中继（coturn 监听端口） |
| TURN 中继 | UDP | `49152:49200` | 中继分配端口段（`min-port` / `max-port`） |
| TURN over TLS（可选） | TCP | `5349` | 需要 TLS 证书时启用 |
| SFU 信令 | TCP | `8080` | 视频通话 SFU 的 WebSocket 端口（示例，可改） |
| SFU ICE 媒体 | UDP | `50200-50300` | SFU 的 ICE 候选端口段（需与启动参数一致） |
| 语音网关 | TCP | `8099` | 签发 TURN 临时凭据的网关（可只监听内网 / 走反代） |
| HTTPS 反代（可选） | TCP | `443` | 通过域名反代 `voice.example.com` → 8099、`video.example.com` → 8080 |

> 若只走 DNS / 反向代理，主站配置的地址可以写成 `https://voice.example.com`、`wss://video.example.com/websocket`。

---

## 2. 部署 TURN（coturn，语音通话）

### 2.1 安装

```bash
apt-get update && apt-get install -y coturn
systemctl enable --now coturn
```

### 2.2 配置 `/etc/turnserver.conf`

```ini
listening-port=3478
min-port=49152
max-port=49200
external-ip=你的公网IP
listed-ip=你的公网IP
fingerprint
lt-cred-mech
realm=你的域名或公网IP
use-auth-secret
static-auth-secret=与网关相同的共享密钥
no-cli
no-tlsv1
no-tlsv1_1
log-file=/var/log/turnserver.log
simple-log
```

- `static-auth-secret` 必须与语音网关的 `TURN_SECRET` 一致（本方案用 `use-auth-secret` 动态签发凭据，**不需要为每个用户建账号**）。
- 用户名格式为 `<过期时间戳>:<用户名>`，密码为 `HMAC-SHA1(TURN_SECRET, 用户名)` 的 Base64。

### 2.3 放行端口

```bash
ufw allow 3478/tcp
ufw allow 3478/udp
ufw allow 49152:49200/udp
```

### 2.4 检查

```bash
systemctl status coturn
ss -lntup | grep 3478
```

---

## 3. 语音凭据网关（voice-gw，可选）

如果主站直接配置静态 TURN 凭据（后台「TURN 地址 / 用户名 / 密码」），可以跳过本步；推荐用网关为每个登录用户签发短期凭据。

- 监听 `8099`，提供 `GET /health` 与 `POST /issue`。
- `POST /issue` 需带 `X-Voice-Sign`（`HMAC-SHA256(API_SECRET, body)` 的十六进制），返回：

```json
{
  "username": "1798715164:xmh",
  "credential": "base64(HMAC-SHA1(TURN_SECRET, username))",
  "expiresAt": 1798715164,
  "urls": ["turn:你的公网IP:3478?transport=udp", "turn:你的公网IP:3478?transport=tcp"],
  "stunUrls": ["stun:你的公网IP:3478"]
}
```

- 后台「语音网关地址」填 `https://voice.example.com`（或 `http://IP:8099`），「共享密钥」填 `API_SECRET`。
- 放行 `8099/tcp`（若走域名反代，则放行 `443/tcp`）。

---

## 4. 部署 SFU（Pion sfu-ws，视频通话）

### 4.1 示例程序

仓库外的 SFU 服务（Pion `sfu-ws` 示例改造）监听 `:8080`，协议为 WebSocket：

1. 客户端连 `wss://video.example.com/websocket?token=<房间令牌>`；
2. 服务端校验令牌（HMAC 签名 + 过期时间），无效直接 `401`；
3. 校验通过后按 `room` 隔离：同一房间内的连接互相收发音视频轨；
4. SFU 主动下发 `offer`，客户端回 `answer`，双向转发 ICE candidate。

### 4.2 启动参数与 ICE 端口

- ICE 端口段必须固定并放行：`SetEphemeralUDPPortRange(50200, 50300)`（示例）；
- `SetNAT1To1IPs([]string{公网IP}, ICECandidateTypeHost)`，让 SFU 公布的候选地址是公网地址；
- ICEServers 至少要带 `stun:你的公网IP:3478`（视频不通 P2P 时回落到 TURN）。

### 4.3 放行端口

```bash
ufw allow 8080/tcp
ufw allow 50200:50300/udp
```

> 若用 Nginx 反代 WebSocket，需在 `location /websocket` 上设置
> `proxy_http_version 1.1; proxy_set_header Upgrade $http_upgrade; proxy_set_header Connection "upgrade";`
> 并延长 `proxy_read_timeout`（建议 ≥ 300s）。反代只处理信令，媒体走 UDP 端口段，仍需放行。

### 4.4 令牌密钥

SFU 服务端与主站必须共用同一个签名密钥（主站的 `JWT_SECRET`）；主站在通话接听时签发短期 `call.sfu` 令牌，前端拼到 SFU 地址的 `?token=` 上。

### 4.5 后台配置

- 系统设置 → 语音 / 视频通话配置 → 「视频通话 SFU 地址」填 `wss://video.example.com/websocket`；
- 「STUN 服务器」填 `stun:你的公网IP:3478`（可多个，前端会测速选最快）；
- 「强制语音通话全部走中继」按需开启（测试 / 受限网络）。

---

## 5. 防火墙与常见问题

**所有端口都建议在系统防火墙（ufw / firewalld / 云安全组）放行，并确认云厂商安全组也已放行。**

```bash
# ufw
ufw allow 3478/tcp && ufw allow 3478/udp
ufw allow 49152:49200/udp
ufw allow 50200:50300/udp
ufw allow 8080/tcp
ufw allow 8099/tcp
ufw reload
```

```bash
# firewalld
firewall-cmd --permanent --add-port=3478/tcp --add-port=3478/udp
firewall-cmd --permanent --add-port=49152:49200/udp
firewall-cmd --permanent --add-port=50200-50300/udp
firewall-cmd --permanent --add-port=8080/tcp --add-port=8099/tcp
firewall-cmd --reload
```

| 现象 | 排查 |
|---|---|
| 语音通话一直「连接中」 | 检查 3478 TCP/UDP 与 49152:49200/udp 是否放行；确认 `static-auth-secret` 与网关 `TURN_SECRET` 一致；`coturn` 是否 `active` |
| 视频通话一闪就断 / 提示连接失败 | 检查 SFU 的 `50200-50300/udp` 是否放行；确认 SFU 启动参数里的端口段与防火墙一致；确认 `wss://` 反代 WebSocket 头配置正确 |
| 视频通话走不通且 SFU 也没放行 | SFU 未配置时可认为视频仍走 P2P / TURN；若后台填了 SFU 但端口不通，会提示「视频中转服务器连接失败」 |
| 网关签发失败 | 检查 `POST /issue` 的 `X-Voice-Sign` 签名与 `API_SECRET` 是否一致 |
| 手机 / 局域网外无法连接 | 确认 `external-ip` 与 `SetNAT1To1IPs` 填的是公网 IP，而不是内网 IP |

---

## 6. 主站需要的后台配置（汇总）

- **语音 / 视频通话开关**：开启后前端才显示通话图标；
- **STUN 服务器**：如 `stun:你的公网IP:3478`；
- **语音网关地址** / **共享密钥**（或静态 TURN 地址 + 用户名 + 密码）；
- **视频通话 SFU 地址**：`wss://video.example.com/websocket`；
- **语音通话时长 / 视频通话时长**：0 表示不限制。
