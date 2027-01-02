# 语音 / 视频通话服务器配置

本页说明如何部署 **TURN（语音通话中转，coturn）**、**SFU（视频通话转发，sfu-ws）** 与 **语音凭据网关（voice-gw）**，以及需要放行的端口。主站只负责下发 TURN 凭据与 SFU 房间令牌，媒体流不经过主站。

> **二进制来源（不要用系统 apt 安装 coturn）**：TURN / SFU / voice-gw 全部使用开源仓库 [modern-day-team/TURN_and_SFU_servers](https://github.com/modern-day-team/TURN_and_SFU_servers) 的 **GitHub Release 预编译包**（当前 `v1.0.3`）：`turnserver` 是 coturn 4.6.1 源码构建并打了 OpenSSL 3 兼容补丁的版本，`sfu-ws` 是魔改版（RTCP/NACK/PLI 关键帧转发优化），`voice-gw.pyz` 是魔改版（多线程 + 超时 + 请求体限制）。发行版的 `apt install coturn` 版本旧、行为与这里不一致，**不要用**。

> 部署完成后，请到主站后台「系统设置 → 语音 / 视频通话配置」填写地址与密钥（见 §4），并确认通话服务器端口已放行，否则客户端无法中转 / 连接。

---

## 1. 端口一览

| 用途 | 协议 | 端口 | 说明 |
|---|---|---|---|
| TURN / STUN | TCP + UDP | `3478` | coturn 监听端口 |
| TURN 中继 | UDP | `49152-49200` | 中继分配端口段（`min-port` / `max-port`，必须与防火墙一致） |
| SFU ICE 媒体 | UDP | `50200-50300` | SFU 的 ICE 候选端口段（须与 `sfu-ws` 固定端口段一致） |
| HTTPS / WSS 反代 | TCP | `80`、`443` | 配置域名时：certbot 校验（80）与 HTTPS / WSS 入口（443） |
| SFU 信令（未配置域名时） | TCP | `8080` | 默认端口，可用 `SFU_PORT` 修改；配置域名后只监听 `127.0.0.1`，不对外放行 |
| 语音网关（未配置域名时） | TCP | `8099` | 默认端口，可用 `VOICE_GW_PORT` 修改；配置域名后只监听 `127.0.0.1` 由 nginx 反代 |
| TURN over TLS（可选） | TCP | `5349` | 当前模板未配置证书，未使用 |

> 配置了域名后：主站后台填 `https://<语音域名>` 与 `wss://<视频域名>/websocket`，公网只需放行 `80/443` + TURN / SFU 的 UDP 端口。
> 未配置域名时：语音网关与 SFU 直接监听 `0.0.0.0`，主站后台填 `http://<IP>:8099` 与 `ws://<IP>:8080/websocket`；但**网页版主站是 HTTPS，浏览器禁止 HTTPS 页面连接 `ws://`，视频通话仍需要域名走 `wss://`**，不配置域名建议只用于语音 / 测试。

---

## 2. 一键安装脚本（推荐）

脚本会自动完成：环境检查 → 探测公网 IP → **GitHub 下载源与 apt 镜像源测速选最快** → 询问配置（可选域名、密钥、端口）→ 安装基础软件 → 从 Release 下载二进制并校验 SHA256（显示进度）→ 询问并放行防火墙端口 → 安装并启动 coturn / voice-gw / sfu-ws →（配置域名时）安装 nginx、申请 Let's Encrypt 证书并写 HTTPS / WSS 反代 → 输出完整结果与主站后台填写值（同时写入 `/root/mc-call-setup-summary.txt`，权限 600）。

### 2.1 用法

```bash
# 交互式（推荐）：按提示回答问题
bash install-call-server.sh

# 全部询问自动同意（未通过环境变量给域名时不配置域名）
bash install-call-server.sh -y

# 非交互：配置域名 + 自动同意全部询问（域名 A 记录必须先指到本机公网 IP）
VOICE_DOMAIN=voice.example.com VIDEO_DOMAIN=video.example.com \
  bash install-call-server.sh -y
```

脚本文件同时存放在仓库：中文版 `scripts/install-call-server.sh`，英文版 `scripts/install-call-server.en.sh`（本页底部附中文版全文）。

### 2.2 环境变量（可选，全部有默认值）

| 变量 | 默认 | 说明 |
|---|---|---|
| `TSF_VERSION` | `v1.0.3` | 从哪个 GitHub Release 下载二进制 |
| `PUBLIC_IP` | 自动探测 | 服务器公网 IP（探测失败时才询问） |
| `VOICE_DOMAIN` / `VIDEO_DOMAIN` | 空 | 语音网关 / 视频 SFU 域名；两个都非空时直接进入域名模式（仍做 DNS 校验） |
| `CERT_EMAIL` | 空 | Let's Encrypt 证书邮箱（可留空，无邮箱注册） |
| `TURN_SECRET` / `API_SECRET` / `SFU_TOKEN_SECRET` | 空（询问或自动生成） | 三个共享密钥，见 §2.4 |
| `SFU_PORT` / `VOICE_GW_PORT` | `8080` / `8099` | SFU 信令端口 / 语音网关端口 |

### 2.3 交互问题与提示

- **是否配置域名**：`是否配置域名（自动安装 nginx、申请 SSL 证书并配置 HTTPS / WSS 反向代理）? [y/N]`；选 `y` 后依次输入语音域名、视频 SFU 域名（必须不同）与证书邮箱（可留空）。
- **DNS 校验**：开始前会探测本机公网 IP，并把两个域名的 A 记录与它比对；不一致时立即中止并提示：

  > 无法申请证书，DNS未解析！脚本无法继续！请重试或暂时不配置域名！注：请勿配置CDN！！！（因为CDN会导致无法使用或认证失败！这意味着会暴露公网IP，请别忘记服务器加固，该问题由于TURN和SFU本身问题导致，与我们无关！）

- **密钥**：询问 `TURN_SECRET`（coturn ↔ voice-gw）、`API_SECRET`（主站后台「语音网关共享密钥」）、`SFU_TOKEN_SECRET`（**必须等于主站 `JWT_SECRET`**）；直接回车自动生成随机密钥（`SFU_TOKEN_SECRET` 自动生成时会在安装结束后提醒去主站对齐）。
- **端口**：询问 SFU 信令端口（默认 `8080`）与语音网关端口（默认 `8099`）。
- **防火墙**：安装前询问 `服务需要：<端口列表> 端口，要继续开启吗？[y/n]`（端口用 `；` 分隔，如 `3478/tcp；3478/udp；49152-49200/udp；50200-50300/udp；80/tcp；443/tcp`）：
  - 输入 `y`：按系统实际启用的 ufw / firewalld 逐条放行并打印规则；完成后提示「提醒：已同意执行开启脚本，若无法访问，请手动到云服务器厂商开启：<端口列表> 端口。」；
  - 输入 `n`：跳过放行并继续安装，**脚本最后**提示「请手动到云服务器厂商/服务器安全组开启：<端口列表> 端口」；
  - 加 `-y` 运行时自动按 `y` 处理。
- **镜像测速**：GitHub 下载源测试「直连 GitHub / gh-proxy 加速 / ghproxy.net 加速」，apt 源测试官方源（archive.ubuntu.com / deb.debian.org）与国内镜像（阿里云、腾讯云、清华、中科大、华为云），都打印 HTTP 状态与耗时 / 下载速度后选最快的；apt 源切换前会备份到 `/var/backups/mc-apt-sources-*.tar.gz`。
- **安全细节**：脚本开头 `umask 077`，新建的摘要 / 备份 / env 文件默认仅属主可读；密钥不打印到终端、不写入日志（只落在 `/root/mc-call-setup-summary.txt`，权限 600）；apt 换源只改主机名、保留发行版 GPG 签名校验（不使用 `trusted=yes`）。
- **固定摘要校验**：加速镜像只是传输通道，脚本内置了各版本 `SHA256SUMS` 文件与每个资产文件的**固定 SHA256 摘要**（`PINNED_SUMS_SHA256_*` / `PINNED_ASSET_SHA256_*`）。下载完成后先校验校验和文件本身是否匹配固定摘要，再按固定摘要逐个校验资产；任一不符立即中止安装，不会执行来路不明的二进制。升级客户端版本时需人工核对该版本的摘要并更新这两张表。
- **结果与排查**：每一步都打印实际命令结果（服务 `systemctl is-active`、健康检查 `/health`、SFU 无令牌握手 401、端口监听 `ss -lntup` 等）；完整日志在 `/var/log/mc-call-setup.log`，配置与密钥摘要写入 `/root/mc-call-setup-summary.txt`。

### 2.4 三个共享密钥对照

| 密钥 | 用在哪里 | 必须一致的另一端 |
|---|---|---|
| `TURN_SECRET` | coturn `static-auth-secret` ↔ `voice-gw.env` 的 `TURN_SECRET` | 本机两处，由脚本同时写入 |
| `API_SECRET` | `voice-gw.env` 的 `API_SECRET` ↔ 主站后台「语音网关共享密钥」 | 主站后台（或环境变量 `VOICE_GW_SECRET`） |
| `SFU_TOKEN_SECRET` | `sfu-ws.env` 的 `SFU_TOKEN_SECRET` ↔ 主站 `JWT_SECRET` | 主站后端 `server/.env` 的 `JWT_SECRET`（逐字节一致，否则浏览器连 SFU 直接 401） |

### 2.5 中文版脚本全文

<!-- install-script:begin -->
```bash
#!/usr/bin/env bash
# ============================================================================
# ModernChat 语音 / 视频通话服务器一键安装脚本（中文版）
#
# 从 GitHub Release（modern-day-team/TURN_and_SFU_servers）下载编译好的
# TURN（coturn 4.6.1 兼容补丁版）、SFU（sfu-ws）与语音凭据网关（voice-gw.pyz）
# 二进制，全自动完成安装、配置与启动；可选配置域名（自动申请 Let's Encrypt 证书、
# 安装 nginx 并配置 HTTPS / WSS 反向代理），并询问是否放行防火墙端口。
#
# 用法：
#   bash install-call-server.sh          交互式
#   bash install-call-server.sh -y       遇到询问自动同意（未提供域名时不配置域名）
#   VOICE_DOMAIN=voice.example.com VIDEO_DOMAIN=video.example.com \
#       bash install-call-server.sh -y   非交互：配置域名 + 自动同意全部询问
#
# 环境变量：
#   TSF_VERSION        发布版本（默认 v1.0.3）
#   PUBLIC_IP          服务器公网 IP（默认自动探测）
#   VOICE_DOMAIN       语音网关域名（可选，需已有 A 记录指向本机）
#   VIDEO_DOMAIN       视频 SFU 域名（可选，需已有 A 记录指向本机）
#   CERT_EMAIL         Let's Encrypt 证书邮箱（可选）
#   TURN_SECRET / API_SECRET / SFU_TOKEN_SECRET   预设密钥（不设则询问或自动生成）
#   SFU_PORT / VOICE_GW_PORT                      预设端口（默认 8080 / 8099）
#
# 英文版：scripts/install-call-server.en.sh
# ============================================================================
set -euo pipefail

AUTO_YES=0
for arg in "$@"; do
  case "$arg" in
    -y|--yes) AUTO_YES=1 ;;
    -h|--help)
      sed -n '2,27p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      printf '未知参数：%s（支持：-y / --yes / -h / --help）\n' "$arg" >&2
      exit 2
      ;;
  esac
done

TSF_REPO="modern-day-team/TURN_and_SFU_servers"
TSF_VERSION="${TSF_VERSION:-v1.0.3}"
TSF_BASE="https://github.com/${TSF_REPO}"

# ----------------------------------------------------------------------------
# 固定摘要（pinned digests）
#
# 下载走加速镜像时，镜像是可被替换的中转环节，所以「校验和」文件本身也必须是
# 我们写死的期望值，而不是从同一个镜像里取回来再验自己。这里按版本固定
# SHA256SUMS 文件的摘要与每个资产文件的摘要：镜像只负责传输，内容必须逐字节
# 匹配固定值，否则一律拒绝安装。
#
# 升级客户端版本时：先手工下载该版本的 SHA256SUMS 并核对来源，然后更新下面两张表。
#   sha256sum SHA256SUMS
#   sha256sum turnserver-linux-amd64 sfu-ws-linux-amd64 voice-gw.pyz
# ----------------------------------------------------------------------------
PINNED_SUMS_SHA256_v1_0_3="bf07bc35a48092018f2b33161ebede2b2be05e516225ed38f109083c6f5fc9ba"
PINNED_SUMS_SHA256_v1_0_2=""
PINNED_ASSET_SHA256_v1_0_3_amd64="687567f23d76ba7fdba22d59e55e3e9cdb9c343bf3c8293300d6a3f75f7254c9  turnserver-linux-amd64
7443bcee4e2046cf21ee625d001bcc5cf5006747e8aa42db1dfbe0132e9fff1e  sfu-ws-linux-amd64
3cca5039afbf412efae8c9d832c072a855ec44ac7bed163fdbfd76c190398c77  voice-gw.pyz"
PINNED_ASSET_SHA256_v1_0_3_arm64="e955459e04f59281d73ca4a2c504ab0283da31b776f8c095fd7752695a3c837d  turnserver-linux-arm64
455adb9958482431f38c40a9adca123ee5d21dcebd2e1259a29464c6d8453224  sfu-ws-linux-arm64
3cca5039afbf412efae8c9d832c072a855ec44ac7bed163fdbfd76c190398c77  voice-gw.pyz"

# 按版本取固定摘要；未知版本返回空（脚本据此中止，除非显式允许）
pinned_sums_sha256() {
  case "$1" in
    v1.0.3) printf '%s' "$PINNED_SUMS_SHA256_v1_0_3" ;;
    v1.0.2) printf '%s' "$PINNED_SUMS_SHA256_v1_0_2" ;;
    *) printf '' ;;
  esac
}

pinned_asset_sha256() { # pinned_asset_sha256 <版本> <架构>
  case "$1" in
    v1.0.3)
      if [ "$2" = "amd64" ]; then printf '%s' "$PINNED_ASSET_SHA256_v1_0_3_amd64"
      else printf '%s' "$PINNED_ASSET_SHA256_v1_0_3_arm64"; fi
      ;;
    *) printf '' ;;
  esac
}
LOG_FILE="${LOG_FILE:-/var/log/mc-call-setup.log}"
SUMMARY_FILE="/root/mc-call-setup-summary.txt"

# 收紧默认权限：新建的摘要 / 备份 / env 文件默认 600，避免在 chmod 之前短暂可被其他用户读取
umask 077

# ---------------- 输出与日志 ----------------
if [ -t 1 ]; then
  C_RED=$'\033[31m'; C_GRN=$'\033[32m'; C_YLW=$'\033[33m'; C_CYN=$'\033[36m'; C_RST=$'\033[0m'
else
  C_RED=''; C_GRN=''; C_YLW=''; C_CYN=''; C_RST=''
fi

mkdir -p "$(dirname "$LOG_FILE")" 2>/dev/null || true
: >>"$LOG_FILE" 2>/dev/null || true

ts() { date '+%F %T'; }
# 日志只记录步骤与结论；密钥一律不写入日志（也不回显到终端），需要时从摘要文件读取
log_raw() { printf '%s %s\n' "$(ts)" "$*" >>"$LOG_FILE" 2>/dev/null || true; }
step() { printf '\n%s==> %s%s\n' "$C_CYN" "$*" "$C_RST"; log_raw "[STEP] $*"; }
info() { printf '    %s\n' "$*"; log_raw "[INFO] $*"; }
ok()   { printf '%s  [OK]%s %s\n' "$C_GRN" "$C_RST" "$*"; log_raw "[OK] $*"; }
warn() { printf '%s  [WARN]%s %s\n' "$C_YLW" "$C_RST" "$*" >&2; log_raw "[WARN] $*"; }
err()  { printf '%s  [FAIL]%s %s\n' "$C_RED" "$C_RST" "$*" >&2; log_raw "[FAIL] $*"; }
die()  { err "$*"; err "安装中止。完整日志：$LOG_FILE"; exit 1; }

trap 'rc=$?; if [ "$rc" -ne 0 ]; then printf "\n%s  [FAIL]%s 第 %s 行命令执行失败（退出码 %s），完整日志：%s\n" "$C_RED" "$C_RST" "$LINENO" "$rc" "$LOG_FILE" >&2; fi' ERR

# ---------------- 交互输入 ----------------
ask() { # ask <提示> <默认值>：输出用户输入（空则默认）；-y 时直接用默认值
  local prompt="$1" def="${2:-}" ans=""
  if [ "$AUTO_YES" = "1" ]; then
    printf '%s\n' "$def"
    return 0
  fi
  printf '%s' "$prompt" > /dev/tty
  IFS= read -r ans < /dev/tty || ans=""
  [ -z "$ans" ] && ans="$def"
  printf '%s\n' "$ans"
}

confirm() { # confirm <提示> <默认 y|n>：同意返回 0，拒绝返回 1
  local prompt="$1" def="${2:-n}" ans=""
  if [ "$AUTO_YES" = "1" ]; then
    printf '%s%s（-y：自动同意「%s」）\n' "$prompt" "$def" "$def"
    log_raw "[PROMPT] $prompt -> $def (auto -y)"
    [ "$def" = "y" ] && return 0 || return 1
  fi
  printf '%s' "$prompt" > /dev/tty
  IFS= read -r ans < /dev/tty || ans=""
  ans="${ans:-$def}"
  log_raw "[PROMPT] $prompt -> $ans"
  case "$ans" in [yY]*) return 0 ;; *) return 1 ;; esac
}

# ---------------- 1. 环境检查 ----------------
if [ "$(id -u)" != "0" ]; then
  die "请使用 root 身份运行本脚本（例如：sudo bash $0）"
fi

step "1/10 环境检查"
command -v apt-get >/dev/null 2>&1 || die "未找到 apt-get：本脚本仅支持 Debian / Ubuntu 系 Linux"
[ -r /etc/os-release ] || die "无法读取 /etc/os-release，无法识别系统"
# shellcheck disable=SC1091
. /etc/os-release
DISTRO_ID="${ID:-}"
CODENAME="${VERSION_CODENAME:-}"
case "$DISTRO_ID" in
  ubuntu|debian) ;;
  *) die "当前系统 ID=${DISTRO_ID}，本脚本仅支持 Debian / Ubuntu" ;;
esac
[ -n "$CODENAME" ] || die "无法从 /etc/os-release 读取 VERSION_CODENAME"
info "系统：${PRETTY_NAME:-$DISTRO_ID $CODENAME}（ID=$DISTRO_ID，codename=$CODENAME）"

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) die "不支持的 CPU 架构：$(uname -m)（仅提供 amd64 / arm64 二进制）" ;;
esac
info "架构：$(uname -m) → 使用 ${ARCH} 二进制"

command -v systemctl >/dev/null 2>&1 || die "未找到 systemctl：本脚本需要 systemd"
if ! command -v curl >/dev/null 2>&1; then
  info "系统缺少 curl，先用系统默认 apt 源安装 curl …"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update || die "apt-get update 失败，请检查网络与 /etc/apt/sources.list"
  apt-get install -y --no-install-recommends curl ca-certificates || die "安装 curl 失败"
fi
ok "基础环境检查通过"

# ---------------- 2. 探测公网 IP ----------------
step "2/10 探测服务器公网 IP"
detect_public_ip() {
  local u v
  for u in "https://api.ipify.org" "https://ipv4.icanhazip.com" "https://ifconfig.me/ip" "https://ipinfo.io/ip"; do
    v="$(curl -4 -fsS --max-time 6 "$u" 2>/dev/null | tr -d '[:space:]' || true)"
    if printf '%s' "$v" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$'; then
      printf '%s' "$v"
      return 0
    fi
  done
  return 1
}

PUBLIC_IP="${PUBLIC_IP:-}"
if [ -z "$PUBLIC_IP" ]; then
  PUBLIC_IP="$(detect_public_ip || true)"
  if [ -z "$PUBLIC_IP" ]; then
    warn "自动探测公网 IP 失败（可能无法访问外网探测站点）"
    PUBLIC_IP="$(ask '请手动输入本机公网 IP：' '')"
  fi
fi
printf '%s' "$PUBLIC_IP" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$' || die "公网 IP 不合法：$PUBLIC_IP"
ok "公网 IP：$PUBLIC_IP"

# ---------------- 3. 镜像源测速 ----------------
step "3/10 测试镜像源并选择最快线路（GitHub 下载源 + apt 源）"

# 3.1 GitHub（Release 下载）镜像：前缀形式，直连为空前缀
GH_MIRROR_NAMES=( "直连 GitHub" "gh-proxy 加速" "ghproxy.net 加速" )
GH_MIRROR_PREFIXES=( "" "https://gh-proxy.com/" "https://ghproxy.net/" )
PROBE_PATH="/releases/download/${TSF_VERSION}/voice-gw.pyz"

probe_http() { # probe_http <url>：输出 "<http_code> <time_total>"
  local out
  out="$(curl -sS -L -o /dev/null --max-time 8 -w '%{http_code} %{time_total}' "$1" 2>/dev/null || true)"
  printf '%s' "${out:-000 9.999}"
}

GH_SCORES=()
for i in "${!GH_MIRROR_PREFIXES[@]}"; do
  url="${GH_MIRROR_PREFIXES[$i]}${TSF_BASE}${PROBE_PATH}"
  read -r code t <<<"$(probe_http "$url")"
  if [ "$code" = "200" ]; then
    info "GitHub 镜像 ${GH_MIRROR_NAMES[$i]}：HTTP $code，耗时 ${t}s ✓"
    GH_SCORES+=( "$(printf '%s %s' "$t" "$i")" )
  else
    info "GitHub 镜像 ${GH_MIRROR_NAMES[$i]}：HTTP $code（不可用）"
  fi
done
[ "${#GH_SCORES[@]}" -gt 0 ] || die "所有 GitHub 下载源都不可用，请检查服务器网络后重试"

GH_ORDER=()
while read -r _t idx; do GH_ORDER+=("$idx"); done < <(printf '%s\n' "${GH_SCORES[@]}" | sort -n)
BEST_GH_IDX="${GH_ORDER[0]}"
BEST_GH_TIME="$(printf '%s\n' "${GH_SCORES[@]}" | sort -n | head -n1 | awk '{print $1}')"
ok "GitHub 下载源选择：${GH_MIRROR_NAMES[$BEST_GH_IDX]}（耗时 ${BEST_GH_TIME}s）"

# 3.2 apt 镜像测速（用 Release 文件测下载速度，选最快的）
if [ "$DISTRO_ID" = "ubuntu" ]; then
  APT_CANDIDATES=( "archive.ubuntu.com" "mirrors.aliyun.com" "mirrors.cloud.tencent.com" "mirrors.tuna.tsinghua.edu.cn" "mirrors.ustc.edu.cn" "mirrors.huaweicloud.com" )
  APT_PATH="ubuntu"
else
  APT_CANDIDATES=( "deb.debian.org" "mirrors.aliyun.com" "mirrors.cloud.tencent.com" "mirrors.tuna.tsinghua.edu.cn" "mirrors.ustc.edu.cn" "mirrors.huaweicloud.com" )
  APT_PATH="debian"
fi

APT_SCORES=()
for host in "${APT_CANDIDATES[@]}"; do
  url="https://${host}/${APT_PATH}/dists/${CODENAME}/Release"
  out="$(curl -sS -L -o /dev/null --max-time 8 -w '%{http_code} %{speed_download}' "$url" 2>/dev/null || true)"
  read -r code speed <<<"${out:-000 0}"
  if [ "$code" = "200" ] && [ "${speed:-0}" != "0" ]; then
    kbps=$(( speed / 1024 ))
    info "apt 镜像 ${host}：HTTP $code，下载速度 ${kbps} KB/s ✓"
    APT_SCORES+=( "$(printf '%s %s' "$speed" "$host")" )
  else
    info "apt 镜像 ${host}：HTTP $code（不可用）"
  fi
done

APT_HOST=""
if [ "${#APT_SCORES[@]}" -gt 0 ]; then
  APT_HOST="$(printf '%s\n' "${APT_SCORES[@]}" | sort -rn | head -n1 | awk '{print $2}')"
  ok "apt 镜像选择：${APT_HOST}（下载最快）"
else
  warn "没有测试成功的 apt 镜像，将沿用系统现有 apt 源"
fi

if [ -n "$APT_HOST" ]; then
  BACKUP_FILE="/var/backups/mc-apt-sources-$(date +%Y%m%d-%H%M%S).tar.gz"
  mkdir -p /var/backups
  tar -czf "$BACKUP_FILE" /etc/apt/sources.list /etc/apt/sources.list.d 2>/dev/null || true
  info "已备份原 apt 源到：$BACKUP_FILE"
  # 只替换主机名，不改签名相关配置：
  #   · 不写 trusted=yes / --allow-unauthenticated，apt 仍按发行版内置 GPG 公钥校验每个包的签名；
  #   · 换源后立即 apt-get update 重新拉取签名索引，签名不符的包会被 apt 直接拒绝安装；
  #   · 候选主机来自上面的固定白名单（官方源 + 公开镜像），不接受外部输入。
  shopt -s nullglob
  APT_FILES=( /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources )
  shopt -u nullglob
  for f in "${APT_FILES[@]}"; do
    [ -f "$f" ] || continue
    sed -i -E "s#https?://([a-z0-9.-]+\.)?(ubuntu\.com|debian\.org)/#https://${APT_HOST}/#g" "$f"
  done
  info "已把 apt 源主机名切换为 ${APT_HOST}（保留 GPG 签名校验，未使用 trusted=yes）"
fi

# ---------------- 4. 交互配置 ----------------
step "4/10 收集配置"

VOICE_DOMAIN="${VOICE_DOMAIN:-}"
VIDEO_DOMAIN="${VIDEO_DOMAIN:-}"
CERT_EMAIL="${CERT_EMAIL:-}"
CONFIGURE_DOMAIN=0

valid_domain() {
  printf '%s' "$1" | grep -Eq '^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,}$'
}

if [ -n "$VOICE_DOMAIN" ] && [ -n "$VIDEO_DOMAIN" ]; then
  CONFIGURE_DOMAIN=1
  info "使用环境变量指定的域名：voice=${VOICE_DOMAIN}，video=${VIDEO_DOMAIN}"
elif [ "$AUTO_YES" != "1" ]; then
  if confirm '是否配置域名（自动安装 nginx、申请 SSL 证书并配置 HTTPS / WSS 反向代理）? [y/N] ' n; then
    CONFIGURE_DOMAIN=1
    while true; do
      VOICE_DOMAIN="$(ask '请输入语音网关域名（例如 voice.example.com）：' '')"
      valid_domain "$VOICE_DOMAIN" && break
      warn "域名格式不合法：$VOICE_DOMAIN，请重新输入"
    done
    while true; do
      VIDEO_DOMAIN="$(ask '请输入视频 SFU 域名（例如 video.example.com）：' '')"
      valid_domain "$VIDEO_DOMAIN" && break
      warn "域名格式不合法：$VIDEO_DOMAIN，请重新输入"
    done
    [ "$VOICE_DOMAIN" != "$VIDEO_DOMAIN" ] || die "语音域名与视频域名不能相同，请使用两个不同的子域名"
    CERT_EMAIL="$(ask "Let's Encrypt 证书邮箱（可留空）：" '')"
  fi
fi

if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  valid_domain "$VOICE_DOMAIN" || die "语音域名不合法：$VOICE_DOMAIN"
  valid_domain "$VIDEO_DOMAIN" || die "视频域名不合法：$VIDEO_DOMAIN"
  [ "$VOICE_DOMAIN" != "$VIDEO_DOMAIN" ] || die "语音域名与视频域名不能相同"

  resolve_a() {
    getent ahostsv4 "$1" 2>/dev/null | awk '{print $1}' | sort -u || true
  }
  check_domain_dns() { # check_domain_dns <标签> <域名>
    local label="$1" dom="$2" ips=()
    mapfile -t ips < <(resolve_a "$dom")
    if printf '%s\n' "${ips[@]:-}" | grep -qx "$PUBLIC_IP"; then
      ok "${label}域名 ${dom} 解析：${ips[*]} 包含本机公网 IP ${PUBLIC_IP}"
    else
      err "${label}域名 ${dom} 解析结果：${ips[*]:-（无 A 记录）}，本机公网 IP：${PUBLIC_IP}"
      printf '\n%s无法申请证书，DNS未解析！脚本无法继续！请重试或暂时不配置域名！注：请勿配置CDN！！！（因为CDN会导致无法使用或认证失败！这意味着会暴露公网IP，请别忘记服务器加固，该问题由于TURN和SFU本身问题导致，与我们无关！）%s\n\n' "$C_RED" "$C_RST" >&2
      log_raw "[FAIL] DNS 未解析到本机公网 IP：$dom → ${ips[*]:-无 A 记录}"
      exit 1
    fi
  }
  check_domain_dns "语音网关" "$VOICE_DOMAIN"
  check_domain_dns "视频 SFU " "$VIDEO_DOMAIN"
  info "域名：voice=$VOICE_DOMAIN video=$VIDEO_DOMAIN 证书邮箱=${CERT_EMAIL:-<未填写>}"
fi

# 密钥：优先环境变量，其次询问，留空自动生成
random_hex() { # random_hex <字节数>
  openssl rand -hex "$1" 2>/dev/null || head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'
}

TURN_SECRET="${TURN_SECRET:-}"
if [ -z "$TURN_SECRET" ]; then
  TURN_SECRET="$(ask 'TURN 共享密钥（coturn 与 voice-gw 共用，留空自动生成）：' '')"
fi
if [ -z "$TURN_SECRET" ]; then
  TURN_SECRET="$(random_hex 24)"
  info "已自动生成 TURN_SECRET"
fi

API_SECRET="${API_SECRET:-}"
if [ -z "$API_SECRET" ]; then
  API_SECRET="$(ask '语音网关共享密钥（填到主站后台「语音网关共享密钥」，留空自动生成）：' '')"
fi
if [ -z "$API_SECRET" ]; then
  API_SECRET="$(random_hex 32)"
  info "已自动生成 API_SECRET"
fi

SFU_TOKEN_SECRET="${SFU_TOKEN_SECRET:-}"
if [ -z "$SFU_TOKEN_SECRET" ]; then
  SFU_TOKEN_SECRET="$(ask 'SFU 令牌密钥（必须与主站 JWT_SECRET 相同，留空自动生成随机密钥）：' '')"
fi
if [ -z "$SFU_TOKEN_SECRET" ]; then
  SFU_TOKEN_SECRET="$(random_hex 32)"
  warn "已自动生成 SFU_TOKEN_SECRET：请把主站 JWT_SECRET 改成与它一致（或把本值改成主站 JWT_SECRET），否则浏览器连 SFU 会 401"
fi

SFU_PORT="${SFU_PORT:-}"
if [ -z "$SFU_PORT" ]; then
  SFU_PORT="$(ask 'SFU 信令端口 [8080]：' '8080')"
fi
printf '%s' "$SFU_PORT" | grep -Eq '^[0-9]{2,5}$' || die "SFU 端口不合法：$SFU_PORT"
VOICE_GW_PORT="${VOICE_GW_PORT:-}"
if [ -z "$VOICE_GW_PORT" ]; then
  VOICE_GW_PORT="$(ask '语音网关端口 [8099]：' '8099')"
fi
printf '%s' "$VOICE_GW_PORT" | grep -Eq '^[0-9]{2,5}$' || die "语音网关端口不合法：$VOICE_GW_PORT"
[ "$SFU_PORT" != "$VOICE_GW_PORT" ] || die "SFU 端口与语音网关端口不能相同"

REALM="${VOICE_DOMAIN:-$PUBLIC_IP}"
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  VOICE_GW_LISTEN="127.0.0.1"
  SFU_ADDR="127.0.0.1:${SFU_PORT}"
else
  VOICE_GW_LISTEN="0.0.0.0"
  SFU_ADDR=":${SFU_PORT}"
  warn "未配置域名：语音网关监听 0.0.0.0:${VOICE_GW_PORT}（HTTP，靠 API_SECRET 签名保护），SFU 监听 :${SFU_PORT}（ws://）。"
  warn "注意：主站网页版是 HTTPS，浏览器不允许 HTTPS 页面连接 ws://（明文 WebSocket），视频通话需要配置域名走 wss://；不配置域名时建议仅用于语音 / 测试。"
fi
ok "配置收集完成：SFU 端口=${SFU_PORT}，语音网关端口=${VOICE_GW_PORT}，配置域名=$([ "$CONFIGURE_DOMAIN" = "1" ] && echo 是 || echo 否)"

# ---------------- 5. 安装基础软件 ----------------
step "5/10 安装基础软件（apt，已使用上面测速选出的镜像源）"
export DEBIAN_FRONTEND=noninteractive
info "执行：apt-get update"
apt-get update || die "apt-get update 失败（可在 /var/backups/mc-apt-sources-*.tar.gz 找回原 apt 源）"
BASE_PKGS=( ca-certificates curl tar gzip xz-utils openssl python3 )
info "执行：apt-get install -y --no-install-recommends ${BASE_PKGS[*]}"
apt-get install -y --no-install-recommends "${BASE_PKGS[@]}" || die "基础软件安装失败"
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  info "执行：apt-get install -y --no-install-recommends nginx certbot"
  apt-get install -y --no-install-recommends nginx certbot || die "nginx / certbot 安装失败"
fi
ok "基础软件安装完成"

# ---------------- 6. 下载二进制并校验 ----------------
step "6/10 下载二进制（${TSF_REPO} ${TSF_VERSION}）"
DL_DIR="$(mktemp -d /tmp/mc-call-setup.XXXXXX)"
info "下载目录：$DL_DIR"

# 按测速结果排序的 GitHub 镜像前缀列表（最快的排最前，失败自动换下一个）
MIRROR_PREFIXES=()
for idx in "${GH_ORDER[@]}"; do MIRROR_PREFIXES+=( "${GH_MIRROR_PREFIXES[$idx]}" ); done

download_asset() { # download_asset <资产名>
  local name="$1" out="${DL_DIR}/$1" prefix url ok=0
  for prefix in "${MIRROR_PREFIXES[@]}"; do
    url="${prefix}${TSF_BASE}/releases/download/${TSF_VERSION}/${name}"
    info "下载 $name ← ${prefix:-https://github.com}"
    if curl -fL --progress-bar --connect-timeout 15 --retry 1 -o "$out" "$url"; then
      ok=1
      break
    fi
    warn "该线路下载失败，尝试下一个镜像…"
  done
  [ "$ok" = "1" ] || die "下载 $name 失败：所有镜像源都不可用"
}

for asset in "turnserver-linux-${ARCH}" "sfu-ws-linux-${ARCH}" "voice-gw.pyz" "SHA256SUMS"; do
  download_asset "$asset"
done

# 校验 1：SHA256SUMS 文件本身必须匹配固定摘要（镜像只是传输通道，不能自己说了算）
PINNED_SUMS="$(pinned_sums_sha256 "$TSF_VERSION")"
if [ -z "$PINNED_SUMS" ]; then
  err "版本 ${TSF_VERSION} 没有内置的固定摘要，无法安全安装"
  err "请先人工核对该版本的 SHA256SUMS 与各资产摘要，再把摘要写进本脚本（PINNED_SUMS_SHA256_* / PINNED_ASSET_SHA256_*）"
  exit 1
fi
ACTUAL_SUMS="$(sha256sum "${DL_DIR}/SHA256SUMS" | awk '{print $1}')"
if [ "$ACTUAL_SUMS" != "$PINNED_SUMS" ]; then
  err "SHA256SUMS 校验失败：期望 ${PINNED_SUMS}，实际 ${ACTUAL_SUMS}"
  die "校验和文件与固定摘要不一致（镜像被篡改或版本不对），已中止安装"
fi
ok "SHA256SUMS 匹配固定摘要（${PINNED_SUMS}）"

# 校验 2：各资产必须匹配固定摘要（不依赖镜像里的校验和文件）
PINNED_ASSETS="$(pinned_asset_sha256 "$TSF_VERSION" "$ARCH")"
if [ -z "$PINNED_ASSETS" ]; then
  err "版本 ${TSF_VERSION} / 架构 ${ARCH} 没有内置的资产摘要，无法安全安装"
  exit 1
fi
printf '%s\n' "$PINNED_ASSETS" > "${DL_DIR}/pinned.sha256"
info "按固定摘要校验资产："
( cd "$DL_DIR" && sha256sum -c pinned.sha256 ) || die "资产 SHA256 校验失败：文件与固定摘要不一致，已中止安装"
ok "二进制下载并按固定摘要校验通过"

# ---------------- 7. 防火墙端口 ----------------
step "7/10 防火墙端口（放行前询问）"
FIREWALL_PORTS=( "3478/tcp" "3478/udp" "49152-49200/udp" "50200-50300/udp" )
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  FIREWALL_PORTS+=( "80/tcp" "443/tcp" )
else
  FIREWALL_PORTS+=( "${SFU_PORT}/tcp" "${VOICE_GW_PORT}/tcp" )
fi
join_ports() {
  local sep="$1" out="" p
  shift
  for p in "$@"; do
    if [ -z "$out" ]; then out="$p"; else out="${out}${sep}${p}"; fi
  done
  printf '%s' "$out"
}
PORTS_TEXT="$(join_ports '；' "${FIREWALL_PORTS[@]}")"

NEED_MANUAL_PORTS=0
if confirm "服务需要：${PORTS_TEXT} 端口，要继续开启吗？[y/n] " y; then
  OPENED=0
  if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then
    info "检测到 ufw 已启用，逐个放行端口："
    for p in "${FIREWALL_PORTS[@]}"; do
      ufw allow "$p" || warn "ufw allow $p 失败"
    done
    ufw reload >/dev/null 2>&1 || true
    ufw status | sed -n '1,40p'
    OPENED=1
  elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
    info "检测到 firewalld 已启用，逐个放行端口："
    for p in "${FIREWALL_PORTS[@]}"; do
      firewall-cmd --permanent --add-port="$p" || warn "firewall-cmd 添加 $p 失败"
    done
    firewall-cmd --reload
    firewall-cmd --list-ports
    OPENED=1
  fi
  if [ "$OPENED" = "1" ]; then
    ok "已在系统防火墙放行端口"
  else
    warn "未检测到处于启用状态的 ufw / firewalld，已跳过系统防火墙配置"
  fi
  printf '\n%s提醒：已同意执行开启脚本，若无法访问，请手动到云服务器厂商开启：%s 端口。%s\n\n' "$C_YLW" "$PORTS_TEXT" "$C_RST"
  log_raw "[FIREWALL] 用户同意；需要放行：$PORTS_TEXT"
else
  NEED_MANUAL_PORTS=1
  info "已跳过防火墙端口开启，安装继续"
  log_raw "[FIREWALL] 用户拒绝；需要手动放行：$PORTS_TEXT"
fi

# ---------------- 8. 安装 coturn / voice-gw / sfu-ws ----------------
step "8/10 安装并启动 TURN（coturn）/ 语音网关 / SFU"

# 8.1 coturn（从 GitHub Release 下载的二进制，不用 apt 包）
info "安装 coturn → /usr/local/coturn/bin/turnserver"
mkdir -p /usr/local/coturn/bin
if systemctl list-unit-files 2>/dev/null | grep -q '^coturn\.service'; then
  info "检测到系统已有 coturn 服务，先停用（统一由本脚本安装的 /usr/local/coturn/bin/turnserver 接管）"
  systemctl disable --now coturn 2>/dev/null || true
fi
install -m 755 "${DL_DIR}/turnserver-linux-${ARCH}" /usr/local/coturn/bin/turnserver
COTURN_VER="$(/usr/local/coturn/bin/turnserver --version 2>&1 | head -n1 || true)"
[ -n "$COTURN_VER" ] || die "coturn 二进制无法执行（需要 Ubuntu 22.04+ / Debian 12+ 等 glibc≥2.35、libssl3、libevent 2.1 的系统；请检查架构与依赖）"
ok "coturn 版本：$COTURN_VER"

if ip -4 -o addr show scope global 2>/dev/null | grep -q "inet ${PUBLIC_IP}/"; then
  LISTEN_BLOCK="listening-ip=${PUBLIC_IP}
external-ip=${PUBLIC_IP}
relay-ip=${PUBLIC_IP}"
else
  PRIVATE_IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
  [ -n "$PRIVATE_IP" ] || PRIVATE_IP="$PUBLIC_IP"
  LISTEN_BLOCK="listening-ip=${PRIVATE_IP}
external-ip=${PUBLIC_IP}/${PRIVATE_IP}
relay-ip=${PRIVATE_IP}"
  info "检测到 NAT 云主机：内网 IP=${PRIVATE_IP}，external-ip=${PUBLIC_IP}/${PRIVATE_IP}"
fi

cat > /etc/turnserver.conf <<EOF
# 由 install-call-server.sh 生成（$(date '+%F %T')）
listening-port=3478
tls-listening-port=5349
${LISTEN_BLOCK}

min-port=49152
max-port=49200

fingerprint
lt-cred-mech
realm=${REALM}
use-auth-secret
static-auth-secret=${TURN_SECRET}

no-cli
no-tlsv1
no-tlsv1_1
log-file=/var/log/turnserver.log
simple-log
verbose

no-multicast-peers
denied-peer-ip=0.0.0.0-0.255.255.255
denied-peer-ip=10.0.0.0-10.255.255.255
denied-peer-ip=100.64.0.0-100.127.255.255
denied-peer-ip=127.0.0.0-127.255.255.255
denied-peer-ip=169.254.0.0-169.254.255.255
denied-peer-ip=172.16.0.0-172.31.255.255
denied-peer-ip=192.0.0.0-192.0.2.255
denied-peer-ip=192.168.0.0-192.168.255.255
denied-peer-ip=198.18.0.0-198.19.255.255
denied-peer-ip=198.51.100.0-198.51.100.255
denied-peer-ip=203.0.113.0-203.0.113.255
denied-peer-ip=224.0.0.0-239.255.255.255
denied-peer-ip=240.0.0.0-255.255.255.255
denied-peer-ip=::1
denied-peer-ip=fe80::-febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff
denied-peer-ip=fc00::-fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff
denied-peer-ip=ff00::-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff
EOF
chmod 640 /etc/turnserver.conf

cat > /etc/systemd/system/coturn.service <<'EOF'
[Unit]
Description=coturn STUN/TURN server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/coturn/bin/turnserver -c /etc/turnserver.conf
Restart=always
RestartSec=3
LimitNOFILE=65535
User=root
Group=root

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable coturn >/dev/null 2>&1 || true
systemctl restart coturn
sleep 1
if systemctl is-active --quiet coturn; then
  ok "coturn 已启动（systemctl is-active coturn → active）"
else
  journalctl -u coturn -n 30 --no-pager || true
  die "coturn 启动失败，请查看上面的日志"
fi

# 8.2 voice-gw（TURN 凭据网关）
info "安装 voice-gw → /opt/voice-gw"
mkdir -p /opt/voice-gw
install -m 755 "${DL_DIR}/voice-gw.pyz" /opt/voice-gw/voice-gw.pyz
cat > /opt/voice-gw/voice-gw.env <<EOF
TURN_SECRET=${TURN_SECRET}
API_SECRET=${API_SECRET}
LISTEN_HOST=${VOICE_GW_LISTEN}
LISTEN_PORT=${VOICE_GW_PORT}
PUBLIC_IP=${PUBLIC_IP}
TURN_REALM=${REALM}
EOF
chmod 600 /opt/voice-gw/voice-gw.env

cat > /etc/systemd/system/voice-gw.service <<'EOF'
[Unit]
Description=ModernChat voice TURN credential gateway
After=network.target

[Service]
Type=simple
EnvironmentFile=/opt/voice-gw/voice-gw.env
ExecStart=/usr/bin/python3 /opt/voice-gw/voice-gw.pyz
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable voice-gw >/dev/null 2>&1 || true
systemctl restart voice-gw
sleep 1
if systemctl is-active --quiet voice-gw; then
  ok "voice-gw 已启动（systemctl is-active voice-gw → active）"
else
  journalctl -u voice-gw -n 30 --no-pager || true
  die "voice-gw 启动失败，请查看上面的日志"
fi
HEALTH="$(curl -fsS --max-time 5 "http://127.0.0.1:${VOICE_GW_PORT}/health" 2>&1 || true)"
if printf '%s' "$HEALTH" | grep -q '"ok"'; then
  ok "voice-gw 健康检查：$HEALTH"
else
  warn "voice-gw 健康检查异常：${HEALTH:-无响应}（journalctl -u voice-gw -n 30 查看）"
fi

# 8.3 sfu-ws（SFU）
info "安装 sfu-ws → /opt/sfu-ws（监听 ${SFU_ADDR}）"
mkdir -p /opt/sfu-ws
install -m 755 "${DL_DIR}/sfu-ws-linux-${ARCH}" /opt/sfu-ws/sfu-ws
cat > /opt/sfu-ws/sfu-ws.env <<EOF
SFU_TOKEN_SECRET=${SFU_TOKEN_SECRET}
PUBLIC_IP=${PUBLIC_IP}
STUN_URL=stun:${PUBLIC_IP}:3478
EOF
chmod 600 /opt/sfu-ws/sfu-ws.env

cat > /etc/systemd/system/sfu-ws.service <<EOF
[Unit]
Description=ModernChat SFU (Pion WebRTC)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=/opt/sfu-ws
EnvironmentFile=/opt/sfu-ws/sfu-ws.env
ExecStart=/opt/sfu-ws/sfu-ws -addr ${SFU_ADDR}
Restart=always
RestartSec=3
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF

systemctl daemon-reload
systemctl enable sfu-ws >/dev/null 2>&1 || true
systemctl restart sfu-ws
sleep 1
if systemctl is-active --quiet sfu-ws; then
  ok "sfu-ws 已启动（systemctl is-active sfu-ws → active）"
else
  journalctl -u sfu-ws -n 30 --no-pager || true
  die "sfu-ws 启动失败，请查看上面的日志"
fi
journalctl -u sfu-ws -n 5 --no-pager 2>/dev/null | grep -i "sfu-ws" || true
SFU_CHECK="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 5 -H 'Connection: Upgrade' -H 'Upgrade: websocket' "http://127.0.0.1:${SFU_PORT}/websocket" 2>/dev/null || true)"
info "SFU 无令牌握手测试（预期 401）：HTTP ${SFU_CHECK:-无响应}"

info "监听端口检查（ss -lntup）："
ss -lntup 2>/dev/null | grep -E ":(${SFU_PORT}|${VOICE_GW_PORT}|3478)\b" || info "（未匹配到监听行，可稍后手动执行 ss -lntup 查看）"

# ---------------- 9. 域名：nginx + SSL 证书 ----------------
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  step "9/10 配置 nginx 反向代理并申请 SSL 证书（Let's Encrypt）"
  mkdir -p /var/www/html/.well-known/acme-challenge
  chmod -R 755 /var/www/html
  cat > /etc/nginx/conf.d/00-mc-sfu-map.conf <<'EOF'
# SFU 反代的 Connection 头映射（http 上下文）：带 Upgrade 的请求透传 upgrade，普通 HTTP 请求为 close
map $http_upgrade $mc_sfu_connection {
    default upgrade;
    ''      close;
}
EOF

  # 9.1 先写仅 80 的 ACME 校验站点
  write_http_site() { # write_http_site <文件名> <域名>
    cat > "/etc/nginx/sites-available/$1" <<EOF
server {
    listen 80;
    listen [::]:80;
    server_name $2;

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/html;
        default_type text/plain;
    }
    location / {
        return 404;
    }
}
EOF
    ln -sf "/etc/nginx/sites-available/$1" "/etc/nginx/sites-enabled/$1"
  }
  write_http_site mc-voice.conf "$VOICE_DOMAIN"
  write_http_site mc-video.conf "$VIDEO_DOMAIN"

  nginx -t || die "nginx 配置检查失败（临时 HTTP 站点）"
  systemctl enable nginx >/dev/null 2>&1 || true
  systemctl restart nginx
  ok "nginx 已启动（临时 HTTP 站点，用于 ACME 校验）"

  # 9.2 申请证书（webroot 方式；certbot 自带续期 timer）
  CERTBOT_ARGS=( certonly --webroot -w /var/www/html --non-interactive --agree-tos --no-eff-email )
  if [ -n "$CERT_EMAIL" ]; then
    CERTBOT_ARGS+=( --email "$CERT_EMAIL" )
  else
    CERTBOT_ARGS+=( --register-unsafely-without-email )
  fi
  for dom in "$VOICE_DOMAIN" "$VIDEO_DOMAIN"; do
    info "申请证书：$dom"
    if ! certbot "${CERTBOT_ARGS[@]}" --cert-name "$dom" -d "$dom"; then
      err "证书申请失败：$dom"
      err "请检查：① 域名 A 记录是否指向本机 $PUBLIC_IP；② 云安全组 / 防火墙是否放行 80/tcp；③ 域名是否套了 CDN（CDN 会导致校验失败）"
      exit 1
    fi
    ok "证书已签发：/etc/letsencrypt/live/$dom/"
  done
  systemctl enable --now certbot.timer >/dev/null 2>&1 || true

  # 9.3 写入最终 HTTPS 站点配置
  write_voice_tls() {
    cat > /etc/nginx/sites-available/mc-voice.conf <<EOF
# 语音网关反向代理（${VOICE_DOMAIN} → 127.0.0.1:${VOICE_GW_PORT}）
server {
    listen 80;
    listen [::]:80;
    server_name ${VOICE_DOMAIN};

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/html;
        default_type text/plain;
    }
    location / {
        return 301 https://\$host\$request_uri;
    }
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name ${VOICE_DOMAIN};

    ssl_certificate     /etc/letsencrypt/live/${VOICE_DOMAIN}/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/${VOICE_DOMAIN}/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    ssl_session_timeout 10m;

    location / {
        proxy_pass http://127.0.0.1:${VOICE_GW_PORT};
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_read_timeout 30s;
        proxy_send_timeout 30s;
    }
}
EOF
  }
  write_video_tls() {
    cat > /etc/nginx/sites-available/mc-video.conf <<EOF
# 视频 SFU 反向代理（${VIDEO_DOMAIN} → 127.0.0.1:${SFU_PORT}，含 WebSocket）
server {
    listen 80;
    listen [::]:80;
    server_name ${VIDEO_DOMAIN};

    location ^~ /.well-known/acme-challenge/ {
        root /var/www/html;
        default_type text/plain;
    }
    location / {
        return 301 https://\$host\$request_uri;
    }
}

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name ${VIDEO_DOMAIN};

    ssl_certificate     /etc/letsencrypt/live/${VIDEO_DOMAIN}/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/${VIDEO_DOMAIN}/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_session_cache shared:SSL:10m;
    ssl_session_timeout 10m;

    location / {
        proxy_pass http://127.0.0.1:${SFU_PORT};
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection \$mc_sfu_connection;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
        proxy_buffering off;
    }
}
EOF
  }
  write_voice_tls
  write_video_tls
  nginx -t || die "nginx 配置检查失败（HTTPS 站点）"
  systemctl reload nginx
  ok "nginx 已应用 HTTPS / WSS 反向代理配置"

  # 9.4 经域名验证
  V_HEALTH="$(curl -fsS --max-time 8 "https://${VOICE_DOMAIN}/health" 2>&1 || true)"
  if printf '%s' "$V_HEALTH" | grep -q '"ok"'; then
    ok "https://${VOICE_DOMAIN}/health → $V_HEALTH"
  else
    warn "https://${VOICE_DOMAIN}/health 返回异常：${V_HEALTH:-无响应}"
  fi
  V_ISSUE_CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 8 -X POST "https://${VOICE_DOMAIN}/issue" 2>/dev/null || true)"
  info "https://${VOICE_DOMAIN}/issue 无签名（预期 401）：HTTP ${V_ISSUE_CODE:-无响应}"
  V_SFU_CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 8 -H 'Connection: Upgrade' -H 'Upgrade: websocket' "https://${VIDEO_DOMAIN}/websocket" 2>/dev/null || true)"
  info "https://${VIDEO_DOMAIN}/websocket 无令牌握手（预期 401）：HTTP ${V_SFU_CODE:-无响应}"
else
  step "9/10 跳过 nginx / SSL 证书（未配置域名）"
fi

# ---------------- 10. 结果汇总 ----------------
step "10/10 安装结果"

if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  GW_URL="https://${VOICE_DOMAIN}"
  SFU_URL="wss://${VIDEO_DOMAIN}/websocket"
else
  GW_URL="http://${PUBLIC_IP}:${VOICE_GW_PORT}"
  SFU_URL="ws://${PUBLIC_IP}:${SFU_PORT}/websocket"
fi

STATUS_LINES=()
for svc in coturn voice-gw sfu-ws; do
  st="$(systemctl is-active "$svc" 2>/dev/null || true)"
  STATUS_LINES+=( "${svc}=${st:-unknown}" )
done
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  st="$(systemctl is-active nginx 2>/dev/null || true)"
  STATUS_LINES+=( "nginx=${st:-unknown}" )
fi
ok "服务状态：${STATUS_LINES[*]}"

install -m 600 /dev/null "$SUMMARY_FILE"
cat > "$SUMMARY_FILE" <<EOF
ModernChat 语音 / 视频通话服务器部署摘要
生成时间：$(date '+%F %T')
来源：https://github.com/${TSF_REPO}/releases/tag/${TSF_VERSION}

服务器：公网 IP ${PUBLIC_IP}，系统 ${PRETTY_NAME:-$DISTRO_ID $CODENAME}，架构 ${ARCH}
域名：$([ "$CONFIGURE_DOMAIN" = "1" ] && echo "voice=${VOICE_DOMAIN} video=${VIDEO_DOMAIN}" || echo "未配置（HTTP / ws）")

密钥（请妥善保管，不要外泄）：
  TURN_SECRET=${TURN_SECRET}
  API_SECRET=${API_SECRET}
  SFU_TOKEN_SECRET=${SFU_TOKEN_SECRET}

主站后台「系统设置 → 语音 / 视频通话配置」填写：
  STUN 服务器列表：stun:${PUBLIC_IP}:3478
  语音网关地址（TURN 凭据签发）：${GW_URL}
  语音网关共享密钥：${API_SECRET}
  视频通话 SFU 地址：${SFU_URL}
  重要：SFU 令牌密钥（SFU_TOKEN_SECRET）必须与主站 JWT_SECRET 完全一致，否则 SFU 会 401

服务与日志：
  coturn   → /usr/local/coturn/bin/turnserver，配置 /etc/turnserver.conf，日志 /var/log/turnserver.log
  voice-gw → /opt/voice-gw/voice-gw.pyz，配置 /opt/voice-gw/voice-gw.env，journalctl -u voice-gw
  sfu-ws   → /opt/sfu-ws/sfu-ws，配置 /opt/sfu-ws/sfu-ws.env，journalctl -u sfu-ws
  nginx    → /etc/nginx/sites-available/mc-voice.conf、mc-video.conf（配置域名时）
EOF
chmod 600 "$SUMMARY_FILE"

printf '\n%s==================== 部署完成 ====================%s\n' "$C_GRN" "$C_RST"
printf '  公网 IP：%s\n' "$PUBLIC_IP"
printf '  STUN 服务器：stun:%s:3478\n' "$PUBLIC_IP"
printf '  语音网关地址：%s\n' "$GW_URL"
printf '  视频通话 SFU 地址：%s\n' "$SFU_URL"
printf '  语音网关共享密钥 / TURN 共享密钥 / SFU 令牌密钥：见摘要文件（不打印到终端与日志）\n'
printf '  配置摘要已写入：%s（含全部密钥，权限 600）\n' "$SUMMARY_FILE"
printf '  安装日志：%s\n' "$LOG_FILE"
printf '%s================================================================%s\n\n' "$C_GRN" "$C_RST"

if [ "$NEED_MANUAL_PORTS" = "1" ]; then
  printf '%s请手动到云服务器厂商/服务器安全组开启：%s 端口%s\n\n' "$C_YLW" "$PORTS_TEXT" "$C_RST"
fi
if [ "$CONFIGURE_DOMAIN" != "1" ]; then
  printf '%s提示：当前未配置域名（HTTP / ws 模式）。如需在 HTTPS 主站使用视频通话，请配置两个域名后重新运行本脚本。%s\n\n' "$C_YLW" "$C_RST"
fi
printf '常用检查命令：\n'
printf '  systemctl status coturn voice-gw sfu-ws%s --no-pager\n' "$([ "$CONFIGURE_DOMAIN" = "1" ] && echo ' nginx' || true)"
printf '  curl -sS http://127.0.0.1:%s/health\n' "$VOICE_GW_PORT"
printf '  tail -n 50 /var/log/turnserver.log\n'
printf '  journalctl -u sfu-ws -n 50 --no-pager\n'
```
<!-- install-script:end -->

> 英文版脚本（与上面逻辑一致、提示为英文）见官网英文文档 `call-servers.md` 或仓库 `scripts/install-call-server.en.sh`。

---

## 3. 手动部署（从 GitHub Release 下载二进制）

> 不想用脚本时按本节手动执行；所有二进制都来自 `TURN_and_SFU_servers` 的 Release，**不要 `apt install coturn`**。

### 3.1 下载并校验

| 资产 | 说明 |
|---|---|
| `turnserver-linux-amd64` / `turnserver-linux-arm64` | TURN 服务端（coturn 4.6.1 + OpenSSL 3 兼容补丁；优先静态链接，失败回退动态） |
| `sfu-ws-linux-amd64` / `sfu-ws-linux-arm64` | SFU 静态二进制（`CGO_ENABLED=0`） |
| `voice-gw.pyz` | 语音凭据网关单文件可执行包（`python3 voice-gw.pyz` 运行） |
| `turn-sfu-config-v1.0.3.tar.gz` | 脱敏配置模板 + systemd 单元 + nginx 配置 + DEPLOYMENT.md（即仓库 README） |
| `SHA256SUMS` | 全部资产的 SHA-256 校验值 |

```bash
V=v1.0.3
BASE="https://github.com/modern-day-team/TURN_and_SFU_servers/releases/download/${V}"
mkdir -p /tmp/tsf && cd /tmp/tsf
for f in turnserver-linux-amd64 sfu-ws-linux-amd64 voice-gw.pyz SHA256SUMS; do
  curl -fL --progress-bar -O "${BASE}/${f}"
done
sha256sum -c SHA256SUMS --ignore-missing
```

> arm64 服务器把 `linux-amd64` 换成 `linux-arm64`。

> **运行环境**：`turnserver-linux-*` 在 `ubuntu:22.04` 容器里编译（CI 先尝试 `-static` 全静态链接，失败则回退动态链接；当前 `v1.0.3` 是动态链接版本，依赖 `libssl3` 与 `libevent 2.1`，要求 glibc ≥ 2.35）——适用于 **Ubuntu 22.04+ / Debian 12+**；更老的系统（如 Ubuntu 20.04）请先升级，脚本检测到二进制无法执行会直接报错退出。

### 3.2 部署 TURN（coturn）

```bash
mkdir -p /usr/local/coturn/bin
install -m 755 /tmp/tsf/turnserver-linux-amd64 /usr/local/coturn/bin/turnserver
/usr/local/coturn/bin/turnserver --version        # 应输出 4.6.1
```

`/etc/turnserver.conf`（把 `<公网IP>`、`<TURN_SECRET>` 换成真实值；云主机有 EIP/NAT 时 `external-ip=<公网IP>/<内网IP>`、`listening-ip`/`relay-ip` 填内网 IP）：

```ini
listening-port=3478
tls-listening-port=5349
listening-ip=<公网IP>
external-ip=<公网IP>
relay-ip=<公网IP>

min-port=49152
max-port=49200

fingerprint
lt-cred-mech
realm=voice.example.com
use-auth-secret
static-auth-secret=<TURN_SECRET>

no-cli
no-tlsv1
no-tlsv1_1
log-file=/var/log/turnserver.log
simple-log
verbose

no-multicast-peers
denied-peer-ip=0.0.0.0-0.255.255.255
denied-peer-ip=10.0.0.0-10.255.255.255
denied-peer-ip=100.64.0.0-100.127.255.255
denied-peer-ip=127.0.0.0-127.255.255.255
denied-peer-ip=169.254.0.0-169.254.255.255
denied-peer-ip=172.16.0.0-172.31.255.255
denied-peer-ip=192.0.0.0-192.0.2.255
denied-peer-ip=192.168.0.0-192.168.255.255
denied-peer-ip=198.18.0.0-198.19.255.255
denied-peer-ip=198.51.100.0-198.51.100.255
denied-peer-ip=203.0.113.0-203.0.113.255
denied-peer-ip=224.0.0.0-239.255.255.255
denied-peer-ip=240.0.0.0-255.255.255.255
denied-peer-ip=::1
denied-peer-ip=fe80::-febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff
denied-peer-ip=fc00::-fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff
denied-peer-ip=ff00::-ffff:ffff:ffff:ffff:ffff:ffff:ffff:ffff
```

`/etc/systemd/system/coturn.service`（`ExecStart` 指向 `/usr/local/coturn/bin/turnserver`，不是 apt 的 `/usr/bin/turnserver`；如装过 apt 版 coturn，先 `systemctl disable --now coturn` 避免端口冲突）：

```ini
[Unit]
Description=coturn STUN/TURN server
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/coturn/bin/turnserver -c /etc/turnserver.conf
Restart=always
RestartSec=3
LimitNOFILE=65535
User=root
Group=root

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload && systemctl enable --now coturn
systemctl is-active coturn && ss -lntup | grep 3478
```

### 3.3 部署语音凭据网关（voice-gw）

```bash
mkdir -p /opt/voice-gw
install -m 755 /tmp/tsf/voice-gw.pyz /opt/voice-gw/voice-gw.pyz
```

`/opt/voice-gw/voice-gw.env`（权限 600）：

```ini
TURN_SECRET=<与 turnserver.conf 的 static-auth-secret 一致>
API_SECRET=<主站后台「语音网关共享密钥」>
LISTEN_HOST=127.0.0.1
LISTEN_PORT=8099
PUBLIC_IP=<公网IP>
TURN_REALM=voice.example.com
```

`/etc/systemd/system/voice-gw.service`：

```ini
[Unit]
Description=ModernChat voice TURN credential gateway
After=network.target

[Service]
Type=simple
EnvironmentFile=/opt/voice-gw/voice-gw.env
ExecStart=/usr/bin/python3 /opt/voice-gw/voice-gw.pyz
Restart=always
RestartSec=3

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload && systemctl enable --now voice-gw
curl -sS http://127.0.0.1:8099/health      # {"ok": true, ...}
```

### 3.4 部署 SFU（sfu-ws）

```bash
mkdir -p /opt/sfu-ws
install -m 755 /tmp/tsf/sfu-ws-linux-amd64 /opt/sfu-ws/sfu-ws
```

`/opt/sfu-ws/sfu-ws.env`（权限 600）：

```ini
# 必须与主站 JWT_SECRET 完全一致
SFU_TOKEN_SECRET=<主站 JWT_SECRET>
PUBLIC_IP=<公网IP>
STUN_URL=stun:<公网IP>:3478
```

`/etc/systemd/system/sfu-ws.service`（配置域名时 `-addr 127.0.0.1:8080` 只监听回环，由 nginx 反代；未配置域名时 `-addr :8080`）：

```ini
[Unit]
Description=ModernChat SFU (Pion WebRTC)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=/opt/sfu-ws
EnvironmentFile=/opt/sfu-ws/sfu-ws.env
ExecStart=/opt/sfu-ws/sfu-ws -addr 127.0.0.1:8080
Restart=always
RestartSec=3
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
```

```bash
systemctl daemon-reload && systemctl enable --now sfu-ws
curl -sS -o /dev/null -w '%{http_code}\n' -H 'Connection: Upgrade' -H 'Upgrade: websocket' http://127.0.0.1:8080/websocket
# 无令牌应为 401
```

### 3.5 配置 nginx + SSL 证书（配置域名时）

1. `/etc/nginx/conf.d/00-mc-sfu-map.conf`（`http` 上下文）：

```nginx
map $http_upgrade $mc_sfu_connection {
    default upgrade;
    ''      close;
}
```

2. 为两个域名各写一个只监听 80、只放 `/.well-known/acme-challenge/` 的临时站点（`sites-available` + `sites-enabled` 软链），`nginx -t && systemctl reload nginx` 后申请证书：

```bash
mkdir -p /var/www/html/.well-known/acme-challenge
certbot certonly --webroot -w /var/www/html --non-interactive --agree-tos \
  --cert-name voice.example.com -d voice.example.com
certbot certonly --webroot -w /var/www/html --non-interactive --agree-tos \
  --cert-name video.example.com -d video.example.com
```

3. 把两个站点换成正式配置（80 保留 ACME 路径并 301 到 HTTPS；443 反代）：

```nginx
# /etc/nginx/sites-available/mc-voice.conf → voice-gw
server {
    listen 80;
    listen [::]:80;
    server_name voice.example.com;
    location ^~ /.well-known/acme-challenge/ { root /var/www/html; default_type text/plain; }
    location / { return 301 https://$host$request_uri; }
}
server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name voice.example.com;
    ssl_certificate     /etc/letsencrypt/live/voice.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/voice.example.com/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    location / {
        proxy_pass http://127.0.0.1:8099;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

```nginx
# /etc/nginx/sites-available/mc-video.conf → sfu-ws（含 WebSocket）
server {
    listen 80;
    listen [::]:80;
    server_name video.example.com;
    location ^~ /.well-known/acme-challenge/ { root /var/www/html; default_type text/plain; }
    location / { return 301 https://$host$request_uri; }
}
server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name video.example.com;
    ssl_certificate     /etc/letsencrypt/live/video.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/video.example.com/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $mc_sfu_connection;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
        proxy_buffering off;
    }
}
```

```bash
ln -sf /etc/nginx/sites-available/mc-voice.conf /etc/nginx/sites-enabled/
ln -sf /etc/nginx/sites-available/mc-video.conf /etc/nginx/sites-enabled/
nginx -t && systemctl reload nginx
systemctl enable --now certbot.timer            # 自动续期
curl -sS https://voice.example.com/health
curl -sS -o /dev/null -w '%{http_code}\n' -X POST https://voice.example.com/issue        # 401
curl -sS -o /dev/null -w '%{http_code}\n' -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  https://video.example.com/websocket                                                      # 401
```

---

## 4. 主站后台配置（汇总）

登录站长后台 →「系统设置 → 语音 / 视频通话配置」：

| 设置项 | 填写 | 对应 |
|---|---|---|
| 允许单聊发起语音与视频通话 | 开 | 关闭后 `/api/call/config` 403、前端隐藏通话入口 |
| STUN 服务器列表 | `stun:<公网 IP>:3478`（可多台，前端测速选最快） | coturn 的 STUN |
| 语音网关地址（TURN 凭据签发） | `https://<语音域名>`（未配置域名时 `http://<公网 IP>:8099`） | nginx → voice-gw |
| 语音网关共享密钥 | = `voice-gw.env` 的 `API_SECRET` | 留空表示不修改 |
| 视频通话 SFU 地址 | `wss://<视频域名>/websocket`（未配置域名时 `ws://<IP>:8080/websocket`，HTTPS 页面不可用） | nginx → sfu-ws |
| 强制语音通话全部走中继 | 按需 | 开启后语音 / 视频统一走服务器中转（SFU） |
| 语音通话时长 / 视频通话时长（分钟） | `0` 表示不限制 | 普通用户额度；管理员 / 站长不限 |

