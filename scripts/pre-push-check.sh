#!/usr/bin/env sh
# ============================================================
# 一键 push 前自检：按改动路径只跑与本次改动相关的检查组，
# 目标是让 PR 首推即绿，把「推 → 读 AI 意见 → 改 → 再推」的
# 返工循环压到 1 次。
#
# 分组语义与 .github/workflows/ci.yml 的 filter job 保持一致：
#   server:  改动命中 server/ 或 contracts/（后端 Go 检查）
#   web:     改动命中 web/ 或 contracts/（类型 / lint / 单测 / 分层 / 契约 schema）
#   website: 改动命中 website/（官网类型 / lint / i18n）
#   rust:    改动命中 agentd/（fmt / clippy / test）
#   nginx:   改动命中 deploy/（nginx -t，需 docker）
#   常跑:    版本一致性 / 契约金样本 / 插件市场 / 文档同步（四个 --check，快）
#
# 用法（任意目录执行，脚本自动回到仓库根）：
#   sh scripts/pre-push-check.sh              # 基线 origin/main（先 git fetch origin）
#   sh scripts/pre-push-check.sh <基线>       # 自定义基线（origin/main / main / 提交号）
#   RACE=1 sh scripts/pre-push-check.sh       # 后端加 go test -race（与 CI 同口径，较慢）
#   FULL=1 sh scripts/pre-push-check.sh       # 额外跑 web / website / WASI 构建（与 CI 同口径，较慢）
#
# 退出码：0 = 全部通过（或未触发检查组）；1 = 有检查失败；2 = 环境缺失（组被跳过）
#
# 说明：
# - Windows 用 Git Bash 执行（*.sh 由 .gitattributes 强制 LF）；E2E（Playwright）
#   不在本地自检范围（CI 冒烟 <1 分钟且非必过），push 前无需预跑。
# - 仅改 .github/workflows/*.yml（除 ci.yml）时本地只跑常跑组，与 CI filter 同口径；
#   改 ci.yml 或 .github/ 其他路径时应用组全开（fail-safe）。
# - PR 体量预警口径同 docs/collaboration/代码审查技能.md §5（20 文件 / 800 有效行）。
# ============================================================
set -u

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
cd "$ROOT" || exit 2

BASE="${1:-origin/main}"
RACE="${RACE:-0}"
FULL="${FULL:-0}"

if ! mb="$(git merge-base "$BASE" HEAD 2>/dev/null)"; then
  echo "[env] 无法以 $BASE 为基线：远端未 fetch 或分支不存在，请先 git fetch origin" >&2
  exit 2
fi
# git diff 自身失败（仓库损坏 / 索引锁）必须报错，不能把「取不到 diff」当成「无改动」放行
files="$(git diff --name-only "$mb" HEAD 2>/dev/null)" || {
  echo "[env] 取 $BASE..HEAD 的 diff 失败，自检中止（避免静默跳过所有检查组）" >&2
  exit 2
}
if [ -z "$files" ]; then
  echo "[ok] 相对 $BASE 无改动，无需自检"
  exit 0
fi

fail=0
envfail=0
pass() { printf '  ok   %s\n' "$1"; }
failmsg() { printf '  FAIL %s\n' "$1"; fail=1; }
envmsg() { printf '  env  %s（组跳过，CI 会兜底）\n' "$1"; envfail=1; }
# run <说明> <命令> [参数...]
run() {
  desc="$1"; shift
  if "$@"; then
    pass "$desc"
  else
    failmsg "$desc"
  fi
}

