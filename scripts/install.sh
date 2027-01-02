#!/usr/bin/env bash
# ============================================================================
# ModernChat 一键安装脚本（宝塔面板风格）
#
# 流程：检测/安装运行环境（MySQL、nginx）→ 从 GitHub Release 下载
#       预编译发行包（含前端/后端/迁移/部署脚本）→ 自动建库并写入配置
#       → systemd 常驻 + nginx 反代 → 输出可直接访问的站点链接。
#       无需 Go / Node / git —— 服务器上不编译任何东西。
#
# 用法（root 或 sudo）：
#   curl -fsSL https://github.com/modern-day-team/modern-chat-new/raw/main/scripts/install.sh -o install.sh
#   bash install.sh                          # 全程交互问答
#
#   # 也可以预设参数免交互（未给的项仍会询问）：
#   INSTALL_DIR=/opt/modernchat \
#   DOMAIN=chat.example.com \
#   SITE_PORT=80 \
#   BACKEND_PORT=8080 \
#   DB_MODE=auto \                # auto=本机自动装MySQL | external=已有实例
#   DB_HOST=127.0.0.1 DB_PORT=3306 DB_ROOT_USER=root DB_ROOT_PASS=xxx \
#   RELEASE_TAG=latest \          # latest=最新 Release | 指定 tag 如 v0.10.3
#   GITHUB_TOKEN=ghp_xxx \        # 可选：GitHub API 令牌（匿名限流 60 次/小时/IP）
#   bash install.sh
#
# 发行包资产（由 scripts/package-release.sh 产出并上传 Release 附件）：
#   modernchat-<版本>-linux-<架构>.tar.gz（bin/ + web/dist/ + server/migrations/ + deploy/ + scripts/update.sh）+ .sha256
#   Release 托管在别的仓库时，用 RELEASE_REPO_GITHUB=<owner>/<repo> 指定。
#
# 断点续跑：安装失败后重新运行同一命令，已完成的阶段自动跳过，参数不再重复
# 询问（进度与参数存 /var/lib/modernchat/install-state）。--force 全部重跑。
#
# 面板路径：自动探测 nginx 二进制与 vhost 目录 —— 标准安装（/etc/nginx）、
# 宝塔（/www/server/panel/vhost/nginx）、1Panel / OpenResty；都没有时允许
# 手动输入 nginx.conf 里 include 的目录。
#
# 日志：/var/log/modernchat/install-<时间戳>.log（latest 软链指向最新）。
#
# 卸载：bash scripts/uninstall.sh（停服务、删配置、可选删库删文件）。
#
# 设计取舍见 docs/ops/运维手册.md §1：MySQL 8.0 是唯一必需依赖，Redis/SMTP 可选
# （装完后在「后台 → 系统设置」里补配即可）。
# ============================================================================
set -euo pipefail

# ---------------- 可预设参数 ----------------
RELEASE_REPO_GITHUB="${RELEASE_REPO_GITHUB:-modern-day-team/modern-chat-new}"
RELEASE_TAG="${RELEASE_TAG:-latest}"         # latest | 指定 tag（v0.10.3）
GITHUB_TOKEN="${GITHUB_TOKEN:-}"             # GitHub API 令牌（可选）：匿名 api.github.com
                                             # 限流 60 次/小时/IP，配置后提升到 5000 次/小时
AUTO_UPDATE="${AUTO_UPDATE:-false}"          # true=发现新 Release tag 自动升级（默认关：发行包无签名，避免托管账号被接管后无人值守升级）
AUTO_UPDATE_INTERVAL="${AUTO_UPDATE_INTERVAL:-30}" # 检查间隔分钟（最小 5）
INSTALL_DIR="${INSTALL_DIR:-}"
DOMAIN="${DOMAIN:-}"
SITE_PORT="${SITE_PORT:-}"
BACKEND_PORT="${BACKEND_PORT:-}"
DB_MODE="${DB_MODE:-}"           # auto | external
DB_HOST="${DB_HOST:-127.0.0.1}"
DB_PORT="${DB_PORT:-3306}"
DB_ROOT_USER="${DB_ROOT_USER:-root}"
DB_ROOT_PASS="${DB_ROOT_PASS:-}"
DB_NAME="${DB_NAME:-modernchat}"
DB_USER="${DB_USER:-}"
DB_PASS="${DB_PASS:-}"
INSTALL_MYSQL="${INSTALL_MYSQL:-}"   # yes/no：没有 MySQL 时是否自动安装
INSTALL_NGINX="${INSTALL_NGINX:-}"   # yes/no：没有 nginx 时是否自动安装
FORCE="${FORCE:-0}"                  # 1=忽略断点记录，全部阶段重跑

# Release API / 下载前缀（也可直接用 RELEASE_API_URL / RELEASE_DL_URL 显式覆盖）
RELEASE_API_URL="${RELEASE_API_URL:-https://api.github.com/repos/${RELEASE_REPO_GITHUB}/releases/latest}"
RELEASE_DL_URL="${RELEASE_DL_URL:-https://github.com/${RELEASE_REPO_GITHUB}/releases/download}"

# ---------------- 目录约定 ----------------
STATE_DIR="/var/lib/modernchat"          # 断点续跑状态与参数（600 权限）
STATE_FILE="$STATE_DIR/install-state"
LOG_DIR="/var/log/modernchat"            # 安装日志
NGINX_CONF_NAME="modernchat.conf"
MANAGED_MARK="由 scripts/install.sh 生成"  # 我们生成的 nginx 配置标记（卸载时校验）