> 也可以用环境变量兜底（后台留空时生效）：`VOICE_GW_URL`、`VOICE_GW_SECRET`、`SFU_URL`、`STUN_SERVER` 等。**修改 `voice-gw.env` 或 `sfu-ws.env` 后需要 `systemctl restart voice-gw / sfu-ws`**；后台配置保存即时生效。

---

## 5. 部署后验收清单

1. `systemctl is-active coturn voice-gw sfu-ws nginx` 全部 `active`（未配置域名时没有 nginx）。
2. `ss -lntup` 确认：`3478` udp+tcp、`8099`（域名模式下仅 127.0.0.1）、`8080`（域名模式下仅 127.0.0.1）、`443`（nginx）。
3. `curl https://<语音域名>/health` 返回 `{"ok": true, ...}`；`POST /issue` 无签名返回 401；带正确 `X-Voice-Sign` 返回 200 与 `urls`（验签脚本见下方）。
4. `https://<视频域名>/websocket` 无 token 返回 401；主站发起视频通话成功，后台「通话管理」可见连接与线路「SFU / TURN」。
5. 语音通话在对称 NAT / 4G 环境下能经 TURN 接通；强制中继开启时后台可见连接数为 1。
6. 故障演练：停掉 voice-gw 后前端不立刻弹错，重试后仍不可用且 SFU 可用时语音改走 SFU；连 SFU 也停掉才出现带原因的最终提示卡片。

