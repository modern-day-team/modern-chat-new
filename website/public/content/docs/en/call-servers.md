# Voice / Video call server setup

How to deploy the **TURN** (voice relay, coturn), **SFU** (video forwarding, sfu-ws) and **voice credential gateway** (voice-gw) servers, and which ports must be opened. The main server only issues TURN credentials and SFU room tokens; media never passes through it.

> **Binary source (do NOT install coturn from apt)**: TURN / SFU / voice-gw all come from the **prebuilt GitHub Releases** of [modern-day-team/TURN_and_SFU_servers](https://github.com/modern-day-team/TURN_and_SFU_servers) (currently `v1.0.3`): `turnserver` is coturn 4.6.1 built from source with the OpenSSL 3 compatibility patch, `sfu-ws` is the modified build (RTCP/NACK/PLI keyframe forwarding), and `voice-gw.pyz` is the modified gateway (threaded server + timeouts + body limit). The distro `apt install coturn` package is older and behaves differently — **do not use it**.

> After deployment, fill in the addresses and secrets under **Admin → System settings → Voice / Video call configuration** (see §4) and make sure the call-server ports are open, otherwise clients cannot relay/connect.

---

## 1. Ports at a glance

| Purpose | Protocol | Port | Notes |
|---|---|---|---|
| TURN / STUN | TCP + UDP | `3478` | coturn listening port |
| TURN relay | UDP | `49152-49200` | Relay port range (`min-port` / `max-port`, must match the firewall) |
| SFU ICE media | UDP | `50200-50300` | SFU ICE candidate range (fixed in `sfu-ws`) |
| HTTPS / WSS reverse proxy | TCP | `80`, `443` | With domains: certbot verification (80) and HTTPS / WSS entry (443) |
| SFU signalling (no domain) | TCP | `8080` | Default, override with `SFU_PORT`; with a domain it only listens on `127.0.0.1` |
| Voice gateway (no domain) | TCP | `8099` | Default, override with `VOICE_GW_PORT`; with a domain it only listens on `127.0.0.1` behind nginx |
| TURN over TLS (optional) | TCP | `5349` | Not configured (no certificate) |

> With domains: set `https://<voice-domain>` and `wss://<video-domain>/websocket` in the admin panel; open only `80/443` plus the TURN / SFU UDP ports publicly.
> Without domains: voice-gw and the SFU listen on `0.0.0.0`; set `http://<IP>:8099` and `ws://<IP>:8080/websocket`. **The main site is HTTPS and browsers block `ws://` from HTTPS pages, so video calls still need a domain (`wss://`)** — without a domain this is only recommended for voice / testing.

---

## 2. One-click installer (recommended)

The script does everything: environment checks → detect public IP → **speed-test GitHub download mirrors and apt mirrors and pick the fastest** → ask for configuration (optional domains, secrets, ports) → install base packages → download the binaries from the Release and verify SHA-256 (with progress bars) → ask about and open firewall ports → install and start coturn / voice-gw / sfu-ws → (with domains) install nginx, request Let's Encrypt certificates and write the HTTPS / WSS reverse proxy → print the full result and the values for the admin panel (also saved to `/root/mc-call-setup-summary.txt`, mode 600).

### 2.1 Usage

```bash
# Interactive (recommended)
bash install-call-server.en.sh

# Auto-agree to every prompt (no domain unless provided via environment variables)
bash install-call-server.en.sh -y

# Non-interactive: configure domains + auto-agree (A records must already point here)
VOICE_DOMAIN=voice.example.com VIDEO_DOMAIN=video.example.com \
  bash install-call-server.en.sh -y
```

The script lives in the repository as `scripts/install-call-server.en.sh` (Chinese version: `scripts/install-call-server.sh`; the full English script is embedded at the end of this page).

### 2.2 Environment variables (all optional)

| Variable | Default | Description |
|---|---|---|
| `TSF_VERSION` | `v1.0.3` | GitHub Release tag to download the binaries from |
| `PUBLIC_IP` | auto-detect | Server public IP (asked only if detection fails) |
| `VOICE_DOMAIN` / `VIDEO_DOMAIN` | empty | Voice gateway / video SFU domains; when both are set the domain mode is used directly (DNS is still verified) |
| `CERT_EMAIL` | empty | Let's Encrypt account email (optional, registered without email when empty) |
| `TURN_SECRET` / `API_SECRET` / `SFU_TOKEN_SECRET` | empty (prompted or generated) | The three shared secrets, see §2.4 |
| `SFU_PORT` / `VOICE_GW_PORT` | `8080` / `8099` | SFU signalling port / voice gateway port |

### 2.3 Prompts and messages

- **Domains**: `Configure domains (auto-install nginx, request SSL certificates and set up HTTPS / WSS reverse proxy)? [y/N]`. Choosing `y` asks for the voice domain, the video SFU domain (must differ) and the certificate email (optional).
- **DNS check**: the installer detects the server public IP and compares both domains' A records with it; on mismatch it aborts immediately with:

  > Unable to request the certificate: DNS is not resolved! The script cannot continue! Please retry or leave the domain option disabled for now! Note: do NOT put this behind a CDN!!! (A CDN breaks relay/calls or makes authentication fail! It also exposes the public IP - remember to harden the server; this limitation comes from TURN and SFU themselves and is not our fault!)

- **Secrets**: prompts for `TURN_SECRET` (coturn ↔ voice-gw), `API_SECRET` (admin panel "voice gateway shared secret") and `SFU_TOKEN_SECRET` (**must equal the main site `JWT_SECRET`**); pressing Enter auto-generates a random secret (if `SFU_TOKEN_SECRET` was auto-generated the summary reminds you to align it with the main site).
- **Ports**: prompts for the SFU signalling port (`8080`) and the voice gateway port (`8099`).
- **Firewall**: asks `The service needs ports: <list>. Continue opening them? [y/n]` (ports separated by `; `, e.g. `3478/tcp; 3478/udp; 49152-49200/udp; 50200-50300/udp; 80/tcp; 443/tcp`):
  - `y`: opens each port in whichever of ufw / firewalld is active and prints the rules, then prints "Reminder: you agreed to run the opening script. If it is still unreachable, please open these ports manually in your cloud provider console: <list>.";
  - `n`: skips opening and continues; at the very end prints "Please open these ports manually in your cloud provider / server security group: <list>";
  - `-y` auto-answers `y`.
- **Mirror speed test**: tests GitHub download mirrors ("GitHub direct / gh-proxy mirror / ghproxy.net mirror") and apt mirrors (official archive.ubuntu.com / deb.debian.org plus domestic mirrors: Aliyun, Tencent Cloud, Tsinghua, USTC, Huawei Cloud), prints HTTP status and latency / download speed, then picks the fastest. The original apt sources are backed up to `/var/backups/mc-apt-sources-*.tar.gz` before switching.
- **Security details**: the script sets `umask 077`, so newly created summary / backup / env files are owner-only from the start; secrets are never printed to the terminal nor written to the log (they live only in `/root/mc-call-setup-summary.txt`, mode 600); the apt mirror switch only rewrites the hostname and keeps the distro GPG signature verification (no `trusted=yes`).
- **Pinned digests**: mirrors only transport bytes, so the script hard-codes the **pinned SHA256 digests** of the `SHA256SUMS` file and of every asset for each version (`PINNED_SUMS_SHA256_*` / `PINNED_ASSET_SHA256_*`). After downloading it first verifies the checksum file against its pinned digest and then verifies each asset against its pinned digest; any mismatch aborts the installation instead of running unverified binaries. Upgrading the client version requires manually verifying that version's digests and updating both tables.
- **Results and troubleshooting**: every step prints real command output (`systemctl is-active`, `/health`, SFU tokenless handshake expecting 401, `ss -lntup` ...). Full log: `/var/log/mc-call-setup.log`; summary with secrets: `/root/mc-call-setup-summary.txt`.

### 2.4 The three shared secrets

| Secret | Where it is used | Must match |
|---|---|---|
| `TURN_SECRET` | coturn `static-auth-secret` ↔ `voice-gw.env` `TURN_SECRET` | both on the same host (the script writes both) |
| `API_SECRET` | `voice-gw.env` `API_SECRET` ↔ admin panel "voice gateway shared secret" | the main site admin panel (or `VOICE_GW_SECRET`) |
| `SFU_TOKEN_SECRET` | `sfu-ws.env` `SFU_TOKEN_SECRET` ↔ main site `JWT_SECRET` | `JWT_SECRET` in the main server `.env` (byte-for-byte identical, otherwise browsers get 401 from the SFU) |

### 2.5 Full English script

<!-- install-script:begin -->
```bash
#!/usr/bin/env bash
# ============================================================================
# ModernChat voice / video call server one-click installer (English)
#
# Downloads the prebuilt binaries from the GitHub Release of modern-day-team/TURN_and_SFU_servers:
# TURN (coturn 4.6.1 with the OpenSSL 3 compatibility patch), SFU (sfu-ws) and the voice credential gateway (voice-gw.pyz),
# installs, configures and starts everything automatically. Optionally configures domains (Let's Encrypt certificate, 
# nginx HTTPS / WSS reverse proxy) and asks whether to open the required firewall ports.
#
# Usage:
#   bash install-call-server.sh          interactive
#   bash install-call-server.sh -y       auto-agree to every prompt (no domain unless provided)
#   VOICE_DOMAIN=voice.example.com VIDEO_DOMAIN=video.example.com \
#       bash install-call-server.sh -y   non-interactive: configure domains + auto-agree to all prompts
#
# Environment variables:
#   TSF_VERSION        release tag (default v1.0.3)
#   PUBLIC_IP          server public IP (auto-detected by default)
#   VOICE_DOMAIN       voice gateway domain (optional; its A record must point to this host)
#   VIDEO_DOMAIN       video SFU domain (optional; its A record must point to this host)
#   CERT_EMAIL         Let's Encrypt account email (optional)
#   TURN_SECRET / API_SECRET / SFU_TOKEN_SECRET   preset secrets (otherwise prompted / auto-generated)
#   SFU_PORT / VOICE_GW_PORT                      preset ports (default 8080 / 8099)
#
# Chinese version: scripts/install-call-server.sh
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
      printf 'Unknown argument: %s (supported: -y / --yes / -h / --help)\n' "$arg" >&2
      exit 2
      ;;
  esac
done

TSF_REPO="modern-day-team/TURN_and_SFU_servers"
TSF_VERSION="${TSF_VERSION:-v1.0.3}"
TSF_BASE="https://github.com/${TSF_REPO}"

# ----------------------------------------------------------------------------
# Pinned digests
#
# Downloads may go through acceleration mirrors, and a mirror is a replaceable
# relay - so the checksum file itself must be a value we hard-coded here, not
# something fetched from the same mirror and then used to validate itself.
# Both the SHA256SUMS file and every asset are verified against fixed digests:
# the mirror only carries bytes, the content must match the pinned values.
#
# To upgrade the client version: download that version's SHA256SUMS manually,
# verify its origin, then update the two tables below.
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

# Fixed digests per version; an unknown version yields an empty value (the
# installer then aborts unless the operator explicitly allows it)
pinned_sums_sha256() {
  case "$1" in
    v1.0.3) printf '%s' "$PINNED_SUMS_SHA256_v1_0_3" ;;
    v1.0.2) printf '%s' "$PINNED_SUMS_SHA256_v1_0_2" ;;
    *) printf '' ;;
  esac
}

pinned_asset_sha256() { # pinned_asset_sha256 <version> <arch>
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

# Tighten default permissions: newly created summary / backup / env files are 600 from the
# start, so they are never briefly readable by other users before the explicit chmod
umask 077

# ---------------- Output and logging ----------------
if [ -t 1 ]; then
  C_RED=$'\033[31m'; C_GRN=$'\033[32m'; C_YLW=$'\033[33m'; C_CYN=$'\033[36m'; C_RST=$'\033[0m'
else
  C_RED=''; C_GRN=''; C_YLW=''; C_CYN=''; C_RST=''
fi

mkdir -p "$(dirname "$LOG_FILE")" 2>/dev/null || true
: >>"$LOG_FILE" 2>/dev/null || true

ts() { date '+%F %T'; }
# The log records steps and outcomes only; secrets are never written to it (nor echoed to
# the terminal) - read them from the summary file instead
log_raw() { printf '%s %s\n' "$(ts)" "$*" >>"$LOG_FILE" 2>/dev/null || true; }
step() { printf '\n%s==> %s%s\n' "$C_CYN" "$*" "$C_RST"; log_raw "[STEP] $*"; }
info() { printf '    %s\n' "$*"; log_raw "[INFO] $*"; }
ok()   { printf '%s  [OK]%s %s\n' "$C_GRN" "$C_RST" "$*"; log_raw "[OK] $*"; }
warn() { printf '%s  [WARN]%s %s\n' "$C_YLW" "$C_RST" "$*" >&2; log_raw "[WARN] $*"; }
err()  { printf '%s  [FAIL]%s %s\n' "$C_RED" "$C_RST" "$*" >&2; log_raw "[FAIL] $*"; }
die()  { err "$*"; err "Installation aborted. Full log: $LOG_FILE"; exit 1; }

trap 'rc=$?; if [ "$rc" -ne 0 ]; then printf "\n%s  [FAIL]%s command on line %s failed (exit code %s), full log: %s\n" "$C_RED" "$C_RST" "$LINENO" "$rc" "$LOG_FILE" >&2; fi' ERR

# ---------------- Interactive input ----------------
ask() { # ask <prompt> <default>: prints the answer (default when empty); with -y returns the default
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

confirm() { # confirm <prompt> <default y|n>: returns 0 for yes, 1 for no
  local prompt="$1" def="${2:-n}" ans=""
  if [ "$AUTO_YES" = "1" ]; then
    printf '%s%s (-y: auto-agree [%s])\n' "$prompt" "$def" "$def"
    log_raw "[PROMPT] $prompt -> $def (auto -y)"
    [ "$def" = "y" ] && return 0 || return 1
  fi
  printf '%s' "$prompt" > /dev/tty
  IFS= read -r ans < /dev/tty || ans=""
  ans="${ans:-$def}"
  log_raw "[PROMPT] $prompt -> $ans"
  case "$ans" in [yY]*) return 0 ;; *) return 1 ;; esac
}

# ---------------- 1. Environment checks ----------------
if [ "$(id -u)" != "0" ]; then
  die "Please run this script as root (e.g. sudo bash $0)"
fi

step "1/10 Environment checks"
command -v apt-get >/dev/null 2>&1 || die "apt-get not found: this script only supports Debian / Ubuntu Linux"
[ -r /etc/os-release ] || die "Cannot read /etc/os-release, unable to detect the OS"
# shellcheck disable=SC1091
. /etc/os-release
DISTRO_ID="${ID:-}"
CODENAME="${VERSION_CODENAME:-}"
case "$DISTRO_ID" in
  ubuntu|debian) ;;
  *) die "Detected OS ID=${DISTRO_ID}; this script only supports Debian / Ubuntu" ;;
esac
[ -n "$CODENAME" ] || die "VERSION_CODENAME is missing from /etc/os-release"
info "OS: ${PRETTY_NAME:-$DISTRO_ID $CODENAME} (ID=$DISTRO_ID, codename=$CODENAME)"

case "$(uname -m)" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) die "Unsupported CPU architecture: $(uname -m) (only amd64 / arm64 binaries are provided)" ;;
esac
info "Architecture: $(uname -m) → using ${ARCH} binaries"

command -v systemctl >/dev/null 2>&1 || die "systemctl not found: this script requires systemd"
if ! command -v curl >/dev/null 2>&1; then
  info "curl is missing; installing curl from the default apt sources first …"
  export DEBIAN_FRONTEND=noninteractive
  apt-get update || die "apt-get update failed; check the network and /etc/apt/sources.list"
  apt-get install -y --no-install-recommends curl ca-certificates || die "Failed to install curl"
fi
ok "Environment checks passed"

# ---------------- 2. Detect public IP ----------------
step "2/10 Detect the server public IP"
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
    warn "Automatic public IP detection failed (the probe services are unreachable)"
    PUBLIC_IP="$(ask 'Please enter this server public IP: ' '')"
  fi
fi
printf '%s' "$PUBLIC_IP" | grep -Eq '^([0-9]{1,3}\.){3}[0-9]{1,3}$' || die "Invalid public IP: $PUBLIC_IP"
ok "Public IP: $PUBLIC_IP"

# ---------------- 3. Mirror speed test ----------------
step "3/10 Test mirror sources and pick the fastest (GitHub download mirror + apt mirror)"

# 3.1 GitHub (release download) mirrors: prefix style, direct = empty prefix
GH_MIRROR_NAMES=( "GitHub direct" "gh-proxy mirror" "ghproxy.net mirror" )
GH_MIRROR_PREFIXES=( "" "https://gh-proxy.com/" "https://ghproxy.net/" )
PROBE_PATH="/releases/download/${TSF_VERSION}/voice-gw.pyz"

probe_http() { # probe_http <url>: prints "<http_code> <time_total>"
  local out
  out="$(curl -sS -L -o /dev/null --max-time 8 -w '%{http_code} %{time_total}' "$1" 2>/dev/null || true)"
  printf '%s' "${out:-000 9.999}"
}

GH_SCORES=()
for i in "${!GH_MIRROR_PREFIXES[@]}"; do
  url="${GH_MIRROR_PREFIXES[$i]}${TSF_BASE}${PROBE_PATH}"
  read -r code t <<<"$(probe_http "$url")"
  if [ "$code" = "200" ]; then
    info "GitHub mirror ${GH_MIRROR_NAMES[$i]}: HTTP $code, ${t}s ✓"
    GH_SCORES+=( "$(printf '%s %s' "$t" "$i")" )
  else
    info "GitHub mirror ${GH_MIRROR_NAMES[$i]}: HTTP $code (unavailable)"
  fi
done
[ "${#GH_SCORES[@]}" -gt 0 ] || die "No GitHub download mirror is reachable; check the server network and retry"

GH_ORDER=()
while read -r _t idx; do GH_ORDER+=("$idx"); done < <(printf '%s\n' "${GH_SCORES[@]}" | sort -n)
BEST_GH_IDX="${GH_ORDER[0]}"
BEST_GH_TIME="$(printf '%s\n' "${GH_SCORES[@]}" | sort -n | head -n1 | awk '{print $1}')"
ok "Selected GitHub download mirror: ${GH_MIRROR_NAMES[$BEST_GH_IDX]} (${BEST_GH_TIME}s)"

# 3.2 apt mirror speed test (download the Release file and pick the fastest)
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
    info "apt mirror ${host}: HTTP $code, ${kbps} KB/s ✓"
    APT_SCORES+=( "$(printf '%s %s' "$speed" "$host")" )
  else
    info "apt mirror ${host}: HTTP $code (unavailable)"
  fi
done

APT_HOST=""
if [ "${#APT_SCORES[@]}" -gt 0 ]; then
  APT_HOST="$(printf '%s\n' "${APT_SCORES[@]}" | sort -rn | head -n1 | awk '{print $2}')"
  ok "Selected apt mirror: ${APT_HOST} (fastest download)"
else
  warn "No apt mirror passed the test; keeping the existing apt sources"
fi

if [ -n "$APT_HOST" ]; then
  BACKUP_FILE="/var/backups/mc-apt-sources-$(date +%Y%m%d-%H%M%S).tar.gz"
  mkdir -p /var/backups
  tar -czf "$BACKUP_FILE" /etc/apt/sources.list /etc/apt/sources.list.d 2>/dev/null || true
  info "Backed up the original apt sources to: $BACKUP_FILE"
  # Only the hostname is rewritten, never the signature settings:
  #   · no trusted=yes / --allow-unauthenticated, so apt keeps verifying every package with
  #     the distro's built-in GPG public keys;
  #   · apt-get update runs right after the switch, re-fetching the signed indexes; packages
  #     whose signature does not match are refused by apt itself;
  #   · the candidate hosts come from the fixed allowlist above (official + public mirrors),
  #     never from user input.
  shopt -s nullglob
  APT_FILES=( /etc/apt/sources.list /etc/apt/sources.list.d/*.list /etc/apt/sources.list.d/*.sources )
  shopt -u nullglob
  for f in "${APT_FILES[@]}"; do
    [ -f "$f" ] || continue
    sed -i -E "s#https?://([a-z0-9.-]+\.)?(ubuntu\.com|debian\.org)/#https://${APT_HOST}/#g" "$f"
  done
  info "Switched the apt source hostname to ${APT_HOST} (GPG signature verification kept, no trusted=yes)"
fi

# ---------------- 4. Configuration prompts ----------------
step "4/10 Collect configuration"

VOICE_DOMAIN="${VOICE_DOMAIN:-}"
VIDEO_DOMAIN="${VIDEO_DOMAIN:-}"
CERT_EMAIL="${CERT_EMAIL:-}"
CONFIGURE_DOMAIN=0

valid_domain() {
  printf '%s' "$1" | grep -Eq '^([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,}$'
}

if [ -n "$VOICE_DOMAIN" ] && [ -n "$VIDEO_DOMAIN" ]; then
  CONFIGURE_DOMAIN=1
  info "Using domains from environment variables: voice=${VOICE_DOMAIN}, video=${VIDEO_DOMAIN}"
elif [ "$AUTO_YES" != "1" ]; then
  if confirm 'Configure domains (auto-install nginx, request SSL certificates and set up HTTPS / WSS reverse proxy)? [y/N] ' n; then
    CONFIGURE_DOMAIN=1
    while true; do
      VOICE_DOMAIN="$(ask 'Voice gateway domain (e.g. voice.example.com): ' '')"
      valid_domain "$VOICE_DOMAIN" && break
      warn "Invalid domain: $VOICE_DOMAIN, please re-enter"
    done
    while true; do
      VIDEO_DOMAIN="$(ask 'Video SFU domain (e.g. video.example.com): ' '')"
      valid_domain "$VIDEO_DOMAIN" && break
      warn "Invalid domain: $VIDEO_DOMAIN, please re-enter"
    done
    [ "$VOICE_DOMAIN" != "$VIDEO_DOMAIN" ] || die "The voice and video domains must differ; use two distinct subdomains"
    CERT_EMAIL="$(ask "Let's Encrypt account email (optional): " '')"
  fi
fi

if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  valid_domain "$VOICE_DOMAIN" || die "Invalid voice domain: $VOICE_DOMAIN"
  valid_domain "$VIDEO_DOMAIN" || die "Invalid video domain: $VIDEO_DOMAIN"
  [ "$VOICE_DOMAIN" != "$VIDEO_DOMAIN" ] || die "The voice and video domains must differ"

  resolve_a() {
    getent ahostsv4 "$1" 2>/dev/null | awk '{print $1}' | sort -u || true
  }
  check_domain_dns() { # check_domain_dns <label> <domain>
    local label="$1" dom="$2" ips=()
    mapfile -t ips < <(resolve_a "$dom")
    if printf '%s\n' "${ips[@]:-}" | grep -qx "$PUBLIC_IP"; then
      ok "${label} domain ${dom} resolves to ${ips[*]}, including this host public IP ${PUBLIC_IP}"
    else
      err "${label} domain ${dom} resolves to: ${ips[*]:-(no A record)}; this host public IP: ${PUBLIC_IP}"
      printf '\n%sUnable to request the certificate: DNS is not resolved! The script cannot continue! Please retry or leave the domain option disabled for now! Note: do NOT put this behind a CDN!!! (A CDN breaks relay/calls or makes authentication fail! It also exposes the public IP - remember to harden the server; this limitation comes from TURN and SFU themselves and is not our fault!)%s\n\n' "$C_RED" "$C_RST" >&2
      log_raw "[FAIL] DNS for $dom does not point to this host public IP -> ${ips[*]:-no A record}"
      exit 1
    fi
  }
  check_domain_dns "Voice gateway" "$VOICE_DOMAIN"
  check_domain_dns "Video SFU" "$VIDEO_DOMAIN"
  info "Domains: voice=$VOICE_DOMAIN video=$VIDEO_DOMAIN cert email=${CERT_EMAIL:-<not provided>}"
fi

# Secrets: environment variables first, then prompts; empty means auto-generate
random_hex() { # random_hex <bytes>
  openssl rand -hex "$1" 2>/dev/null || head -c "$1" /dev/urandom | od -An -tx1 | tr -d ' \n'
}

TURN_SECRET="${TURN_SECRET:-}"
if [ -z "$TURN_SECRET" ]; then
  TURN_SECRET="$(ask 'TURN shared secret (used by coturn and voice-gw; leave empty to auto-generate): ' '')"
fi
if [ -z "$TURN_SECRET" ]; then
  TURN_SECRET="$(random_hex 24)"
  info "Auto-generated TURN_SECRET"
fi

API_SECRET="${API_SECRET:-}"
if [ -z "$API_SECRET" ]; then
  API_SECRET="$(ask 'Voice gateway shared secret (fill into the main site admin voice gateway shared secret field; leave empty to auto-generate): ' '')"
fi
if [ -z "$API_SECRET" ]; then
  API_SECRET="$(random_hex 32)"
  info "Auto-generated API_SECRET"
fi

SFU_TOKEN_SECRET="${SFU_TOKEN_SECRET:-}"
if [ -z "$SFU_TOKEN_SECRET" ]; then
  SFU_TOKEN_SECRET="$(ask 'SFU token secret (must equal the main site JWT_SECRET; leave empty to auto-generate a random one): ' '')"
fi
if [ -z "$SFU_TOKEN_SECRET" ]; then
  SFU_TOKEN_SECRET="$(random_hex 32)"
  warn "Auto-generated SFU_TOKEN_SECRET: make the main site JWT_SECRET match it (or set this value to the main JWT_SECRET), otherwise browsers get 401 from the SFU"
fi

SFU_PORT="${SFU_PORT:-}"
if [ -z "$SFU_PORT" ]; then
  SFU_PORT="$(ask 'SFU signalling port [8080]: ' '8080')"
fi
printf '%s' "$SFU_PORT" | grep -Eq '^[0-9]{2,5}$' || die "Invalid SFU port: $SFU_PORT"
VOICE_GW_PORT="${VOICE_GW_PORT:-}"
if [ -z "$VOICE_GW_PORT" ]; then
  VOICE_GW_PORT="$(ask 'Voice gateway port [8099]: ' '8099')"
fi
printf '%s' "$VOICE_GW_PORT" | grep -Eq '^[0-9]{2,5}$' || die "Invalid voice gateway port: $VOICE_GW_PORT"
[ "$SFU_PORT" != "$VOICE_GW_PORT" ] || die "The SFU port and the voice gateway port must differ"

REALM="${VOICE_DOMAIN:-$PUBLIC_IP}"
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  VOICE_GW_LISTEN="127.0.0.1"
  SFU_ADDR="127.0.0.1:${SFU_PORT}"
else
  VOICE_GW_LISTEN="0.0.0.0"
  SFU_ADDR=":${SFU_PORT}"
  warn "No domain configured: voice-gw listens on 0.0.0.0:${VOICE_GW_PORT} (HTTP, protected by API_SECRET signatures) and the SFU listens on :${SFU_PORT} (ws://)."
  warn "Note: the main site is HTTPS and browsers block ws:// (plain WebSocket) from HTTPS pages, so video calls need a domain (wss://). Without a domain this setup is only recommended for voice / testing."
fi
ok "Configuration collected: SFU port=${SFU_PORT}, voice-gateway port=${VOICE_GW_PORT}, configure domains=$([ "$CONFIGURE_DOMAIN" = "1" ] && echo yes || echo no)"

# ---------------- 5. Install base packages ----------------
step "5/10 Install base packages (apt, using the mirror picked above)"
export DEBIAN_FRONTEND=noninteractive
info "Running: apt-get update"
apt-get update || die "apt-get update failed (restore the original sources from /var/backups/mc-apt-sources-*.tar.gz)"
BASE_PKGS=( ca-certificates curl tar gzip xz-utils openssl python3 )
info "Running: apt-get install -y --no-install-recommends ${BASE_PKGS[*]}"
apt-get install -y --no-install-recommends "${BASE_PKGS[@]}" || die "Failed to install the base packages"
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  info "Running: apt-get install -y --no-install-recommends nginx certbot"
  apt-get install -y --no-install-recommends nginx certbot || die "Failed to install nginx / certbot"
fi
ok "Base packages installed"

# ---------------- 6. Download and verify binaries ----------------
step "6/10 Download binaries (${TSF_REPO} ${TSF_VERSION})"
DL_DIR="$(mktemp -d /tmp/mc-call-setup.XXXXXX)"
info "Download directory: $DL_DIR"

# GitHub mirror prefixes ordered by the speed test (fastest first; falls through on failure)
MIRROR_PREFIXES=()
for idx in "${GH_ORDER[@]}"; do MIRROR_PREFIXES+=( "${GH_MIRROR_PREFIXES[$idx]}" ); done

download_asset() { # download_asset <asset name>
  local name="$1" out="${DL_DIR}/$1" prefix url ok=0
  for prefix in "${MIRROR_PREFIXES[@]}"; do
    url="${prefix}${TSF_BASE}/releases/download/${TSF_VERSION}/${name}"
    info "Downloading $name <- ${prefix:-https://github.com}"
    if curl -fL --progress-bar --connect-timeout 15 --retry 1 -o "$out" "$url"; then
      ok=1
      break
    fi
    warn "Download failed on this route, trying the next mirror ..."
  done
  [ "$ok" = "1" ] || die "Failed to download $name: no mirror is usable"
}

for asset in "turnserver-linux-${ARCH}" "sfu-ws-linux-${ARCH}" "voice-gw.pyz" "SHA256SUMS"; do
  download_asset "$asset"
done

# Verification 1: the SHA256SUMS file itself must match the pinned digest
# (a mirror only transports bytes, it does not get to define the truth)
PINNED_SUMS="$(pinned_sums_sha256 "$TSF_VERSION")"
if [ -z "$PINNED_SUMS" ]; then
  err "Version ${TSF_VERSION} has no pinned digest, refusing to install"
  err "Verify that version's SHA256SUMS and asset digests manually, then pin them in this script (PINNED_SUMS_SHA256_* / PINNED_ASSET_SHA256_*)"
  exit 1
fi
ACTUAL_SUMS="$(sha256sum "${DL_DIR}/SHA256SUMS" | awk '{print $1}')"
if [ "$ACTUAL_SUMS" != "$PINNED_SUMS" ]; then
  err "SHA256SUMS verification failed: expected ${PINNED_SUMS}, got ${ACTUAL_SUMS}"
  die "The checksum file does not match the pinned digest (tampered mirror or wrong version); installation aborted"
fi
ok "SHA256SUMS matches the pinned digest (${PINNED_SUMS})"

# Verification 2: every asset must match the pinned digests (independent of the
# checksum file that came through the same mirror)
PINNED_ASSETS="$(pinned_asset_sha256 "$TSF_VERSION" "$ARCH")"
if [ -z "$PINNED_ASSETS" ]; then
  err "Version ${TSF_VERSION} / architecture ${ARCH} has no pinned asset digests, refusing to install"
  exit 1
fi
printf '%s\n' "$PINNED_ASSETS" > "${DL_DIR}/pinned.sha256"
info "Verifying assets against the pinned digests:"
( cd "$DL_DIR" && sha256sum -c pinned.sha256 ) || die "Asset SHA256 verification failed: contents differ from the pinned digests; installation aborted"
ok "Binaries downloaded and verified against the pinned digests"

# ---------------- 7. Firewall ports ----------------
step "7/10 Firewall ports (asks before opening)"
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
PORTS_TEXT="$(join_ports '; ' "${FIREWALL_PORTS[@]}")"

NEED_MANUAL_PORTS=0
if confirm "The service needs ports: ${PORTS_TEXT}. Continue opening them? [y/n] " y; then
  OPENED=0
  if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then
    info "ufw is active; opening ports one by one:"
    for p in "${FIREWALL_PORTS[@]}"; do
      ufw allow "$p" || warn "ufw allow $p failed"
    done
    ufw reload >/dev/null 2>&1 || true
    ufw status | sed -n '1,40p'
    OPENED=1
  elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
    info "firewalld is active; opening ports one by one:"
    for p in "${FIREWALL_PORTS[@]}"; do
      firewall-cmd --permanent --add-port="$p" || warn "firewall-cmd add $p failed"
    done
    firewall-cmd --reload
    firewall-cmd --list-ports
    OPENED=1
  fi
  if [ "$OPENED" = "1" ]; then
    ok "Ports opened in the system firewall"
  else
    warn "Neither ufw nor firewalld is active; skipped the system firewall configuration"
  fi
  printf '\n%sReminder: you agreed to run the opening script. If it is still unreachable, please open these ports manually in your cloud provider console: %s.%s\n\n' "$C_YLW" "$PORTS_TEXT" "$C_RST"
  log_raw "[FIREWALL] user agreed; ports to open: $PORTS_TEXT"
else
  NEED_MANUAL_PORTS=1
  info "Skipped opening firewall ports; continuing the installation"
  log_raw "[FIREWALL] user declined; ports to open manually: $PORTS_TEXT"
fi

# ---------------- 8. Install coturn / voice-gw / sfu-ws ----------------
step "8/10 Install and start TURN (coturn) / voice gateway / SFU"

# 8.1 coturn (binary downloaded from the GitHub Release, not the apt package)
info "Installing coturn -> /usr/local/coturn/bin/turnserver"
mkdir -p /usr/local/coturn/bin
if systemctl list-unit-files 2>/dev/null | grep -q '^coturn\.service'; then
  info "Found an existing coturn service; stopping it first (the binary installed by this script takes over)"
  systemctl disable --now coturn 2>/dev/null || true
fi
install -m 755 "${DL_DIR}/turnserver-linux-${ARCH}" /usr/local/coturn/bin/turnserver
COTURN_VER="$(/usr/local/coturn/bin/turnserver --version 2>&1 | head -n1 || true)"
[ -n "$COTURN_VER" ] || die "The coturn binary cannot run (requires Ubuntu 22.04+ / Debian 12+ class systems with glibc>=2.35, libssl3 and libevent 2.1; check architecture and dependencies)"
ok "coturn version: $COTURN_VER"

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
  info "NAT cloud host detected: private IP=${PRIVATE_IP}, external-ip=${PUBLIC_IP}/${PRIVATE_IP}"
fi

cat > /etc/turnserver.conf <<EOF
# Generated by install-call-server.en.sh ($(date '+%F %T'))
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
  ok "coturn started (systemctl is-active coturn -> active)"
else
  journalctl -u coturn -n 30 --no-pager || true
  die "coturn failed to start; see the log above"
fi

# 8.2 voice-gw (TURN credential gateway)
info "Installing voice-gw -> /opt/voice-gw"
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
  ok "voice-gw started (systemctl is-active voice-gw -> active)"
else
  journalctl -u voice-gw -n 30 --no-pager || true
  die "voice-gw failed to start; see the log above"
fi
HEALTH="$(curl -fsS --max-time 5 "http://127.0.0.1:${VOICE_GW_PORT}/health" 2>&1 || true)"
if printf '%s' "$HEALTH" | grep -q '"ok"'; then
  ok "voice-gw health check: $HEALTH"
else
  warn "voice-gw health check abnormal: ${HEALTH:-no response} (see journalctl -u voice-gw -n 30)"
fi

# 8.3 sfu-ws（SFU）
info "Installing sfu-ws -> /opt/sfu-ws (listening on ${SFU_ADDR})"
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
  ok "sfu-ws started (systemctl is-active sfu-ws -> active)"
else
  journalctl -u sfu-ws -n 30 --no-pager || true
  die "sfu-ws failed to start; see the log above"
fi
journalctl -u sfu-ws -n 5 --no-pager 2>/dev/null | grep -i "sfu-ws" || true
SFU_CHECK="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 5 -H 'Connection: Upgrade' -H 'Upgrade: websocket' "http://127.0.0.1:${SFU_PORT}/websocket" 2>/dev/null || true)"
info "SFU tokenless handshake test (expect 401): HTTP ${SFU_CHECK:-no response}"

info "Listening ports (ss -lntup):"
ss -lntup 2>/dev/null | grep -E ":(${SFU_PORT}|${VOICE_GW_PORT}|3478)\b" || info "(no matching listening line; run ss -lntup manually later)"

# ---------------- 9. Domains: nginx + SSL certificates ----------------
if [ "$CONFIGURE_DOMAIN" = "1" ]; then
  step "9/10 Configure the nginx reverse proxy and request SSL certificates (Let's Encrypt)"
  mkdir -p /var/www/html/.well-known/acme-challenge
  chmod -R 755 /var/www/html
  cat > /etc/nginx/conf.d/00-mc-sfu-map.conf <<'EOF'
# Connection header map for the SFU reverse proxy (http context): Upgrade requests pass "upgrade", plain HTTP uses "close"
map $http_upgrade $mc_sfu_connection {
    default upgrade;
    ''      close;
}
EOF

  # 9.1 Write the port-80-only ACME verification sites first
  write_http_site() { # write_http_site <file> <domain>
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

  nginx -t || die "nginx config test failed (temporary HTTP sites)"
  systemctl enable nginx >/dev/null 2>&1 || true
  systemctl restart nginx
  ok "nginx started (temporary HTTP sites for ACME verification)"

  # 9.2 Request certificates (webroot mode; certbot ships a renewal timer)
  CERTBOT_ARGS=( certonly --webroot -w /var/www/html --non-interactive --agree-tos --no-eff-email )
  if [ -n "$CERT_EMAIL" ]; then
    CERTBOT_ARGS+=( --email "$CERT_EMAIL" )
  else
    CERTBOT_ARGS+=( --register-unsafely-without-email )
  fi
  for dom in "$VOICE_DOMAIN" "$VIDEO_DOMAIN"; do
    info "Requesting certificate for: $dom"
    if ! certbot "${CERTBOT_ARGS[@]}" --cert-name "$dom" -d "$dom"; then
      err "Certificate request failed: $dom"
      err "Check: (1) the domain A record points to this host $PUBLIC_IP; (2) the cloud security group / firewall allows 80/tcp; (3) the domain is not behind a CDN (a CDN breaks verification)"
      exit 1
    fi
    ok "Certificate issued: /etc/letsencrypt/live/$dom/"
  done
  systemctl enable --now certbot.timer >/dev/null 2>&1 || true

  # 9.3 Write the final HTTPS site configs
  write_voice_tls() {
    cat > /etc/nginx/sites-available/mc-voice.conf <<EOF
# Voice gateway reverse proxy (${VOICE_DOMAIN} -> 127.0.0.1:${VOICE_GW_PORT})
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
# Video SFU reverse proxy (${VIDEO_DOMAIN} -> 127.0.0.1:${SFU_PORT}, WebSocket included)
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
  nginx -t || die "nginx config test failed (HTTPS sites)"
  systemctl reload nginx
  ok "nginx applied the HTTPS / WSS reverse proxy configuration"

  # 9.4 Verify through the domains
  V_HEALTH="$(curl -fsS --max-time 8 "https://${VOICE_DOMAIN}/health" 2>&1 || true)"
  if printf '%s' "$V_HEALTH" | grep -q '"ok"'; then
    ok "https://${VOICE_DOMAIN}/health → $V_HEALTH"
  else
    warn "https://${VOICE_DOMAIN}/health returned an error: ${V_HEALTH:-no response}"
  fi
  V_ISSUE_CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 8 -X POST "https://${VOICE_DOMAIN}/issue" 2>/dev/null || true)"
  info "https://${VOICE_DOMAIN}/issue without signature (expect 401): HTTP ${V_ISSUE_CODE:-no response}"
  V_SFU_CODE="$(curl -sS -o /dev/null -w '%{http_code}' --max-time 8 -H 'Connection: Upgrade' -H 'Upgrade: websocket' "https://${VIDEO_DOMAIN}/websocket" 2>/dev/null || true)"
  info "https://${VIDEO_DOMAIN}/websocket tokenless handshake (expect 401): HTTP ${V_SFU_CODE:-no response}"
else
  step "9/10 Skipping nginx / SSL certificates (no domain configured)"
fi

# ---------------- 10. Summary ----------------
step "10/10 Installation result"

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
ok "Service status: ${STATUS_LINES[*]}"

install -m 600 /dev/null "$SUMMARY_FILE"
cat > "$SUMMARY_FILE" <<EOF
ModernChat voice / video call server deployment summary
Generated at: $(date '+%F %T')
Source: https://github.com/${TSF_REPO}/releases/tag/${TSF_VERSION}

Server: public IP ${PUBLIC_IP}, OS ${PRETTY_NAME:-$DISTRO_ID $CODENAME}, arch ${ARCH}
Domains: $([ "$CONFIGURE_DOMAIN" = "1" ] && echo "voice=${VOICE_DOMAIN} video=${VIDEO_DOMAIN}" || echo "not configured (HTTP / ws)")

Secrets (keep them safe, do not leak):
  TURN_SECRET=${TURN_SECRET}
  API_SECRET=${API_SECRET}
  SFU_TOKEN_SECRET=${SFU_TOKEN_SECRET}

Fill in the main site admin (System settings -> Voice / video call configuration):
  STUN servers: stun:${PUBLIC_IP}:3478
  Voice gateway URL (TURN credential issuing): ${GW_URL}
  Voice gateway shared secret: ${API_SECRET}
  Video call SFU URL: ${SFU_URL}
  IMPORTANT: the SFU token secret (SFU_TOKEN_SECRET) must match the main site JWT_SECRET exactly, otherwise the SFU returns 401

Services and logs:
  coturn   -> /usr/local/coturn/bin/turnserver, config /etc/turnserver.conf, log /var/log/turnserver.log
  voice-gw -> /opt/voice-gw/voice-gw.pyz, config /opt/voice-gw/voice-gw.env, journalctl -u voice-gw
  sfu-ws   -> /opt/sfu-ws/sfu-ws, config /opt/sfu-ws/sfu-ws.env, journalctl -u sfu-ws
  nginx    -> /etc/nginx/sites-available/mc-voice.conf, mc-video.conf (when domains are configured)
EOF
chmod 600 "$SUMMARY_FILE"

printf '\n%s==================== Deployment complete ====================%s\n' "$C_GRN" "$C_RST"
printf '  Public IP: %s\n' "$PUBLIC_IP"
printf '  STUN server: stun:%s:3478\n' "$PUBLIC_IP"
printf '  Voice gateway URL: %s\n' "$GW_URL"
printf '  Video call SFU URL: %s\n' "$SFU_URL"
printf '  Voice gateway / TURN / SFU token secrets: see the summary file (not printed to the terminal or the log)\n'
printf '  Summary written to: %s (contains all secrets, mode 600)\n' "$SUMMARY_FILE"
printf '  Install log: %s\n' "$LOG_FILE"
printf '%s================================================================%s\n\n' "$C_GRN" "$C_RST"

if [ "$NEED_MANUAL_PORTS" = "1" ]; then
  printf '%sPlease open these ports manually in your cloud provider / server security group: %s%s\n\n' "$C_YLW" "$PORTS_TEXT" "$C_RST"
fi
if [ "$CONFIGURE_DOMAIN" != "1" ]; then
  printf '%sNote: no domain configured (HTTP / ws mode). To use video calls from the HTTPS main site, configure both domains and re-run this installer.%s\n\n' "$C_YLW" "$C_RST"
fi
printf 'Useful check commands:\n'
printf '  systemctl status coturn voice-gw sfu-ws%s --no-pager\n' "$([ "$CONFIGURE_DOMAIN" = "1" ] && echo ' nginx' || true)"
printf '  curl -sS http://127.0.0.1:%s/health\n' "$VOICE_GW_PORT"
printf '  tail -n 50 /var/log/turnserver.log\n'
printf '  journalctl -u sfu-ws -n 50 --no-pager\n'
```
<!-- install-script:end -->

> The Chinese version with identical logic lives at `scripts/install-call-server.sh` (embedded in the Chinese docs page `call-servers.md` on the Chinese site).

---

## 3. Manual deployment (binaries from the GitHub Release)

> Follow this section when you prefer not to use the script. Every binary comes from the `TURN_and_SFU_servers` Release — **do not `apt install coturn`**.

### 3.1 Download and verify

| Asset | Description |
|---|---|
| `turnserver-linux-amd64` / `turnserver-linux-arm64` | TURN server (coturn 4.6.1 + OpenSSL 3 patch; static link preferred, dynamic fallback) |
| `sfu-ws-linux-amd64` / `sfu-ws-linux-arm64` | SFU static binary (`CGO_ENABLED=0`) |
| `voice-gw.pyz` | Single-file executable voice credential gateway (`python3 voice-gw.pyz`) |
| `turn-sfu-config-v1.0.3.tar.gz` | Sanitized config templates + systemd units + nginx configs + DEPLOYMENT.md (the repo README) |
| `SHA256SUMS` | SHA-256 checksums of all assets |

```bash
V=v1.0.3
BASE="https://github.com/modern-day-team/TURN_and_SFU_servers/releases/download/${V}"
mkdir -p /tmp/tsf && cd /tmp/tsf
for f in turnserver-linux-amd64 sfu-ws-linux-amd64 voice-gw.pyz SHA256SUMS; do
  curl -fL --progress-bar -O "${BASE}/${f}"
done
sha256sum -c SHA256SUMS --ignore-missing
```

> On arm64 servers replace `linux-amd64` with `linux-arm64`.

> **Runtime requirements**: `turnserver-linux-*` is built inside an `ubuntu:22.04` container (CI tries a fully static link first and falls back to dynamic; the current `v1.0.3` build is dynamic and links `libssl3` and `libevent 2.1`, requiring glibc >= 2.35) — it targets **Ubuntu 22.04+ / Debian 12+**. On older systems (e.g. Ubuntu 20.04) upgrade first; the installer aborts with a clear error when the binary cannot run.

### 3.2 Deploy TURN (coturn)

```bash
mkdir -p /usr/local/coturn/bin
install -m 755 /tmp/tsf/turnserver-linux-amd64 /usr/local/coturn/bin/turnserver
/usr/local/coturn/bin/turnserver --version        # should print 4.6.1
```

`/etc/turnserver.conf` (replace `<public IP>` and `<TURN_SECRET>`; on NAT clouds use `external-ip=<public IP>/<private IP>` and put the private IP in `listening-ip` / `relay-ip`):

```ini
listening-port=3478
tls-listening-port=5349
listening-ip=<public IP>
external-ip=<public IP>
relay-ip=<public IP>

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

`/etc/systemd/system/coturn.service` (`ExecStart` points to `/usr/local/coturn/bin/turnserver`, not the apt `/usr/bin/turnserver`; if an apt coturn is installed, run `systemctl disable --now coturn` first to avoid a port clash):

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

### 3.3 Deploy the voice credential gateway (voice-gw)

```bash
mkdir -p /opt/voice-gw
install -m 755 /tmp/tsf/voice-gw.pyz /opt/voice-gw/voice-gw.pyz
```

`/opt/voice-gw/voice-gw.env` (mode 600):

```ini
TURN_SECRET=<same as static-auth-secret in turnserver.conf>
API_SECRET=<admin panel "voice gateway shared secret">
LISTEN_HOST=127.0.0.1
LISTEN_PORT=8099
PUBLIC_IP=<public IP>
TURN_REALM=voice.example.com
```

`/etc/systemd/system/voice-gw.service`:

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

### 3.4 Deploy the SFU (sfu-ws)

```bash
mkdir -p /opt/sfu-ws
install -m 755 /tmp/tsf/sfu-ws-linux-amd64 /opt/sfu-ws/sfu-ws
```

`/opt/sfu-ws/sfu-ws.env` (mode 600):

```ini
# Must equal the main site JWT_SECRET exactly
SFU_TOKEN_SECRET=<main site JWT_SECRET>
PUBLIC_IP=<public IP>
STUN_URL=stun:<public IP>:3478
```

`/etc/systemd/system/sfu-ws.service` (with domains use `-addr 127.0.0.1:8080` behind nginx; without domains use `-addr :8080`):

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
# tokenless handshake must be 401
```

### 3.5 nginx + SSL certificates (with domains)

1. `/etc/nginx/conf.d/00-mc-sfu-map.conf` (`http` context):

```nginx
map $http_upgrade $mc_sfu_connection {
    default upgrade;
    ''      close;
}
```

2. Write a temporary port-80-only site for each domain serving `/.well-known/acme-challenge/` (`sites-available` + `sites-enabled` symlinks), run `nginx -t && systemctl reload nginx`, then request certificates:

```bash
mkdir -p /var/www/html/.well-known/acme-challenge
certbot certonly --webroot -w /var/www/html --non-interactive --agree-tos \
  --cert-name voice.example.com -d voice.example.com
certbot certonly --webroot -w /var/www/html --non-interactive --agree-tos \
  --cert-name video.example.com -d video.example.com
```

3. Replace both sites with the final TLS configuration (80 keeps ACME and redirects to HTTPS; 443 proxies):

```nginx
# /etc/nginx/sites-available/mc-voice.conf -> voice-gw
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
# /etc/nginx/sites-available/mc-video.conf -> sfu-ws (WebSocket included)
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
systemctl enable --now certbot.timer            # automatic renewal
curl -sS https://voice.example.com/health
curl -sS -o /dev/null -w '%{http_code}\n' -X POST https://voice.example.com/issue        # 401
curl -sS -o /dev/null -w '%{http_code}\n' -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  https://video.example.com/websocket                                                      # 401
```

---

## 4. Main site admin configuration

Admin panel → **System settings → Voice / Video call configuration**:

| Setting | Value | Notes |
|---|---|---|
| Allow voice/video calls in direct chats | on | When off `/api/call/config` returns 403 and the call buttons are hidden |
| STUN servers | `stun:<public IP>:3478` (multiple allowed; the client speed-tests them) | coturn STUN |
| Voice gateway URL (TURN credential issuing) | `https://<voice domain>` (or `http://<public IP>:8099` without a domain) | nginx → voice-gw |
| Voice gateway shared secret | = `API_SECRET` in `voice-gw.env` | leave empty to keep the stored value |
| Video call SFU URL | `wss://<video domain>/websocket` (or `ws://<IP>:8080/websocket` without a domain — unusable from HTTPS pages) | nginx → sfu-ws |
| Force all voice calls through relay | as needed | When on, voice and video go through server relay (SFU) |
| Voice / video call time quota (minutes) | `0` = unlimited | Regular-user quota; admins / owner are unlimited |

> Environment variables can act as fallbacks when the admin fields are empty: `VOICE_GW_URL`, `VOICE_GW_SECRET`, `SFU_URL`, `STUN_SERVER`, ... **After editing `voice-gw.env` or `sfu-ws.env` run `systemctl restart voice-gw / sfu-ws`**; admin settings apply immediately.

---

## 5. Post-deployment checklist

1. `systemctl is-active coturn voice-gw sfu-ws nginx` are all `active` (no nginx without domains).
2. `ss -lntup` shows: `3478` udp+tcp, `8099` (127.0.0.1 only with domains), `8080` (127.0.0.1 only with domains), `443` (nginx).
3. `curl https://<voice domain>/health` returns `{"ok": true, ...}`; `POST /issue` without a signature returns 401; with a correct `X-Voice-Sign` returns 200 and `urls` (see the probe script below).
4. `https://<video domain>/websocket` without a token returns 401; a video call from the main site works and appears in Admin → Call management with route "SFU / TURN".
5. Voice calls connect through TURN under symmetric NAT / 4G; with forced relay the admin call count shows 1.
6. Failure drill: stop voice-gw — the client retries silently and falls back to the SFU when available; stop the SFU too and the final reason card appears.

`/issue` signature probe (run on the server to verify `API_SECRET` / `TURN_SECRET`):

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

## 6. Troubleshooting

| Symptom | What to check |
|---|---|
| Installer prints "Unable to request the certificate: DNS is not resolved!" | The domain A record does not point to this host's public IP, or the domain is behind a CDN; fix DNS or skip domains |
| Certificate request failed (certbot error) | `80/tcp` not open (cloud security group / firewall); domain behind a CDN; DNS not propagated |
| Voice call stuck on "connecting…" | 1) Are `3478 udp/tcp` and `49152-49200/udp` open (cloud security group + host firewall)? 2) Does `static-auth-secret` in `turnserver.conf` match `TURN_SECRET` in `voice-gw.env`? 3) Is `external-ip` the public IP (use `public/private` on NAT clouds)? 4) `systemctl status coturn`, `/var/log/turnserver.log` |
| `/api/call/config` returns `voicegw_timeout` | Is voice-gw active? Does `curl http://127.0.0.1:8099/health` answer instantly? Does the nginx voice site proxy to 8099? |
| `/api/call/config` returns `voicegw_rejected` | Admin "voice gateway shared secret" does not match `API_SECRET` (signature 401) |
| Video call fails / "video relay server connection failed" | 1) Is sfu-ws active? 2) Is `50200-50300/udp` open (cloud security group!)? 3) nginx video site `Upgrade` / `Connection` headers and `00-mc-sfu-map.conf` 4) valid certificate (`wss://`) 5) without a domain an HTTPS site cannot use `ws://` |
| Browser gets 401 from the SFU | `SFU_TOKEN_SECRET` does not match the main site `JWT_SECRET` |
| `unknown "mc_sfu_connection" variable` | Missing `/etc/nginx/conf.d/00-mc-sfu-map.conf` (the `map` must be in the `http` context) |
| Mobile 4G/5G fails while Wi-Fi works | Strict NAT + TURN not effective: check `external-ip`, `3478` / relay range, forced relay state and whether `turn:` credentials are issued |
| Configuration change has no effect | nginx: `nginx -t && systemctl reload nginx`; coturn / voice-gw / sfu-ws: `systemctl restart`; admin settings apply immediately |
| Where did the script fail? | `/var/log/mc-call-setup.log`, and the `[FAIL]` line with "command on line N failed" |