# ---------------- 输出工具 ----------------
C_G="\033[32m"; C_Y="\033[33m"; C_R="\033[31m"; C_B="\033[36m"; C_0="\033[0m"
info()  { printf "${C_G}==>${C_0} %s\n" "$*"; }
warn()  { printf "${C_Y}警告:${C_0} %s\n" "$*"; }
err()   { printf "${C_R}错误:${C_0} %s\n" "$*" >&2; }
die()   { err "$*"; err "已完成阶段已记录；重新运行同一命令将从当前阶段继续（已完成阶段自动跳过，--force 全部重跑）"; exit 1; }
# curl 附加认证：仅 GitHub 官方域携带令牌（防匿名 API 限流；私有仓库附件下载也需要），
# 其他目标（探测公网 IP、健康检查）不携带，避免令牌外泄。
gh_curl() {
  local url="${!#}" # 最后一个参数是目标 URL
  case "$url" in
    https://github.com/* | https://api.github.com/*) ;;
    *) curl "$@"; return $? ;;
  esac
  if [ -n "$GITHUB_TOKEN" ]; then
    curl -H "Authorization: Bearer $GITHUB_TOKEN" "$@"
    return $?
  fi
  curl "$@"
}
ask()   { # ask "提示" "默认值" -> 回显到 REPLY
  local prompt="$1" def="${2:-}"
  if [ -n "$def" ]; then
    printf "${C_B}?%s${C_0} [%s]: " "$prompt" "$def" >&2
  else
    printf "${C_B}?%s${C_0}: " "$prompt" >&2
  fi
  # 支持 curl ... | bash 管道运行：stdin 是脚本流，交互输入必须从终端（/dev/tty）读
  if [ -t 0 ]; then
    read -r REPLY
  elif read -r REPLY </dev/tty 2>/dev/null; then
    :
  else
    REPLY=""   # 无终端（纯自动化）：全部取默认值
  fi
  REPLY="${REPLY:-$def}"
}

[ "$(id -u)" -eq 0 ] || die "请用 root 运行（或 sudo bash install.sh）。宝塔用户可在面板【终端】里执行。"

# --force 等价于 FORCE=1（其余免交互项均为环境变量预设，见头部注释）
for arg in "$@"; do
  case "$arg" in
    --force) FORCE=1 ;;
    *) die "未知参数：$arg（免交互请用环境变量预设，用法见脚本头部注释）" ;;
  esac
done

# ---------------- 系统识别 ----------------
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64)  GO_ARCH="amd64"; NODE_ARCH="x64" ;;
  aarch64) GO_ARCH="arm64"; NODE_ARCH="arm64" ;;
  *) die "不支持的架构：$ARCH（仅支持 x86_64 / arm64）" ;;
esac

PKG=""
if command -v apt-get >/dev/null 2>&1; then PKG="apt"
elif command -v dnf >/dev/null 2>&1; then PKG="dnf"
elif command -v yum >/dev/null 2>&1; then PKG="yum"
else die "未识别的包管理器（支持 apt / dnf / yum）"
fi
info "系统：$(. /etc/os-release && echo "$PRETTY_NAME") | 架构：$ARCH | 包管理：$PKG"

pkg_install() {
  case "$PKG" in
    apt) DEBIAN_FRONTEND=noninteractive apt-get install -y "$@" ;;
    dnf) dnf install -y "$@" ;;
    yum) yum install -y "$@" ;;
  esac
}
pkg_update() {
  case "$PKG" in
    apt) apt-get update -y ;;
    dnf) dnf makecache --refresh -y || true ;;
    yum) yum makecache -y || true ;;
  esac
}

# ============================================================================
# 断点续跑：状态与参数恢复
#   state 文件分两段：参数段（PARAM_*，重跑时不重复询问）+ 阶段段（STAGE_x=done）
#   已有安装时自动发现：INSTALL_DIR 预设 > /opt/modernchat 等常见路径探测
# ============================================================================
mkdir -p "$STATE_DIR" "$LOG_DIR"
if [ -z "$INSTALL_DIR" ]; then
  for d in /opt/modernchat /www/wwwroot/modernchat /root/modernchat; do
    if [ -f "$STATE_FILE" ] && grep -q "^PARAM_INSTALL_DIR=$d\$" "$STATE_FILE" 2>/dev/null; then
      INSTALL_DIR="$d"; info "发现未完成的安装（$d），将从上次进度继续"; break
    fi
  done
fi

if [ -f "$STATE_FILE" ]; then
  # 恢复参数：只填"当前为空/未预设"的项（命令行预设的值优先于 state）
  while IFS='=' read -r k v; do
    case "$k" in
      PARAM_DOMAIN)       [ -z "$DOMAIN" ] && DOMAIN="$v" ;;
      PARAM_SITE_PORT)    [ -z "$SITE_PORT" ] && SITE_PORT="$v" ;;
      PARAM_BACKEND_PORT) [ -z "$BACKEND_PORT" ] && BACKEND_PORT="$v" ;;
      PARAM_DB_MODE)      [ -z "$DB_MODE" ] && DB_MODE="$v" ;;
      PARAM_DB_ROOT_PASS) [ -z "$DB_ROOT_PASS" ] && DB_ROOT_PASS="$v" ;;
      PARAM_DB_USER)      [ -z "$DB_USER" ] && DB_USER="$v" ;;
      PARAM_DB_PASS)      [ -z "$DB_PASS" ] && { DB_PASS="$v"; DB_PASS_RESTORED=1; } ;;
      PARAM_DB_NAME)      [ "$DB_NAME" = "modernchat" ] && DB_NAME="$v" ;;
      PARAM_RELEASE_TAG)  [ "$RELEASE_TAG" = "latest" ] && RELEASE_TAG="$v" ;;
      # PUBLIC_URL 不从 state 恢复：它是 DOMAIN/SITE_PORT 的派生值，每次运行重新推导
      # （旧版断点里可能存着端口为空的坏值 http://IP:）
      PARAM_JWT_SECRET)   JWT_SECRET="${JWT_SECRET:-$v}" ;;
      PARAM_RUN_MODE)     RUN_MODE="${RUN_MODE:-$v}" ;;
      PARAM_NGINX_CONF)   NGINX_CONF_PATH="${NGINX_CONF_PATH:-$v}" ;;
      PARAM_NGINX_BIN)    NGINX_BIN="${NGINX_BIN:-$v}" ;;
    esac
  done < "$STATE_FILE"
  chmod 600 "$STATE_FILE" 2>/dev/null || true
fi

# 交互问答：env 预设 > state 恢复 > 询问
echo
printf "${C_B}=============================================================${C_0}\n"
printf "${C_B}        ModernChat 一键安装（发行版下载 → 部署）${C_0}\n"
printf "${C_B}=============================================================${C_0}\n\n"

if [ -f "$STATE_FILE" ] && grep -q "^STAGE_release=done$" "$STATE_FILE" 2>/dev/null; then
  info "检测到上次安装进度，已完成阶段将自动跳过"
  info "            只重跑某阶段：sed -i '/^STAGE_阶段名=done$/d' $STATE_FILE 后重新运行；全部重跑：FORCE=1 bash install.sh（--force）"