`/issue` 签名验签（可直接在服务器执行，验证 `API_SECRET` 与 `TURN_SECRET` 是否生效）：

```bash
python3 - <<'PY'
import hmac, hashlib, json, urllib.request
env = {}
for line in open('/opt/voice-gw/voice-gw.env'):
    line = line.strip()
    if '=' in line and not line.startswith('#'):
        k, v = line.split('=', 1)
        env[k] = v.strip().strip('"').strip("'")
raw = json.dumps({"user": "probe_user", "role": "user", "ttl": 300}).encode()
sig = hmac.new(env['API_SECRET'].encode(), raw, hashlib.sha256).hexdigest()
req = urllib.request.Request('http://127.0.0.1:8099/issue', data=raw,
    headers={'Content-Type': 'application/json', 'X-Voice-Sign': sig})
r = json.loads(urllib.request.urlopen(req, timeout=8).read())
print('ok:', sorted(r.keys()), 'urls:', r.get('urls'))
PY
```

---

## 6. 常见问题排查

| 现象 | 排查方向 |
|---|---|
| 脚本提示「无法申请证书，DNS未解析！」 | 域名 A 记录没指向本机公网 IP，或套了 CDN；先改 DNS 再重试，或先不配置域名 |
| 证书申请失败（certbot 报错） | 80/tcp 未放行（云安全组 / 防火墙）；域名套了 CDN；DNS 未生效 |
| 语音一直「正在连接…」 | ① 云安全组 / 防火墙是否放行 `3478 udp/tcp`、`49152-49200/udp`；② `turnserver.conf` 的 `static-auth-secret` 是否与 `voice-gw.env` 的 `TURN_SECRET` 一致；③ `external-ip` 是否公网 IP（NAT 云主机写 `公网/内网`）；④ `systemctl status coturn`、`/var/log/turnserver.log` |
| `/api/call/config` 报 `voicegw_timeout` | voice-gw 是否 active、`curl http://127.0.0.1:8099/health` 是否秒回；nginx voice 站点是否反代到 8099 |
| `/api/call/config` 报 `voicegw_rejected` | 主站后台「语音网关共享密钥」与 `voice-gw.env` 的 `API_SECRET` 不一致（签名 401） |
| 视频通话连不上 / 提示「视频中转服务器连接失败」 | ① sfu-ws 是否 active；② `50200-50300/udp` 是否放行（云安全组！）；③ nginx video 站点 `Upgrade` / `Connection` 头与 `00-mc-sfu-map.conf` 是否正确；④ 证书是否有效（`wss://`）；⑤ 未配置域名时 HTTPS 主站连不了 `ws://` |
| 浏览器连 SFU 直接 401 | `sfu-ws.env` 的 `SFU_TOKEN_SECRET` 与主站 `JWT_SECRET` 不一致 |
| `unknown "mc_sfu_connection" variable` | 缺少 `/etc/nginx/conf.d/00-mc-sfu-map.conf`（`map` 必须在 `http` 上下文） |
| 手机 4G/5G 连不上、Wi-Fi 正常 | 多半是 NAT 严格 + TURN 未生效：检查 `external-ip`、`3478` / 中继端口、强制中继状态与 `turn:` 凭据是否下发 |
| 改完配置不生效 | nginx 需 `nginx -t && systemctl reload nginx`；coturn / voice-gw / sfu-ws 需 `systemctl restart`；主站后台配置即时生效 |
| 脚本哪里失败 | 看 `/var/log/mc-call-setup.log`，以及输出里 `[FAIL]` 行的「第 N 行命令执行失败」 |