# ---------- PR 体量预警（有效改动 = 排除生成副本 / 锁文件 / 指纹） ----------
eff_files=0
eff_lines=0
while read -r ins del path; do
  [ -n "${path:-}" ] || continue
  [ "$ins" = "-" ] && ins=0
  [ "$del" = "-" ] && del=0
  case "$path" in
    website/public/content/*|contracts/*.sha256|*lock.json|*pnpm-lock.yaml|*yarn.lock|*Cargo.lock|*go.sum)
      continue ;;
  esac
  eff_files=$((eff_files + 1))
  eff_lines=$((eff_lines + ins + del))
done <<EOF
$(git diff --numstat "$mb" HEAD)
EOF
if [ "$eff_files" -gt 30 ] || [ "$eff_lines" -gt 1000 ]; then
  echo "[warn] 改动过大：${eff_files} 文件 / ${eff_lines} 有效行（超 30 文件或 1000 行，AI 审查会建议拆分，建议先拆 PR）"
elif [ "$eff_files" -gt 20 ] || [ "$eff_lines" -gt 800 ]; then
  echo "[warn] 改动偏大：${eff_files} 文件 / ${eff_lines} 有效行（超 20 文件或 800 行，小 PR 审得更快）"
fi

# ---------- 分组判定（与 ci.yml filter 一致） ----------
hit() { printf '%s\n' "$files" | grep -qE "$1"; }
server=false; web=false; website=false; rust=false; nginx=false
hit '^server/|^contracts/' && server=true
hit '^web/|^contracts/' && web=true
hit '^website/' && website=true
hit '^agentd/' && rust=true
hit '^deploy/' && nginx=true

# 与 ci.yml filter 一致：只改工作流定义时不触发应用组；
# ci.yml 自身或 .github/ 其他未知路径改动时全组（fail-safe）。
github_files="$(printf '%s\n' "$files" | grep '^\.github/' || true)"
if [ -n "$github_files" ]; then
  if printf '%s\n' "$github_files" | grep -qE '^\.github/workflows/ci\.yml$' ||
     [ -n "$(printf '%s\n' "$github_files" | grep -vE '^\.github/workflows/[A-Za-z0-9._-]+\.ya?ml$' || true)" ]; then
    server=true; web=true; website=true; rust=true; nginx=true
  fi
fi

echo "== 相对 $BASE 自检（${eff_files} 有效文件 / ${eff_lines} 有效行）=="

# ---------- 常跑组：四个一致性 --check（快） ----------
if ! command -v node >/dev/null 2>&1; then
  envmsg "node 不可用，常跑组与 web / website 组无法执行"
else
  echo "-- 常跑组（版本 / 契约 / 插件 / 文档同步）--"
  run "版本一致性 sh scripts/check-version.sh" sh scripts/check-version.sh
  run "契约金样本 node scripts/check-contracts.mjs --check" node scripts/check-contracts.mjs --check
  run "插件市场 node scripts/sync-plugins.mjs --check" node scripts/sync-plugins.mjs --check
  run "后端分层 node scripts/check-layers-server.mjs" node scripts/check-layers-server.mjs
  run "文档同步 node website/scripts/check-docs-sync.mjs（不一致时先跑 website/scripts/sync-docs.sh）" \
    node website/scripts/check-docs-sync.mjs
fi

# ---------- 后端组（server/ 或 contracts/ 命中） ----------
if $server; then
  echo "-- 后端组（Go）--"
  if ! command -v go >/dev/null 2>&1; then
    envmsg "go 工具链不可用"
  else
    if out="$(cd server && gofmt -l .)"; then
      if [ -n "$out" ]; then
        failmsg "gofmt -l .（未格式化，修复：cd server && gofmt -w .）"
        printf '%s\n' "$out" | sed 's/^/       /'
      else
        pass "gofmt -l ."
      fi
    else
      failmsg "gofmt 执行失败（cd server 或 gofmt 本身报错）"
    fi
    run "go vet ./..." sh -c 'cd server && go vet ./...'
    if [ "$RACE" = "1" ]; then
      run "go test -race ./...（RACE=1）" sh -c 'cd server && go test -race ./...'
    else
      run "go test ./...（竞态检测加 RACE=1）" sh -c 'cd server && go test ./...'
    fi
  fi
fi

# ---------- 前端组（web/ 或 contracts/ 命中） ----------
if $web; then
  echo "-- 前端组（web）--"
  if [ ! -d web/node_modules ]; then
    envmsg "web/node_modules 缺失，先在 web/ 下 npm ci"
  elif ! command -v npm >/dev/null 2>&1; then
    envmsg "npm 不可用"
  else
    run "web: npm run type-check" sh -c 'cd web && npm run type-check'
    # eslint 加 --cache：首次仍全量（约 30s），之后只查改动文件（缓存文件已在 .gitignore）
    run "web: npx oxlint . && npx eslint . --cache" sh -c 'cd web && npx oxlint . && npx eslint . --cache'
    run "web: npm test" sh -c 'cd web && npm test'
    run "内核分层 node scripts/check-layers.mjs" node scripts/check-layers.mjs
    run "web: npm run check:contracts" sh -c 'cd web && npm run check:contracts'
    [ "$FULL" = "1" ] && run "web: npm run build（FULL=1）" sh -c 'cd web && npm run build'
  fi
fi

# ---------- 官网组（website/ 命中） ----------
if $website; then
  echo "-- 官网组（website）--"
  if [ ! -d website/node_modules ]; then
    envmsg "website/node_modules 缺失，先在 website/ 下 npm ci"
  elif ! command -v npm >/dev/null 2>&1; then
    envmsg "npm 不可用"
  else
    run "website: npm run type-check" sh -c 'cd website && npm run type-check'
    run "website: npx oxlint . && npx eslint ." sh -c 'cd website && npx oxlint . && npx eslint .'
    run "website: node scripts/check-i18n.mjs" sh -c 'cd website && node scripts/check-i18n.mjs'
    [ "$FULL" = "1" ] && run "website: npm run build（FULL=1）" sh -c 'cd website && npm run build'
  fi
fi

# ---------- Rust agentd 组（agentd/ 命中） ----------
if $rust; then
  echo "-- Rust agentd 组 --"
  if ! command -v cargo >/dev/null 2>&1; then
    envmsg "cargo 不可用"
  else
    run "agentd: cargo fmt --all -- --check" sh -c 'cd agentd && cargo fmt --all -- --check'
    run "agentd: cargo clippy --all-targets -- -D warnings" sh -c 'cd agentd && cargo clippy --all-targets -- -D warnings'
    run "agentd: cargo test --all-targets" sh -c 'cd agentd && cargo test --all-targets'
    [ "$FULL" = "1" ] && run "agentd: WASI 工具构建（FULL=1）" \
      sh -c 'cd agentd && cargo build --release --target wasm32-wasip1 --manifest-path tools/echo-wasi/Cargo.toml \
             && cargo build --release --target wasm32-wasip1 --manifest-path tools/fill-wasi/Cargo.toml'
  fi
fi

# ---------- nginx 组（deploy/ 命中） ----------
if $nginx; then
  echo "-- nginx 组 --"
  if ! command -v docker >/dev/null 2>&1; then
    envmsg "docker 不可用，nginx -t 跳过（CI 会跑）"
  else
    run "nginx -t（裸机 + compose 两份示例，nginx:1.27-alpine）" sh -c '
      set -e
      mkdir -p /tmp/ngx/ssl
      openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
        -keyout /tmp/ngx/ssl/modernchat.key -out /tmp/ngx/ssl/modernchat.crt 2>/dev/null
      for conf in nginx.conf.example nginx.compose.conf; do
        printf "events {}\nhttp {\n    include /deploy/%s;\n}\n" "$conf" > /tmp/ngx/nginx.conf
        docker run --rm \
          -v "$PWD/deploy:/deploy:ro" \
          -v /tmp/ngx/nginx.conf:/etc/nginx/nginx.conf:ro \
          -v /tmp/ngx/ssl:/etc/nginx/ssl:ro \
          --add-host server:127.0.0.1 \
          nginx:1.27-alpine nginx -t
      done
    '
  fi
fi

echo
if [ "$fail" = "1" ]; then
  echo "[结果] 有自检未通过，请按 FAIL 项修复后重跑（现在推 CI 会红）"
  exit 1
fi
if [ "$envfail" = "1" ]; then
  echo "[结果] 部分组因环境缺失未跑（见 env 行）；推上去由 CI 全量兜底"
  exit 2
fi
echo "[结果] push 前自检全部通过，可以推送"
exit 0