fi

[ -n "$INSTALL_DIR" ] || { ask "安装目录" "/opt/modernchat"; INSTALL_DIR="$REPLY"; }
[ -n "$DOMAIN" ]      || { ask "访问域名（没有域名直接回车，将用服务器公网 IP）" ""; DOMAIN="$REPLY"; }
# 注意不能用 [ -n "${X+x}" ] 判断：变量已在上方初始化为空串，该条件恒真会导致
# 端口问答被跳过、BACKEND_PORT 为空，systemd 启用的实例名变成 modernchat@.service 而失败
[ -n "$SITE_PORT" ]    || { ask "站点端口（nginx 对外端口）" "80"; SITE_PORT="$REPLY"; }
[ -n "$BACKEND_PORT" ] || { ask "后端服务端口（仅本机访问）" "8080"; BACKEND_PORT="$REPLY"; }
# 兜底：无论 state 里存了什么（旧版断点可能存空值），端口绝不允许为空
[ -n "$SITE_PORT" ]    || SITE_PORT=80
[ -n "$BACKEND_PORT" ] || BACKEND_PORT=8080

if [ -z "${DB_MODE:-}" ]; then
  echo >&2
  echo "  数据库选择（MySQL 8.0 是唯一必需依赖）：" >&2
  echo "    1) 本机还没有 MySQL —— 脚本自动安装并建库（推荐，Ubuntu/CentOS 系）" >&2
  echo "    2) 已有 MySQL 实例（宝塔/云数据库等）—— 填连接信息" >&2
  ask "请选择 [1/2]" "1"; DB_MODE="$REPLY"
  [ "$DB_MODE" = "2" ] && DB_MODE="external" || DB_MODE="auto"
fi

# ---------------- 日志初始化（参数确定后，全部输出镜像到文件） ----------------
mkdir -p "$INSTALL_DIR"
LOG_FILE="$LOG_DIR/install-$(date +%Y%m%d-%H%M%S).log"
touch "$LOG_FILE"
chmod 600 "$LOG_FILE"   # 日志含数据库密码，仅 root 可读
ln -sfn "$LOG_FILE" "$LOG_DIR/install-latest.log"
exec > >(tee -a "$LOG_FILE") 2>&1
info "日志：$LOG_FILE"

# ---------------- 状态记录 ----------------
save_state() { # save_state <key> <value>
  local k="$1" v="$2"
  grep -v "^$k=" "$STATE_FILE" 2>/dev/null > "$STATE_FILE.tmp" || true
  mv "$STATE_FILE.tmp" "$STATE_FILE"
  echo "$k=$v" >> "$STATE_FILE"
  chmod 600 "$STATE_FILE"
}
stage_done() { grep -q "^STAGE_$1=done$" "$STATE_FILE" 2>/dev/null; }
mark_stage() { save_state "STAGE_$1" "done"; }
skip_stage() { # skip_stage <显示名> <阶段键>：跳过时必须告诉用户怎么重跑
  info "跳过已完成阶段：$1"
  info "            只重跑该阶段：sed -i '/^STAGE_$2=done$/d' $STATE_FILE 后重新运行本命令"
  info "            全部重跑：FORCE=1 bash install.sh（或 bash install.sh --force）"
}

# 把交互答案持久化（断点续跑时不再重复询问；含密码，权限 600）
save_state "PARAM_INSTALL_DIR"  "$INSTALL_DIR"
save_state "PARAM_DOMAIN"       "$DOMAIN"
save_state "PARAM_SITE_PORT"    "$SITE_PORT"
save_state "PARAM_BACKEND_PORT" "$BACKEND_PORT"
save_state "PARAM_DB_MODE"      "$DB_MODE"
save_state "PARAM_DB_HOST"      "$DB_HOST"
save_state "PARAM_DB_PORT"      "$DB_PORT"
save_state "PARAM_DB_NAME"      "$DB_NAME"

# 失败时提示续跑方式
CURRENT_STAGE="(初始化)"
on_fail() {
  err "安装中断于阶段：$CURRENT_STAGE"
  err "已完成阶段已记录；重新运行同一命令将从该阶段继续（如：bash install.sh）"
  err "全部重跑：FORCE=1 bash install.sh   |   日志：$LOG_FILE"
}
trap on_fail ERR

# ============================================================================
# 阶段 1：基础工具 + MySQL —— 幂等（发行版模式无需 Go / Node / git）
# ============================================================================
CURRENT_STAGE="环境安装(deps)"
stage_deps() {
  NEED_BASE=()
  command -v curl >/dev/null 2>&1 || NEED_BASE+=(curl)
  command -v tar  >/dev/null 2>&1 || NEED_BASE+=(tar)
  if [ "${#NEED_BASE[@]}" -gt 0 ]; then
    info "安装基础工具：${NEED_BASE[*]}"
    pkg_update; pkg_install "${NEED_BASE[@]}"
  fi

  info "检测 MySQL …"

  MYSQL_CLI=""
  if command -v mysql >/dev/null 2>&1; then MYSQL_CLI="mysql"; fi
  if [ "$DB_MODE" = "auto" ] && [ -z "$MYSQL_CLI" ]; then
    if [ -z "$INSTALL_MYSQL" ]; then
      ask "本机没有 MySQL 客户端，是否自动安装 MySQL 服务端？[yes/no]" "yes"; INSTALL_MYSQL="$REPLY"
    fi
    if [ "$INSTALL_MYSQL" = "yes" ]; then
      info "安装 MySQL 8（可能需要几分钟）…"
      pkg_update
      case "$PKG" in
        apt)
          pkg_install mysql-server mysql-client || pkg_install default-mysql-server default-mysql-client || pkg_install mariadb-server mariadb-client
          ;;
        dnf|yum)
          pkg_install mysql-server || pkg_install community-mysql-server || pkg_install mysql-community-server || die "无法用 $PKG 自动安装 MySQL，请在宝塔面板【软件商店】安装 MySQL 8.0 后重跑，或选已有实例"
          ;;
      esac
      command -v mysql >/dev/null 2>&1 || die "MySQL 安装后仍找不到 mysql 客户端，请手动安装"
      MYSQL_CLI="mysql"
      if command -v systemctl >/dev/null 2>&1; then
        systemctl enable --now mysql 2>/dev/null || systemctl enable --now mysqld 2>/dev/null || systemctl enable --now mariadb 2>/dev/null || true
      fi
    fi
  fi
  [ -n "$MYSQL_CLI" ] || die "本机没有 mysql 客户端。请在宝塔面板安装 MySQL 8.0，或把 DB_MODE 设为 external 填已有实例"
}
stage_done deps && ! [ "$FORCE" = "1" ] && { skip_stage "环境安装" deps; } || stage_deps
mark_stage deps