---

## 7. 安全与日常更新

- **不要把 `*.env`、真实 `turnserver.conf`、`/root/mc-call-setup-summary.txt` 外泄或提交到公开仓库**；轮换密钥时三处同步改：`TURN_SECRET` ↔ coturn `static-auth-secret`、`API_SECRET` ↔ 主站后台共享密钥、`SFU_TOKEN_SECRET` ↔ 主站 `JWT_SECRET`。
- 配置了域名时 voice-gw 与 sfu-ws 只监听 `127.0.0.1`，公网只开 `443/80` + TURN / SFU 的 UDP 端口；不要直接暴露 8099 与 8080。
- 未配置域名时 voice-gw 监听 `0.0.0.0:8099`（靠 `API_SECRET` 签名保护），务必确认云安全组 / 防火墙只放行必要来源；**请勿在域名前套 CDN**（TURN 与 SFU 依赖真实客户端 IP / UDP，CDN 会导致无法使用或认证失败）。
- coturn 保留 `denied-peer-ip` 私网段与 `no-cli`，避免被当成开放中继 / 探测内网；`static-auth-secret` 使用足够长的随机串。
- 服务器时间需准确（TURN 临时凭据与 SFU 房间令牌都带过期时间，时钟偏差过大会导致凭据立即失效）。
- **升级**：`TURN_and_SFU_servers` 发布新 tag 后重新运行脚本（会下载新二进制并覆盖安装，配置与密钥沿用询问结果；或手动按 §3 替换 `/usr/local/coturn/bin/turnserver`、`/opt/sfu-ws/sfu-ws`、`/opt/voice-gw/voice-gw.pyz` 后 `systemctl restart` 对应服务）。
- 同仓库另见英文版安装脚本：`scripts/install-call-server.en.sh`；部署手册原文：[TURN_and_SFU_servers README](https://github.com/modern-day-team/TURN_and_SFU_servers)。