---

## 7. Security and upgrades

- **Never leak or commit `*.env`, the real `turnserver.conf`, or `/root/mc-call-setup-summary.txt`**; rotate secrets in all three places together: `TURN_SECRET` ↔ coturn `static-auth-secret`, `API_SECRET` ↔ admin shared secret, `SFU_TOKEN_SECRET` ↔ main site `JWT_SECRET`.
- With domains, voice-gw and sfu-ws listen on `127.0.0.1` only and the public firewall only opens `443/80` plus the TURN / SFU UDP ports; never expose 8099 or 8080 directly.
- Without domains voice-gw listens on `0.0.0.0:8099` (protected by `API_SECRET` signatures) — restrict it in the cloud security group; **never put a CDN in front of these domains** (TURN and SFU need real client IPs and UDP; a CDN breaks relay/calls or authentication).
- Keep coturn's `denied-peer-ip` private ranges and `no-cli` to avoid being used as an open relay / intranet probe; use a long random `static-auth-secret`.
- The server clock must be accurate (TURN credentials and SFU room tokens expire; large skew makes them invalid immediately).
- **Upgrading**: after a new tag on `TURN_and_SFU_servers`, re-run the installer (it downloads the new binaries and overwrites the installed ones; configuration and secrets are re-asked) or manually replace `/usr/local/coturn/bin/turnserver`, `/opt/sfu-ws/sfu-ws`, `/opt/voice-gw/voice-gw.pyz` and `systemctl restart` the services.
- See also the Chinese installer `scripts/install-call-server.sh` and the upstream deployment manual in the [TURN_and_SFU_servers README](https://github.com/modern-day-team/TURN_and_SFU_servers).