# ============================================================================
# 阶段 2：数据库参数与建库
# ============================================================================
CURRENT_STAGE="数据库(db)"
if [ "$DB_MODE" = "external" ]; then
  [ -n "${DB_ROOT_PASS:-}" ] || { ask "数据库 root（或有建库权限的账号）密码" ""; DB_ROOT_PASS="$REPLY"; }
  [ -n "${DB_USER:-}" ]      || { ask "应用使用的数据库用户名（回车自动创建 modernchat）" "modernchat"; DB_USER="$REPLY"; }
else
  DB_ROOT_USER="${DB_ROOT_USER:-root}"
  DB_ROOT_AUTH_SOCKET=0
  if [ "$DB_MODE" = "auto" ]; then
    if mysql -uroot -e "SELECT 1" >/dev/null 2>&1; then
      DB_ROOT_PASS=""
    elif mysql -uroot --skip-password -e "SELECT 1" >/dev/null 2>&1; then
      DB_ROOT_PASS=""
    fi
  fi
  [ -n "${DB_ROOT_PASS:-}" ] || { ask "本机 MySQL root 密码（auth_socket/无密码直接回车）" ""; DB_ROOT_PASS="$REPLY"; }
  DB_USER="${DB_USER:-modernchat}"
fi
DB_HOST="${DB_HOST:-127.0.0.1}"; DB_PORT="${DB_PORT:-3306}"
# 应用数据库密码：环境变量预设 > 用户输入 > 自动生成随机密码（完成摘要里会明示）
if [ -z "${DB_PASS:-}" ]; then
  ask "数据库账号 ${DB_USER} 的密码（直接回车 = 自动生成随机密码）" ""
  DB_PASS="$REPLY"
fi
[ -n "$DB_PASS" ] || DB_PASS="$(openssl rand -hex 16 2>/dev/null || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
# 密码会同时进入 SQL 字面量与 DSN（user:pass@tcp(...)）：' " \ @ : / ? # 空格
# 任一都会破坏 CREATE USER 或 DSN 解析，症状是“装完连不上库”，甚至以 root 执行出错 SQL。
# 限定安全字符集，而不是事后转义两套语法。
if ! printf '%s' "$DB_PASS" | grep -Eq '^[A-Za-z0-9._~!*()+=-]{8,64}$'; then
  if [ "${DB_PASS_RESTORED:-0}" = "1" ]; then
    # 旧安装续跑：密码已写进 CREATE USER 与 .env，改了会连不上库，只提示不阻断。
    warn "现有数据库密码含特殊字符（可能已影响连接），如需规范请改密码后重装；新建安装会强制安全字符集"
  else
    die "数据库密码只能包含字母、数字和 . _ ~ ! * ( ) + = -，长度 8-64。含 ' \" @ : / ? # 空格 会破坏 SQL 或 DSN，请换一个（或留空自动生成）"
  fi
fi
save_state "PARAM_DB_ROOT_USER" "$DB_ROOT_USER"
save_state "PARAM_DB_ROOT_PASS" "$DB_ROOT_PASS"
save_state "PARAM_DB_USER"      "$DB_USER"
save_state "PARAM_DB_PASS"      "$DB_PASS"

stage_done db && ! [ "$FORCE" = "1" ] && { skip_stage "数据库" db; } || {
  mysql_exec() {
    if [ -n "$DB_ROOT_PASS" ]; then
      mysql -h"$DB_HOST" -P"$DB_PORT" -u"$DB_ROOT_USER" -p"$DB_ROOT_PASS" --protocol=TCP "$@"
    elif [ "$DB_HOST" = "127.0.0.1" ] || [ "$DB_HOST" = "localhost" ]; then
      # auth_socket / 免密 root 只认 Unix socket；预检（mysql -uroot）走 socket 能过，
      # 这里强制 TCP 会导致 ERROR 1698 Access denied —— 必须同样走 socket
      mysql -u"$DB_ROOT_USER" "$@"
    else
      mysql -h"$DB_HOST" -P"$DB_PORT" -u"$DB_ROOT_USER" --protocol=TCP "$@"
    fi
  }
  info "创建数据库 ${DB_NAME} 与用户 ${DB_USER} …"
  # 幂等：IF NOT EXISTS + 密码刷新；同时建 localhost 与 % 用户（宝塔/云库常限远程 %）
  mysql_exec <<SQL
CREATE DATABASE IF NOT EXISTS \`${DB_NAME}\` DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
CREATE USER IF NOT EXISTS '${DB_USER}'@'localhost' IDENTIFIED BY '${DB_PASS}';
ALTER USER '${DB_USER}'@'localhost' IDENTIFIED BY '${DB_PASS}';
CREATE USER IF NOT EXISTS '${DB_USER}'@'%' IDENTIFIED BY '${DB_PASS}';
ALTER USER '${DB_USER}'@'%' IDENTIFIED BY '${DB_PASS}';
GRANT ALL PRIVILEGES ON \`${DB_NAME}\`.* TO '${DB_USER}'@'localhost';
GRANT ALL PRIVILEGES ON \`${DB_NAME}\`.* TO '${DB_USER}'@'%';
FLUSH PRIVILEGES;
SQL
  info "数据库就绪"
}
mark_stage db

# ============================================================================
# 阶段 3：下载发行包（GitHub Release，含前端/后端/迁移/部署脚本）
# ============================================================================
CURRENT_STAGE="下载发行版(release)"
stage_done release && ! [ "$FORCE" = "1" ] && { skip_stage "下载发行版" release; } || {
  # 解析版本：latest → 查 Release API；指定 tag 直接用
  if [ "$RELEASE_TAG" = "latest" ]; then
    info "查询最新 Release：$RELEASE_API_URL"
    RESP="$(gh_curl -fsS --max-time 30 "$RELEASE_API_URL")" || die "查询 Release 失败（检查网络；403 多为 GitHub API 限流，可配置 GITHUB_TOKEN）"
    TAG_NAME="$(printf '%s' "$RESP" | grep -o '"tag_name"[^,}]*' | head -n1 | sed 's/.*: *"//;s/"$//')"
    [ -n "$TAG_NAME" ] || die "未解析到最新 tag（仓库是否已发布 Release？见 scripts/package-release.sh）"
  else
    TAG_NAME="$RELEASE_TAG"
  fi
  info "安装版本：$TAG_NAME"
  save_state "PARAM_RELEASE_TAG" "$TAG_NAME"

  ASSET="modernchat-${TAG_NAME#v}-linux-$GO_ARCH.tar.gz"
  info "下载 $ASSET …"
  mkdir -p "$INSTALL_DIR.tmp"
  gh_curl -fL --retry 3 -o "$INSTALL_DIR.tmp/$ASSET" "$RELEASE_DL_URL/${TAG_NAME}/$ASSET" \
    || die "下载失败：$RELEASE_DL_URL/${TAG_NAME}/$ASSET（Release 是否有该架构附件？）"

  info "校验 sha256 …"
  if gh_curl -fsSL --max-time 30 -o "$INSTALL_DIR.tmp/$ASSET.sha256" "$RELEASE_DL_URL/${TAG_NAME}/$ASSET.sha256" 2>/dev/null; then
    EXPECTED="$(awk '{print $1}' "$INSTALL_DIR.tmp/$ASSET.sha256")"
    ACTUAL="$(sha256sum "$INSTALL_DIR.tmp/$ASSET" | awk '{print $1}')"
    # 附件可能被平台重定向到 HTML 页（反盗链/登录页）；64 位十六进制才算有效清单
    if ! printf '%s' "$EXPECTED" | grep -Eqi '^[0-9a-f]{64}$'; then
      die "sha256 附件内容异常（返回了 HTML？），拒绝安装；本包哈希：$ACTUAL"
    elif [ "$EXPECTED" = "$ACTUAL" ]; then
      info "校验通过"
    else
      die "sha256 不匹配：期望 $EXPECTED，实际 $ACTUAL（下载损坏或被篡改）"
    fi
  else
    die "下载 sha256 附件失败，拒绝安装：$RELEASE_DL_URL/${TAG_NAME}/$ASSET.sha256"
  fi

  # 首次安装清空残留；重装/续跑只覆盖包内文件（保留 server/.env、data/、logs/）
  if [ ! -f "$INSTALL_DIR/server/.env" ]; then
    rm -rf "$INSTALL_DIR"
    mkdir -p "$INSTALL_DIR"
  fi
  tar -xzf "$INSTALL_DIR.tmp/$ASSET" -C "$INSTALL_DIR"
  # 发行包可能在 Windows 上打包（NTFS 无执行位），解压后强制补齐可执行权限
  chmod 755 "$INSTALL_DIR/bin/modernchat-server" "$INSTALL_DIR/scripts/update.sh" \
    || die "无法补齐可执行权限，服务将无法启动；请检查挂载点是否 noexec"
  rm -rf "$INSTALL_DIR.tmp"
  info "发行包已就位：bin/ + web/dist/ + server/migrations/ + scripts/update.sh"
}
mark_stage release
cd "$INSTALL_DIR"

# ============================================================================
# 阶段 5：写配置（server/.env）——JWT_SECRET 固化到 state，续跑不再换
# ============================================================================
CURRENT_STAGE="配置(config)"
if [ -z "${JWT_SECRET:-}" ]; then
  JWT_SECRET="$(openssl rand -hex 32 2>/dev/null || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  save_state "PARAM_JWT_SECRET" "$JWT_SECRET"
fi

if [ -z "${PUBLIC_URL:-}" ]; then
  if [ -n "$DOMAIN" ]; then
    if [ "$SITE_PORT" = "80" ]; then PUBLIC_URL="http://$DOMAIN"; else PUBLIC_URL="http://$DOMAIN:$SITE_PORT"; fi
  else
    PUBLIC_IP="$(curl -fsS --max-time 5 https://ifconfig.me 2>/dev/null || hostname -I 2>/dev/null | awk '{print $1}' || echo '127.0.0.1')"
    PUBLIC_URL="http://$PUBLIC_IP:$SITE_PORT"
  fi
  save_state "PARAM_PUBLIC_URL" "$PUBLIC_URL"
fi

# 续跑时若 .env 的 FRONTEND_URL 与当前推导的 PUBLIC_URL 不一致（如旧版端口为空留下的
# http://IP:），重新生成 .env —— 参数都在 state 里，重写是幂等的
stage_done config && ! [ "$FORCE" = "1" ] && [ -f server/.env ] \
  && grep -q "^FRONTEND_URL=$PUBLIC_URL$" server/.env \
  && grep -q "^SITE_URL=$PUBLIC_URL$" server/.env && { skip_stage "配置" config; } || {
  cat > server/.env <<ENV
# 由 scripts/install.sh 生成（$(date '+%F %T')）。修改后需 systemctl restart modernchat@<端口>
PORT=$BACKEND_PORT
GIN_MODE=release
DB_DSN=${DB_USER}:${DB_PASS}@tcp(${DB_HOST}:${DB_PORT})/${DB_NAME}?charset=utf8mb4&parseTime=True&loc=Local
JWT_SECRET=$JWT_SECRET
FRONTEND_URL=$PUBLIC_URL
# 邮件模板 {{siteUrl}} 的站点根地址（模板与源码里不写死域名）
SITE_URL=$PUBLIC_URL
TRUSTED_PROXIES=127.0.0.1,::1
LOG_LEVEL=info
LOG_DIR=logs
LOG_RETAIN_DAYS=15
MIGRATE=true
PLUGIN_MAX_SIZE=1048576
REDIS_ADDR=
SMTP_HOST=
SMTP_PORT=465
SMTP_USER=
SMTP_PASS=
SMTP_FROM=
# 在线更新（Release 发行版）：后台图形化更新与 scripts/update.sh 共用
RELEASE_API_URL=$RELEASE_API_URL
RELEASE_DL_URL=$RELEASE_DL_URL
# GitHub API 令牌（可选）：在线更新查询 Release 用；留空 = 匿名（60 次/小时/IP）
GITHUB_TOKEN=$GITHUB_TOKEN
# 自动更新（默认开）：发现新 Release tag 自动升级；设为 false 关闭
AUTO_UPDATE=${AUTO_UPDATE:-true}
AUTO_UPDATE_INTERVAL=${AUTO_UPDATE_INTERVAL:-30}
ENV
  chmod 600 server/.env
  info "已写入 server/.env（MIGRATE=true，首次启动自动建表）"
}
mark_stage config

# ============================================================================
# 阶段 6：常驻运行（systemd 模板单元；无 systemd 降级 nohup）
# ============================================================================
CURRENT_STAGE="服务(service)"
RUN_MODE="${RUN_MODE:-}"
stage_done service && ! [ "$FORCE" = "1" ] && { skip_stage "常驻服务" service; } || {
  if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then
    info "注册 systemd 模板单元 modernchat@.service（实例端口 $BACKEND_PORT）"
    cat > /etc/systemd/system/modernchat@.service <<UNIT
[Unit]
Description=ModernChat IM server (port %i)
After=network.target mysql.service mysqld.service

[Service]
Type=simple
WorkingDirectory=$INSTALL_DIR/server
ExecStart=$INSTALL_DIR/bin/modernchat-server
Restart=on-failure
RestartSec=3
# 端口由实例名注入（PORT=%i）；.env 里同名变量会被这个值覆盖（进程环境优先）
Environment=PORT=%i
Environment=DATA_DIR=$INSTALL_DIR/server/data
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
UNIT
    systemctl daemon-reload
    # 兜底：发行包可能来自无执行位的打包平台（NTFS），启动前强制补齐
    chmod 755 "$INSTALL_DIR/bin/modernchat-server" 2>/dev/null || true
    chmod 755 "$INSTALL_DIR/scripts/update.sh" 2>/dev/null || true
    systemctl enable --now "modernchat@$BACKEND_PORT.service"
    RUN_MODE="systemd"
    # 热更新状态文件：BASE_PORT 固定基准，ACTIVE_PORT 当前服务端口（update.sh 维护）
    cat > "$INSTALL_DIR/.hotupdate" <<HOT
BASE_PORT=$BACKEND_PORT
ACTIVE_PORT=$BACKEND_PORT
HOT
  else
    warn "未检测到 systemd（WSL / 容器 / 老系统），降级为 nohup 后台进程"
    mkdir -p "$INSTALL_DIR/server/logs"
    (cd "$INSTALL_DIR/server" && nohup "$INSTALL_DIR/bin/modernchat-server" >> logs/server.out 2>&1 & echo $! > server.pid)
    RUN_MODE="nohup"
    warn "重启机器后需手动启动：cd $INSTALL_DIR/server && nohup ../bin/modernchat-server >> logs/server.out 2>&1 &"
  fi
  save_state "PARAM_RUN_MODE" "$RUN_MODE"

  info "等待后端启动（含首次建表）…"
  ok=0
  for i in $(seq 1 60); do
    if curl -fsS "http://127.0.0.1:$BACKEND_PORT/api/health" >/dev/null 2>&1; then ok=1; info "后端健康检查通过"; break; fi
    sleep 1
  done
  if [ "$ok" -ne 1 ]; then
    if [ "$RUN_MODE" = "systemd" ]; then journalctl -u "modernchat@$BACKEND_PORT" -n 30 --no-pager || true
    else tail -n 30 "$INSTALL_DIR/server/logs/server.out" || true; fi
    die "后端 60s 内未就绪，上方是最近日志"
  fi
}
mark_stage service

# ============================================================================
# 阶段 7：nginx（自动适配面板路径；reload 用探测到的二进制）
# ============================================================================
CURRENT_STAGE="nginx"
stage_done nginx && ! [ "$FORCE" = "1" ] && { skip_stage "nginx" nginx; } || {
  # --- 探测 nginx 二进制与 vhost 目录（宝塔 / 1Panel / OpenResty / 标准） ---
  NGINX_BIN="${NGINX_BIN:-}"
  PANEL_HINT=""
  if [ -z "$NGINX_BIN" ]; then
    if command -v nginx >/dev/null 2>&1; then
      NGINX_BIN="$(command -v nginx)"
    elif [ -x /www/server/nginx/sbin/nginx ]; then
      NGINX_BIN="/www/server/nginx/sbin/nginx"; PANEL_HINT="宝塔"
    elif [ -x /www/server/openresty/nginx/sbin/nginx ]; then
      NGINX_BIN="/www/server/openresty/nginx/sbin/nginx"; PANEL_HINT="宝塔(OpenResty)"
    elif [ -x /usr/local/openresty/nginx/sbin/nginx ]; then
      NGINX_BIN="/usr/local/openresty/nginx/sbin/nginx"; PANEL_HINT="OpenResty"
    elif [ -x /opt/1panel/apps/openresty/openresty/sbin/nginx ]; then
      NGINX_BIN="/opt/1panel/apps/openresty/openresty/sbin/nginx"; PANEL_HINT="1Panel"
    fi
  fi

  NGINX_CONF_DIR="${NGINX_CONF_DIR:-}"
  if [ -z "$NGINX_CONF_DIR" ]; then
    if [ -d /www/server/panel ]; then PANEL_HINT="${PANEL_HINT:-宝塔}"; fi
    # 候选按优先级：面板 vhost > 标准目录
    for d in /www/server/panel/vhost/nginx /www/server/nginx/conf/vhost \
             /opt/1panel/apps/openresty/openresty/conf/conf.d \
             /usr/local/openresty/nginx/conf/conf.d \
             /etc/nginx/conf.d /etc/nginx/sites-available; do
      if [ -d "$d" ]; then NGINX_CONF_DIR="$d"; break; fi
    done
  fi

  if [ -z "$NGINX_BIN" ] && [ -d /www/server/panel ]; then
    PANEL_HINT="${PANEL_HINT:-宝塔}"
    NGINX_BIN="/www/server/nginx/sbin/nginx"
  fi

  if [ -z "$NGINX_CONF_DIR" ] && [ -n "$NGINX_BIN" ]; then
    # 从主配置里找 include 目录（取第一个含 *.conf 的目录）
    inc="$("$NGINX_BIN" -T 2>/dev/null | grep -oE 'include [^;]+\.conf;' | head -n1 | awk '{print $2}')"
    if [ -n "$inc" ]; then NGINX_CONF_DIR="$(dirname "$inc")"; fi
  fi

  if [ -z "$NGINX_CONF_DIR" ]; then
    ask "未识别 nginx 的 vhost 目录（宝塔/1Panel 路径各不同）。请输入 nginx.conf 中 include 的 conf 目录" ""; NGINX_CONF_DIR="$REPLY"
    [ -d "$NGINX_CONF_DIR" ] || die "目录不存在：$NGINX_CONF_DIR"
  fi
  if [ -z "$NGINX_BIN" ]; then
    ask "未找到 nginx 可执行文件，请输入完整路径（用于 -t 校验与 reload）" "nginx"; NGINX_BIN="$REPLY"
  fi

  info "nginx：二进制=$NGINX_BIN | vhost 目录=$NGINX_CONF_DIR${PANEL_HINT:+ | 面板=$PANEL_HINT}"
  save_state "PARAM_NGINX_BIN"   "$NGINX_BIN"
  save_state "PARAM_NGINX_CONF"  "$NGINX_CONF_DIR/$NGINX_CONF_NAME"

  # 无 nginx 时可自动安装（包管理安装后重新探测）
  if [ ! -x "$NGINX_BIN" ] && ! command -v nginx >/dev/null 2>&1; then
    if [ -z "$INSTALL_NGINX" ]; then
      ask "没有检测到 nginx，是否自动安装（前端静态文件需要它托管）？[yes/no]" "yes"; INSTALL_NGINX="$REPLY"
    fi
    if [ "$INSTALL_NGINX" = "yes" ]; then
      info "安装 nginx …"; pkg_update; pkg_install nginx
      NGINX_BIN="$(command -v nginx || echo /usr/sbin/nginx)"
      NGINX_CONF_DIR="$([ -d /etc/nginx/conf.d ] && echo /etc/nginx/conf.d || echo /etc/nginx/sites-available)"
      save_state "PARAM_NGINX_BIN"   "$NGINX_BIN"
      save_state "PARAM_NGINX_CONF"  "$NGINX_CONF_DIR/$NGINX_CONF_NAME"
    else
      warn "跳过 nginx 安装。前端静态文件在 $INSTALL_DIR/web/dist，请自行托管（宝塔用户：建站点后把配置粘进站点的 nginx 配置）"
      save_state "PARAM_NGINX_CONF" ""
    fi
  fi

  if [ -x "$NGINX_BIN" ] || command -v nginx >/dev/null 2>&1; then
    NGINX_SERVER_NAME="${DOMAIN:-_}"
    # web 的 vite base 固定为 /app/：站点根下建 app/ 软链指向 web/dist，
    # 这样 nginx 配置与 nginx.conf.example 同构（root 指向站点根，聊天在 /app/）。
    NGINX_ROOT="$INSTALL_DIR"
    if [ -d "$INSTALL_DIR/web/dist" ] && [ ! -e "$INSTALL_DIR/app" ]; then
      ln -s web/dist "$INSTALL_DIR/app"
    fi
    NGINX_TARGET="$NGINX_CONF_DIR/$NGINX_CONF_NAME"
    NGINX_CONF_PATH="$NGINX_TARGET"
    save_state "PARAM_NGINX_CONF" "$NGINX_TARGET"
    if [ -f "$NGINX_TARGET" ]; then
      cp -p "$NGINX_TARGET" "$NGINX_TARGET.bak.$(date +%Y%m%d%H%M%S)" || die "备份原 nginx 配置失败：$NGINX_TARGET"
    fi

    if [ "$NGINX_CONF_DIR" = "/etc/nginx/sites-available" ]; then
      ln -sf "$NGINX_TARGET" /etc/nginx/sites-enabled/modernchat.conf
      rm -f /etc/nginx/sites-enabled/default   # 移除发行版默认站点，避免抢占 80
    fi

    cat > "$NGINX_TARGET" <<NGX
# ModernChat —— $MANAGED_MARK（卸载请用 scripts/uninstall.sh）
upstream modernchat_backend { server 127.0.0.1:$BACKEND_PORT; }

server {
    listen $SITE_PORT;
    server_name $NGINX_SERVER_NAME;

    # 本脚本默认只生成 HTTP 站点。启用 TLS 后按 deploy/nginx.conf.example 再加：
    #   listen 443 ssl;  http2 on;             —— HTTP/2
    #   listen 443 quic reuseport;  http3 on;   —— HTTP/3（QUIC，另需放行 UDP 443）

    root $NGINX_ROOT;
    index index.html;

    # 安装目录包含 server/.env、日志与 data，禁止被当作静态资源下载。
    location ^~ /server/ { deny all; }
    location ^~ /data/   { deny all; }
    location ^~ /.git/   { deny all; }
    location ~ /\.env   { deny all; }

    gzip on;
    gzip_vary on;
    gzip_comp_level 6;
    gzip_min_length 1024;
    gzip_proxied any;
    gzip_types text/plain text/css text/javascript application/javascript application/json application/xml image/svg+xml text/markdown;
    gzip_static on;

    add_header X-Frame-Options "DENY" always;
    add_header X-Content-Type-Options "nosniff" always;
    add_header Referrer-Policy "no-referrer" always;
    add_header Permissions-Policy "geolocation=(), camera=(), microphone=()" always;

    # 只部署聊天（无官网）：根路径重定向到 /app/
    location = / {
        return 302 /app/;
    }

    # 聊天前端（web/dist 已在安装时软链到 \$NGINX_ROOT/app/）
    location /app/ {
        try_files \$uri \$uri/ /app/index.html;
        add_header Cache-Control "no-cache" always;
        add_header X-Frame-Options "DENY" always;
        add_header X-Content-Type-Options "nosniff" always;
        add_header Referrer-Policy "no-referrer" always;
        add_header Permissions-Policy "geolocation=(), camera=(), microphone=()" always;
    }

    # 带指纹的静态资源长缓存
    location ~* ^/app/assets/ {
        expires 30d;
        add_header Cache-Control "public, immutable";
        add_header X-Frame-Options "DENY" always;
        add_header X-Content-Type-Options "nosniff" always;
        add_header Referrer-Policy "no-referrer" always;
        add_header Permissions-Policy "geolocation=(), camera=(), microphone=()" always;
    }

    # Service Worker 必须禁用缓存
    location = /app/sw.js {
        add_header Cache-Control "no-cache, no-store, must-revalidate" always;
        add_header X-Content-Type-Options "nosniff" always;
    }

    # REST API
    location /api/ {
        proxy_pass http://modernchat_backend;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$remote_addr;
        # 若本机 nginx 上启用了 TLS，需把真实协议传给后端，否则登录 cookie 不带 Secure
        proxy_set_header X-Forwarded-Proto \$scheme;
        client_max_body_size 2m;
    }

    # 媒体上传（multipart）：应用侧 200 MB 天花板 + 余量，nginx 不放宽会先回 413
    location /api/upload {
        proxy_pass http://modernchat_backend;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$remote_addr;
        proxy_set_header X-Forwarded-Proto \$scheme;
        client_max_body_size 210m;
        proxy_request_buffering off;
    }

    # 本地存储的上传文件在 server/data/uploads，不在站点 root 下，且 /uploads 需要
    # 登录 cookie；交给 nginx 静态服务会 404，必须回源。
    location /uploads/ {
        proxy_pass http://modernchat_backend;
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        proxy_set_header X-Forwarded-For \$remote_addr;
        proxy_set_header X-Forwarded-Proto \$scheme;
    }

    # WebSocket（/ws：握手 + 升级；关闭访问日志防令牌泄露）
    location /ws {
        access_log off;
        proxy_pass http://modernchat_backend;
        proxy_http_version 1.1;
        proxy_set_header Upgrade \$http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host \$host;
        proxy_set_header X-Real-IP \$remote_addr;
        # 覆盖客户端自带的 XFF：边缘 nginx 只信真实对端地址。
        proxy_set_header X-Forwarded-For \$remote_addr;
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
    }
}
NGX

    "$NGINX_BIN" -t || die "nginx 配置校验失败：$NGINX_TARGET"
    # reload：优先二进制 -s reload（面板编译版通常不走 systemd）；失败再试 systemd；最后直接启动
    if "$NGINX_BIN" -s reload 2>/dev/null; then
      info "nginx 已平滑加载配置"
    elif command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files 2>/dev/null | grep -q '^nginx'; then
      systemctl enable --now nginx 2>/dev/null || true
      systemctl reload nginx || systemctl restart nginx
    else
      "$NGINX_BIN" || die "nginx 启动失败"
    fi
    info "nginx 已加载配置：$NGINX_TARGET"
    if [ -n "$PANEL_HINT" ]; then
      warn "检测到 $PANEL_HINT：站点已在 vhost 目录生效，但面板『网站』列表不会显示它（不影响使用）；卸载用 bash $INSTALL_DIR/scripts/uninstall.sh"
    fi
  fi
}
mark_stage nginx

# ============================================================================
# 阶段 8：防火墙
# ============================================================================
CURRENT_STAGE="防火墙(firewall)"
if command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q "Status: active"; then
  ufw allow "$SITE_PORT"/tcp >/dev/null 2>&1 && info "ufw 已放行 $SITE_PORT/tcp"
elif command -v firewall-cmd >/dev/null 2>&1 && firewall-cmd --state >/dev/null 2>&1; then
  firewall-cmd --permanent --add-port="${SITE_PORT}/tcp" >/dev/null 2>&1 && firewall-cmd --reload >/dev/null 2>&1 && info "firewalld 已放行 $SITE_PORT/tcp"
fi
# HTTP/3（QUIC）走 UDP 443，本脚本不启用 TLS 故不放行；启用 HTTPS + QUIC 时需另开：
#   ufw allow 443/udp   或   firewall-cmd --permanent --add-port=443/udp && firewall-cmd --reload
warn "云服务器还需在控制台安全组放行 ${SITE_PORT}/tcp（宝塔用户：安全 → 端口规则）"
mark_stage firewall

# ============================================================================
# 完成
# ============================================================================
save_state "STAGE_ALL" "done"
trap - ERR
info "全部阶段完成，日志：$LOG_FILE"
echo
printf "${C_G}=============================================================${C_0}\n"
printf "${C_G}  ModernChat 部署完成！${C_0}\n"
printf "${C_G}=============================================================${C_0}\n"
echo "  访问地址 ： $PUBLIC_URL"
echo "  首个账号 ： 打开上面地址直接注册，第一个注册的账号自动成为站长"
echo "  数据库   ： $DB_NAME @ $DB_HOST:$DB_PORT"
echo "  数据库账号： $DB_USER"
echo "  数据库密码： $DB_PASS   （已写入 $INSTALL_DIR/server/.env 的 DB_DSN，同时存于 $STATE_FILE，请妥善保管）"
if [ "$DB_MODE" = "auto" ] && [ -z "$DB_ROOT_PASS" ]; then
  echo "  MySQL root：本机免密（auth_socket），执行 sudo mysql 即可管理数据库"
  echo "             如需给 root 设密码：sudo mysql -e \"ALTER USER 'root'@'localhost' IDENTIFIED WITH caching_sha2_password BY '你的密码';\""
  echo "             （root 设密码不影响本应用运行——应用用的是上面的专用账号）"
fi
if [ "$RUN_MODE" = "systemd" ]; then
  echo "  服务管理 ： systemctl status|restart|stop modernchat@$BACKEND_PORT"
  echo "  图形化更新： 站长后台 → 在线更新（或命令行 bash $INSTALL_DIR/scripts/update.sh）"
else
  echo "  服务管理 ： nohup 模式（无 systemd）——停止：kill \$(cat $INSTALL_DIR/server/server.pid)；启动：cd $INSTALL_DIR/server && nohup ../bin/modernchat-server >> logs/server.out 2>&1 &"
fi
echo "  升级     ： 命令行 bash $INSTALL_DIR/scripts/update.sh（下载新发行包并重启）"
echo "  卸载     ： bash $INSTALL_DIR/scripts/uninstall.sh（停服务/删配置，可选删库删文件）"
echo "  后台地址 ： $PUBLIC_URL/admin（用站长账号登录后可见）"
echo
echo "  可选能力（后台 → 系统设置 里配置，即时生效）："
echo "    - SMTP 找回密码邮件 / Web Push / 对象存储 / Redis 限流共享"
echo
echo "  nginx 配置：${NGINX_CONF_PATH:-（未生成，见上方说明）}"
echo "  安装日志 ： $LOG_DIR/install-latest.log"
printf "${C_G}=============================================================${C_0}\n"
