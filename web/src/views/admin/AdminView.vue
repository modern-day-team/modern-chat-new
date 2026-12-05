<script setup lang="ts">
import UiInputNumber from '@/components/ui/UiInputNumber.vue'
import UiSelect from '@/components/ui/UiSelect.vue'
import UiDialog from '@/components/ui/UiDialog.vue'
import OwnerTransferPanel from '@/components/admin/OwnerTransferPanel.vue'
import UiButton from '@/components/ui/UiButton.vue'
import UiInput from '@/components/ui/UiInput.vue'
import UiSwitch from '@/components/ui/UiSwitch.vue'
import UiTag from '@/components/ui/UiTag.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, type Component } from 'vue'
import { useRouter } from 'vue-router'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import { Table as TTable } from 'tdesign-vue-next'
import {
  ArrowLeftIcon,
  ChatIcon,
  DashboardIcon,
  DesktopIcon,
  ExtensionIcon,
  LockOnIcon,
  NotificationIcon,
  RefreshIcon,
  SearchIcon,
  ServerIcon,
  SettingIcon,
  UserIcon,
} from 'tdesign-icons-vue-next'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import AdminGroupsPanel from '@/views/admin/AdminGroupsPanel.vue'
import { ApiError } from '@/core/network/http'
import { useAppI18n } from '@/composables/useAppI18n'
import { markAnnouncementSeen } from '@/composables/announcement'
import { formatLocaleDateTime, formatMonthDayHm } from '@/composables/format'
import { copyText } from '@/composables/clipboard'
import {
  adminApi,
  systemApi,
  type AdminAudit,
  type AdminPluginRow,
  type AdminSettingsPayload,
  type AdminStats,
  type AdminUpdateCheck,
  type AdminUpdateJob,
  type AdminUpdateLogWindow,
  type S3ProviderView,
  type AdminUpdateStatus,
  type AdminUserDetail,
  type AdminUserRow,
  type BackupFile,
  type InviteCode,
  type MailTemplateItem,
  type ServerPluginRow,
  type StorageStats,
  type VersionInfo,
} from '@/core/network/endpoints'
import { useAuthStore } from '@/stores/auth'

const router = useRouter()
const auth = useAuthStore()
const { t, te } = useAppI18n()

type AdminTab = 'users' | 'groups' | 'plugins' | 'serverPlugins' | 'audits' | 'invites' | 'settings' | 'updates'
const tab = ref<AdminTab>('users')

const tabIcons: Record<AdminTab, Component> = {
  users: UserIcon,
  groups: ChatIcon,
  plugins: ExtensionIcon,
  serverPlugins: ServerIcon,
  audits: DashboardIcon,
  invites: NotificationIcon,
  settings: SettingIcon,
  updates: RefreshIcon,
}

/**
 * 页签切换。
 * 这里不用 TDesign Tabs：四个页签里各有一张表格，Tabs 会同时挂载全部面板，
 * 点击切换时所有表格都会重渲染（隐藏面板还要做宽度测量），在低配机器 / 大数据量下
 * 会造成明显的卡顿甚至页面无响应。改用轻量页签 + v-if 只挂载当前面板。
 */
const settingsLoaded = ref(false)
const settingsLoading = ref(false)
/** 设置加载失败：此时表单里全是默认值，保存会覆盖线上配置，必须锁住保存 */
const settingsLoadFailed = ref(false)

function switchTab(next: AdminTab) {
  if (tab.value === next) return
  // 切换时先清掉上一条请求的 loading：请求若被代理/扩展挂住，
  // 表格的遮罩会跟着页签一起残留，看起来像「一直转圈」。
  loading.value = false
  pluginsLoading.value = false
  serverPluginsLoading.value = false
  auditsLoading.value = false
  tab.value = next
  // 数据按页签懒加载：打开页面时只拉当前页签需要的内容，减少首屏请求与渲染压力
  if (next === 'plugins') void fetchPlugins()
  if (next === 'serverPlugins') void fetchServerPlugins()
  // 审计记录会随操作持续增长，进入页签时重新拉取，避免显示旧数据
  if (next === 'audits') void fetchAudits()
  if (next === 'invites') void fetchInvites()
  // 设置只加载一次：反复拉取会把用户尚未保存的修改覆盖掉
  if (next === 'settings' && !settingsLoaded.value && !settingsLoading.value) {
    void fetchSettings()
    void loadStorageProviders()
    void fetchMailTemplates()
  }
  // 更新页签：进入时拉状态（available/phase 决定界面形态）+ 历史任务
  if (next === 'updates') {
    logPinned.value = true
    selectedJobId.value = ''
    logNotice.value = ''
    void fetchUpdateStatus()
    void fetchUpdateJobs()
  } else if (next === 'settings') {
    // 系统设置页也放「实时编译更新」开关：需要 watch 状态，但不需要日志/任务列表
    void fetchUpdateStatus()
  } else {
    stopUpdatePolling()
  }
}

const tabItems = computed<Array<{ value: AdminTab; label: string; icon: Component }>>(() => [
  { value: 'users', label: t('admin.tabUsers'), icon: tabIcons.users },
  { value: 'groups', label: t('admin.tabGroups'), icon: tabIcons.groups },
  { value: 'plugins', label: t('admin.tabPlugins'), icon: tabIcons.plugins },
  { value: 'serverPlugins', label: t('admin.tabServerPlugins'), icon: tabIcons.serverPlugins },
  { value: 'audits', label: t('admin.tabAudits'), icon: tabIcons.audits },
  { value: 'invites', label: t('admin.tabInvites'), icon: tabIcons.invites },
  { value: 'settings', label: t('admin.tabSettings'), icon: tabIcons.settings },
  { value: 'updates', label: t('admin.tabUpdates'), icon: tabIcons.updates },
])

const panelMeta = computed(() => {
  const meta: Record<AdminTab, { title: string; hint: string }> = {
    users: { title: t('admin.tabUsers'), hint: t('admin.usersDesc') },
    groups: { title: t('admin.tabGroups'), hint: '' },
    plugins: { title: t('admin.tabPlugins'), hint: t('admin.pluginsDesc') },
    serverPlugins: { title: t('admin.tabServerPlugins'), hint: t('admin.serverPluginsDesc') },
    audits: { title: t('admin.tabAudits'), hint: t('admin.auditsDesc') },
    invites: { title: t('admin.tabInvites'), hint: t('admin.invitesDesc') },
    settings: { title: t('admin.tabSettings'), hint: t('admin.settingsPanelDesc') },
    updates: { title: t('admin.tabUpdates'), hint: t('admin.updatesDesc') },
  }
  return meta[tab.value]
})

const panelCount = computed<number | null>(() => {
  switch (tab.value) {
    case 'users':
      return pagination.value.total
    case 'plugins':
      return pluginPagination.value.total
    case 'serverPlugins':
      return serverPlugins.value.length
    case 'audits':
      return auditPagination.value.total
    case 'invites':
      return invites.value.length
    default:
      return null
  }
})

// ---- 注册邀请码 ----
const invites = ref<InviteCode[]>([])
const invitesLoading = ref(false)
const inviteForm = reactive({ maxUses: 1, expiresDays: 7, count: 1 })

async function fetchInvites() {
  invitesLoading.value = true
  try {
    const list = await adminApi.invites()
    invites.value = Array.isArray(list) ? list : []
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    invitesLoading.value = false
  }
}

async function createInvites() {
  try {
    const created = await adminApi.createInvites({
      maxUses: inviteForm.maxUses,
      expiresDays: inviteForm.expiresDays,
      count: inviteForm.count,
    })
    invites.value = [...(Array.isArray(created) ? created : []), ...invites.value]
    void MessagePlugin.success(t('admin.inviteCreated', { n: created?.length ?? 0 }))
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function toggleInvite(row: InviteCode) {
  try {
    await adminApi.disableInvite(row.id, !row.disabled)
    row.disabled = !row.disabled
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function copyInvite(code: string) {
  const ok = await copyText(code)
  if (ok) void MessagePlugin.success(t('admin.inviteCopied'))
  else void MessagePlugin.error(t('admin.inviteCopyFailed'))
}

function inviteExpired(row: InviteCode): boolean {
  if (!row.expiresAt) return false
  return new Date(row.expiresAt).getTime() <= Date.now()
}

function fmtInviteDate(s: string | null): string {
  if (!s) return t('admin.inviteNeverExpires')
  return formatMonthDayHm(s)
}

// ---- 全站公告 ----
const announceText = ref('')
const announceSending = ref(false)

// ---- 系统设置（SMTP / Redis / 对象存储）----

const savingSettings = ref(false)
const testingSMTP = ref(false)
const testEmail = ref('')
/** 服务器实际生效状态（与表单值不是一回事：Redis 改了要重启才生效） */
const settingsMeta = ref({ smtpEnabled: false, redisEnabled: false, storageApplied: false })
/** 密钥字段是否已设置：接口只回 hasXxx，密码框永远空白，不提示的话站长无从判断 */
const secretMeta = ref({ smtpPass: false, smtpApiKey: false, sesSecretKey: false, redisPass: false, storageKey: false })

const storageProviders = ref<S3ProviderView[]>([])
const testingStorage = ref(false)

async function loadStorageProviders() {
  try {
    storageProviders.value = (await adminApi.storageProviders()).providers
  } catch {
    // 自检非关键路径：失败时不阻断设置页，下拉保留默认的 custom
  }
}

/** 选择服务商时自动填 region / endpoint 占位（用户仍可覆盖） */
function onStorageProviderChange(id: string) {
  const p = storageProviders.value.find((x) => x.id === id)
  if (!p) return
  if (!settingsForm.value.storage.region) settingsForm.value.storage.region = p.defaultRegion
  if (!settingsForm.value.storage.endpoint && p.endpointTemplate) {
    settingsForm.value.storage.endpoint = p.endpointTemplate.replace(
      '{region}',
      settingsForm.value.storage.region,
    )
  }
}

async function testStorageConnection() {
  testingStorage.value = true
  try {
    await adminApi.testStorage()
    void MessagePlugin.success(t('admin.testStorageOk'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    testingStorage.value = false
  }
}
const settingsForm = ref<AdminSettingsPayload>({
  smtp: {
    provider: 'smtp', apiUrl: '', apiKey: '',
    sesSecretId: '', sesSecretKey: '', sesRegion: 'ap-hongkong', sesTemplateId: '', sesResetTemplateId: '', sesLoginTemplateId: '', sesNoticeTemplateId: '', sesAnnounceTemplateId: '',
    host: '', port: '465', user: '', from: '', pass: '',
    noticeDedupMinutes: 5, dailyLimit: 50, intervalSeconds: 60,
  },
  redis: { addr: '', db: '0', pass: '' },
  storage: {
    provider: 'custom',
    endpoint: '',
    region: '',
    bucket: '',
    accessKey: '',
    secretKey: '',
    publicBase: '',
  },
  site: {
    name: 'ModernChat',
    allowRegister: true,
    maintenanceMode: false,
    maintenanceMessage: '',
    requireInviteCode: false,
    requireEmailVerify: true,
    callEnabled: true,
  },
  chat: { maxMessageLength: 1000, recallMinutes: 2, maxGroupMembers: 200, blockedWords: '' },
  upload: { maxImageMB: 8, maxAudioMB: 5, maxFileMB: 20, maxVideoMB: 30, maxStorageMB: 0 },
  security: { loginMaxAttempts: 5, loginLockMinutes: 15 },
})

/**
 * 建议的 nginx client_max_body_size。
 * 上传上限可以在后台调，但 nginx 那一层不归我们管——超了会直接 413，
 * 而 413 是 nginx 返回的，用户在应用里只会看到「上传失败」，很难联想到配置。
 */
const nginxBodyHint = computed(() => {
  const max = Math.max(
    settingsForm.value.upload.maxImageMB,
    settingsForm.value.upload.maxAudioMB,
    settingsForm.value.upload.maxFileMB,
    settingsForm.value.upload.maxVideoMB,
  )
  return max + 2
})

async function fetchSettings() {
  settingsLoading.value = true
  try {
    const s = await adminApi.settings()
    settingsForm.value = {
      smtp: {
        provider: s.smtp.provider || 'smtp',
        apiUrl: s.smtp.apiUrl,
        apiKey: '',
        sesSecretId: s.smtp.sesSecretId || '',
        sesSecretKey: '',
        sesRegion: s.smtp.sesRegion || 'ap-hongkong',
        sesTemplateId: s.smtp.sesTemplateId || '',
        sesResetTemplateId: s.smtp.sesResetTemplateId || '',
        sesLoginTemplateId: s.smtp.sesLoginTemplateId || '',
        sesNoticeTemplateId: s.smtp.sesNoticeTemplateId || '',
        sesAnnounceTemplateId: s.smtp.sesAnnounceTemplateId || '',
        host: s.smtp.host,
        port: s.smtp.port || '465',
        user: s.smtp.user,
        from: s.smtp.from,
        // 密码永不回显：留空 = 不修改
        pass: '',
        noticeDedupMinutes: s.smtp.noticeDedupMinutes ?? 5,
        dailyLimit: s.smtp.dailyLimit ?? 50,
        intervalSeconds: s.smtp.intervalSeconds ?? 60,
      },
      redis: { addr: s.redis.addr, db: s.redis.db || '0', pass: '' },
      storage: {
        provider: s.storage.provider || 'custom',
        endpoint: s.storage.endpoint,
        region: s.storage.region,
        bucket: s.storage.bucket,
        accessKey: s.storage.accessKey,
        secretKey: '',
        publicBase: s.storage.publicBase,
      },
      site: { ...s.site },
      chat: { ...s.chat },
      upload: { ...s.upload },
      security: { ...s.security },
    }
    void loadStorageStats()
    void loadBackups()
    settingsMeta.value = {
      smtpEnabled: s.smtpEnabled,
      redisEnabled: s.redisEnabled,
      storageApplied: s.storageApplied,
    }
    secretMeta.value = {
      smtpPass: s.smtp.hasPass,
      smtpApiKey: s.smtp.hasApiKey,
      sesSecretKey: s.smtp.hasSesSecretKey,
      redisPass: s.redis.hasPass,
      storageKey: s.storage.hasSecretKey,
    }
    settingsLoaded.value = true
    settingsLoadFailed.value = false
  } catch (e) {
    // 关键：加载失败时表单里全是硬编码默认值（站点名、注册开关、上传上限…），
    // 若此时允许保存，会把线上真实配置整份覆盖掉
    settingsLoaded.value = false
    settingsLoadFailed.value = true
    void MessagePlugin.error(te(e))
  } finally {
    settingsLoading.value = false
  }
}

// ---- 运维：附件统计 / 孤儿清理 / 数据库备份 ----
const storageStats = ref<StorageStats | null>(null)
const backupDir = ref('')
const backups = ref<BackupFile[]>([])
const storageBusy = ref(false)
const backupBusy = ref(false)

// ---- 在线更新（图形化） ----
const updateStatus = ref<AdminUpdateStatus | null>(null)
const updateCheck = ref<AdminUpdateCheck | null>(null)
const updateChecking = ref(false)
const updateStarting = ref(false)
/** 安装模式：release = 直接下载发行包；source = 拉源码本地编译 */
const updateMode = ref('release')
/** 状态接口失败：必须显式给错误态 + 重试，否则页签永远停在「加载中」 */
const updateLoadFailed = ref(false)
const updateLoadError = ref('')
let updateTimer: ReturnType<typeof setTimeout> | null = null

const updateBusy = computed(() => updateStatus.value?.busy === true)
const updateAvailable = computed(() => updateStatus.value?.available === true)
/** 显示的版本信息：更新前用 buildInfo（tag · commit），更新完成后用服务端返回的新值 */
const updateVersionText = computed(() => {
  const s = updateStatus.value
  if (s && s.version && s.version !== 'dev') return `${s.version} · ${s.commit}`
  return buildInfo.value ? `${buildInfo.value.version} · ${buildInfo.value.commit}` : '—'
})

/** 自动更新的 RFC3339 时间转本地可读串；空值给占位符 */
function formatAutoTime(iso?: string): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}/${pad(d.getMonth() + 1)}/${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

// ---- 实时源码更新 / 日志窗口 / 任务历史 ----
/** 日志窗口前端兜底上限：后端已限 30 行，这里再裁一次，避免 DOM 无限累积 */
const UPDATE_LOG_LIMIT = 30
const updateLog = ref<AdminUpdateLogWindow | null>(null)
/** true = 跟随最新窗口（每轮 status 覆盖）；false = 正在看更早的一页 */
const logPinned = ref(true)
const logNotice = ref('')
const logLoading = ref(false)
const logEl = ref<HTMLElement | null>(null)
const updateJobs = ref<AdminUpdateJob[]>([])
const selectedJobId = ref('')
const jobLog = ref<AdminUpdateLogWindow | null>(null)
const jobLogNotice = ref('')
const jobLogLoading = ref(false)
const watchVisible = ref(false)
const watchPassword = ref('')
const watchSubmitting = ref(false)

// 启用实时源码更新的双重确认：风险提示（60 秒冷静倒计时）→ 密码确认（10 秒冷静倒计时）
const WATCH_WARN_COOLDOWN_SECONDS = 60
const WATCH_PASSWORD_COOLDOWN_SECONDS = 10
const watchWarnVisible = ref(false)
const watchWarnSeconds = ref(0)
const watchConfirmSeconds = ref(0)
let watchWarnTimer: ReturnType<typeof setInterval> | null = null
let watchConfirmTimer: ReturnType<typeof setInterval> | null = null

function stopWatchWarnTimer() {
  if (watchWarnTimer) {
    clearInterval(watchWarnTimer)
    watchWarnTimer = null
  }
}

function stopWatchConfirmTimer() {
  if (watchConfirmTimer) {
    clearInterval(watchConfirmTimer)
    watchConfirmTimer = null
  }
}

function startWatchWarnCountdown() {
  stopWatchWarnTimer()
  watchWarnSeconds.value = WATCH_WARN_COOLDOWN_SECONDS
  watchWarnTimer = setInterval(() => {
    if (watchWarnSeconds.value <= 1) {
      watchWarnSeconds.value = 0
      stopWatchWarnTimer()
    } else {
      watchWarnSeconds.value -= 1
    }
  }, 1000)
}

function startWatchConfirmCountdown() {
  stopWatchConfirmTimer()
  watchConfirmSeconds.value = WATCH_PASSWORD_COOLDOWN_SECONDS
  watchConfirmTimer = setInterval(() => {
    if (watchConfirmSeconds.value <= 1) {
      watchConfirmSeconds.value = 0
      stopWatchConfirmTimer()
    } else {
      watchConfirmSeconds.value -= 1
    }
  }, 1000)
}

function closeWatchWarn() {
  watchWarnVisible.value = false
  watchWarnSeconds.value = 0
  stopWatchWarnTimer()
}

/** 风险提示通过后，才进入密码确认，并从 10 秒冷静倒计时开始 */
function confirmWatchWarn() {
  if (watchWarnSeconds.value > 0) return
  closeWatchWarn()
  watchVisible.value = true
  startWatchConfirmCountdown()
}

function closeWatchPassword() {
  watchPassword.value = ''
  watchConfirmSeconds.value = 0
  stopWatchConfirmTimer()
}

const watchWarnConfirmLabel = computed(() =>
  watchWarnSeconds.value > 0
    ? t('admin.updateWatchWarnConfirmWait', { seconds: watchWarnSeconds.value })
    : t('admin.updateWatchWarnConfirm'),
)

const watchPasswordConfirmLabel = computed(() => {
  if (watchPurpose.value !== 'watch') return t('common.confirm')
  if (watchConfirmSeconds.value > 0) {
    return t('admin.updateWatchPasswordConfirmWait', { seconds: watchConfirmSeconds.value })
  }
  return t('admin.updateWatchEnableSubmit')
})

onBeforeUnmount(() => {
  stopWatchWarnTimer()
  stopWatchConfirmTimer()
})

const watchState = computed(() => updateStatus.value?.watch ?? null)
/** 实时源码更新已开启：原更新逻辑（更新方式/检查/开始更新）与自动更新一律不可用 */
const watchActive = computed(() => watchState.value?.enabled === true)

/** 窗口规范化：只保留最后 30 行；分页游标仍以服务端窗口为准 */
function useLogWindow(win: AdminUpdateLogWindow): AdminUpdateLogWindow {
  const lines = (win.lines ?? []).slice(-UPDATE_LOG_LIMIT)
  return {
    start: Math.max(0, (win.end ?? lines.length) - lines.length),
    end: win.end ?? lines.length,
    total: win.total ?? lines.length,
    more: win.more === true,
    lines,
  }
}

function scrollLogToBottom() {
  void nextTick(() => {
    if (logEl.value) logEl.value.scrollTop = logEl.value.scrollHeight
  })
}

/** status 轮询带来的最新窗口：仅在「跟随最新」且未选中历史任务时覆盖显示 */
function syncLogFromStatus() {
  if (!logPinned.value || selectedJobId.value) return
  const win = updateStatus.value?.log
  if (!win) return
  updateLog.value = useLogWindow(win)
  scrollLogToBottom()
}

async function fetchUpdateJobs() {
  try {
    const res = await adminApi.updateJobs(10)
    updateJobs.value = (res.jobs ?? []).slice(0, 10)
  } catch {
    // 历史列表失败不影响主面板；下一轮轮询/刷新会重试
  }
}

/** 加载更早一页：先卸载当前已加载行，再装载上一页窗口（控制内存） */
async function loadOlderLog() {
  const cur = updateLog.value
  if (!cur || !cur.more || logLoading.value) return
  logLoading.value = true
  try {
    const win = await adminApi.updateLog(cur.start, UPDATE_LOG_LIMIT)
    const unloaded = cur.lines.length
    updateLog.value = null
    logPinned.value = false
    const next = useLogWindow(win)
    updateLog.value = next
    logNotice.value = t('admin.updateLogPaged', {
      unloaded,
      loaded: next.lines.length,
      total: next.total,
    })
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    logLoading.value = false
  }
}

async function backToLatestLog() {
  if (logLoading.value) return
  logLoading.value = true
  try {
    const win = await adminApi.updateLog(0, UPDATE_LOG_LIMIT)
    updateLog.value = useLogWindow(win)
    logPinned.value = true
    logNotice.value = ''
    scrollLogToBottom()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    logLoading.value = false
  }
}

/** 点历史任务：加载该任务的日志窗口（仍只展示 30 行，可继续向前分页） */
async function selectJob(job: AdminUpdateJob) {
  selectedJobId.value = job.id
  jobLogNotice.value = ''
  try {
    const win = await adminApi.updateJobLog(job.id, 0, UPDATE_LOG_LIMIT)
    jobLog.value = useLogWindow(win)
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function loadOlderJobLog() {
  const cur = jobLog.value
  if (!cur || !cur.more || jobLogLoading.value || !selectedJobId.value) return
  jobLogLoading.value = true
  try {
    const win = await adminApi.updateJobLog(selectedJobId.value, cur.start, UPDATE_LOG_LIMIT)
    const unloaded = cur.lines.length
    jobLog.value = null
    const next = useLogWindow(win)
    jobLog.value = next
    jobLogNotice.value = t('admin.updateLogPaged', {
      unloaded,
      loaded: next.lines.length,
      total: next.total,
    })
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    jobLogLoading.value = false
  }
}

function closeJobLog() {
  selectedJobId.value = ''
  jobLog.value = null
  jobLogNotice.value = ''
}

/** 密码对话框两用：启用实时源码更新 / 启用自动更新（都要求站长 + 登录密码） */
const watchPurpose = ref<'watch' | 'auto'>('watch')

function openWatchDialog() {
  watchPurpose.value = 'watch'
  watchPassword.value = ''
  watchConfirmSeconds.value = 0
  stopWatchConfirmTimer()
  // 先弹风险提示，必须等 60 秒冷静倒计时结束才能继续
  watchWarnVisible.value = true
  startWatchWarnCountdown()
}

function openAutoDialog() {
  watchPurpose.value = 'auto'
  watchPassword.value = ''
  watchConfirmSeconds.value = 0
  stopWatchConfirmTimer()
  watchVisible.value = true
}

async function disableAutoUpdate() {
  try {
    await adminApi.updateAutoDisable()
    void MessagePlugin.success(t('admin.autoUpdateDisabled'))
    await fetchUpdateStatus()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

/** 启用实时源码更新：后端要求站长 + 当前登录密码，这里只负责提交与错误展示 */
async function submitWatchEnable() {
  if (watchSubmitting.value) return
  if (watchPurpose.value === 'watch' && watchConfirmSeconds.value > 0) return
  if (!watchPassword.value) {
    void MessagePlugin.warning(t('admin.updateWatchPasswordRequired'))
    return
  }
  watchSubmitting.value = true
  try {
    if (watchPurpose.value === 'auto') {
      await adminApi.updateAutoEnable(watchPassword.value)
    } else {
      await adminApi.updateWatchEnable(watchPassword.value)
    }
    closeWatchPassword()
    watchVisible.value = false
    void MessagePlugin.success(
      t(watchPurpose.value === 'auto' ? 'admin.autoUpdateEnabled' : 'admin.updateWatchEnabled'),
    )
    await fetchUpdateStatus()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    watchSubmitting.value = false
  }
}

async function disableWatch() {
  try {
    await adminApi.updateWatchDisable()
    void MessagePlugin.success(t('admin.updateWatchDisabled'))
    await fetchUpdateStatus()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

function stopUpdatePolling() {
  if (updateTimer) {
    clearTimeout(updateTimer)
    updateTimer = null
  }
}

/** 只要停留在更新/系统设置页签就每 2 秒轮询（watcher 状态实时刷新）；离开页签立即停 */
function scheduleUpdatePolling() {
  stopUpdatePolling()
  if (tab.value !== 'updates' && tab.value !== 'settings') return
  updateTimer = setTimeout(() => {
    void fetchUpdateStatus()
  }, 2000)
}

async function fetchUpdateStatus() {
  const prev = updateStatus.value
  try {
    updateStatus.value = await adminApi.updateStatus()
    // 首次加载时用服务端检测到的部署方式初始化模式选择
    if (!prev && (updateStatus.value.mode === 'release' || updateStatus.value.mode === 'source')) {
      updateMode.value = updateStatus.value.mode
    }
    updateLoadFailed.value = false
    updateLoadError.value = ''
    syncLogFromStatus()
    // 任务从 busy 结束：刷新任务历史，让新任务立即出现在列表里
    if (prev?.busy === true && !updateStatus.value.busy) void fetchUpdateJobs()
  } catch (e) {
    // 重启期间后端短暂不可达：静默等待自动重连，不弹错误、不打断轮询
    if (prev?.phase === 'restarting') {
      scheduleUpdatePolling()
      return
    }
    const firstFailure = !updateLoadFailed.value
    updateLoadFailed.value = true
    updateLoadError.value = te(e)
    // 404 几乎必然是后端版本过旧（不含 update 接口）：给明确指引而不是笼统错误
    if (e instanceof ApiError && e.status === 404) {
      updateLoadError.value = t('admin.updateBackendOld')
      if (firstFailure) void MessagePlugin.warning(updateLoadError.value)
    } else if (firstFailure) {
      void MessagePlugin.error(te(e))
    }
    scheduleUpdatePolling()
    return
  }
  scheduleUpdatePolling()
}

async function checkUpdate() {
  updateChecking.value = true
  try {
    updateCheck.value = await adminApi.updateCheck(updateMode.value)
    if (updateCheck.value.upToDate) {
      void MessagePlugin.success(t('admin.updateUpToDate'))
    }
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    updateChecking.value = false
  }
}

function startUpdate() {
  const dlg = DialogPlugin.confirm({
    header: t('admin.updateConfirmTitle'),
    body: t('admin.updateConfirmBody'),
    confirmBtn: { content: t('admin.updateStart'), theme: 'primary' },
    cancelBtn: t('common.cancel'),
    onConfirm: async () => {
      updateStarting.value = true
      try {
        // 记住站长的选择（持久化到服务端 DATA_DIR/logs/update-mode），失败不阻断本次更新
        await adminApi.updateSetMode(updateMode.value).catch(() => {})
        await adminApi.updateStart(updateMode.value)
        updateCheck.value = null
        await fetchUpdateStatus()
        scheduleUpdatePolling()
        void MessagePlugin.success(t('admin.updateStarted'))
        dlg.destroy()
      } catch (e) {
        void MessagePlugin.error(te(e))
        updateStarting.value = false
        dlg.destroy()
      }
    },
    onClose: () => dlg.destroy(),
  })
}

onBeforeUnmount(stopUpdatePolling)


function fmtBytes(n: number): string {
  if (!n) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

async function loadStorageStats() {
  try {
    storageStats.value = await adminApi.storageStats()
  } catch {
    /* 忽略：运维信息属于辅助展示 */
  }
}

async function loadBackups() {
  try {
    const r = await adminApi.backups()
    backupDir.value = r.dir
    backups.value = r.backups ?? []
  } catch {
    /* 忽略 */
  }
}

async function gcStorage(dryRun: boolean) {
  if (!dryRun) {
    const confirmed = await new Promise<boolean>((resolve) => {
      const dlg = DialogPlugin.confirm({
        header: t('admin.gcRun'),
        body: t('admin.gcConfirm'),
        theme: 'warning',
        onConfirm: () => {
          dlg.destroy()
          resolve(true)
        },
        onClose: () => {
          dlg.destroy()
          resolve(false)
        },
      })
    })
    if (!confirmed) return
  }
  storageBusy.value = true
  try {
    const r = await adminApi.gcStorage(dryRun)
    void MessagePlugin.success(
      dryRun
        ? t('admin.gcDryRunOk', { n: r.deleted })
        : t('admin.gcOk', { n: r.deleted, size: fmtBytes(r.freedBytes) }),
    )
    await loadStorageStats()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    storageBusy.value = false
  }
}

async function doBackup() {
  backupBusy.value = true
  try {
    const r = await adminApi.runBackup()
    void MessagePlugin.success(t('admin.backupOk', { file: r.file }))
    await loadBackups()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    backupBusy.value = false
  }
}

async function saveSettings() {
  // 兜底：没成功加载过就不允许提交（表单内容不可信）
  if (!settingsLoaded.value) {
    void MessagePlugin.warning(t('admin.settingsNotLoaded'))
    return
  }
  savingSettings.value = true
  try {
    const r = await adminApi.saveSettings(settingsForm.value)
    void MessagePlugin.success(
      r.redisNeedsRestart ? t('admin.settingsSavedNeedRestart') : t('admin.settingsSaved'),
    )
    // 保存后清空密码输入框（已落库，不需要留在表单里）
    settingsForm.value.smtp.pass = ''
    settingsForm.value.smtp.apiKey = ''
    settingsForm.value.smtp.sesSecretKey = ''
    settingsForm.value.redis.pass = ''
    settingsForm.value.storage.secretKey = ''
    await fetchSettings()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    savingSettings.value = false
  }
}

async function sendTestMail() {
  const to = testEmail.value.trim()
  if (!to) return
  testingSMTP.value = true
  try {
    await adminApi.testSMTP(to)
    void MessagePlugin.success(t('admin.testMailOk'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    testingSMTP.value = false
  }
}

// ---- 邮件模板（SMTP 通道的本地 HTML：缺失自动从云端下载）----
const mailTemplates = ref<MailTemplateItem[]>([])
const mailTemplatesLoading = ref(false)
const mailTemplateSyncing = ref(false)
const mailTemplateSyncingKind = ref('')
const mailTemplateStatus = ref('')

async function fetchMailTemplates() {
  mailTemplatesLoading.value = true
  try {
    mailTemplates.value = (await adminApi.mailTemplates()).items
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    mailTemplatesLoading.value = false
  }
}

/** 逐类同步：进度实时回传给按钮旁文案，全部完成后显示「下载完成」。 */
async function syncMailTemplates(kinds: string[]) {
  if (mailTemplateSyncing.value || kinds.length === 0) return
  mailTemplateSyncing.value = true
  mailTemplateSyncingKind.value = kinds.length === 1 ? (kinds[0] ?? '') : ''
  const failed: string[] = []
  mailTemplateStatus.value = t('admin.mailTemplateSyncing', { done: 0, total: kinds.length })
  try {
    for (const [i, kind] of kinds.entries()) {
      mailTemplateStatus.value = t('admin.mailTemplateSyncing', { done: i, total: kinds.length })
      try {
        const res = await adminApi.syncMailTemplates(kind)
        if (res.items.some((it) => it.status === 'failed')) failed.push(kind)
      } catch {
        failed.push(kind)
      }
    }
    mailTemplateStatus.value = failed.length
      ? t('admin.mailTemplateSyncFailed', { total: kinds.length, failed: failed.length })
      : t('admin.mailTemplateSyncDone', { total: kinds.length })
    await fetchMailTemplates()
  } finally {
    mailTemplateSyncing.value = false
    mailTemplateSyncingKind.value = ''
  }
}

const syncAllMailTemplates = () => syncMailTemplates(mailTemplates.value.map((it) => it.kind))
const syncOneMailTemplate = (kind: string) => syncMailTemplates([kind])

// ---- 操作审计 ----
const audits = ref<AdminAudit[]>([])
const auditsLoading = ref(false)
const auditPagination = ref({ current: 1, pageSize: 20, total: 0 })

const loading = ref(false)
const users = ref<AdminUserRow[]>([])
const pagination = ref({ current: 1, pageSize: 20, total: 0 })

// ---- 插件聚合管理 ----
const pluginsLoading = ref(false)
const plugins = ref<AdminPluginRow[]>([])
const pluginPagination = ref({ current: 1, pageSize: 20, total: 0 })

// ---- 服务端插件（manifest 安装 + 全站页面/接口） ----
const serverPlugins = ref<ServerPluginRow[]>([])
const serverPluginsLoading = ref(false)
const manifestText = ref('')
const manifestInstalling = ref(false)
/** WASM 插件安装时选中的二进制；可留空用于声明式插件 */
const wasmFile = ref<File | null>(null)
const wasmInput = ref<HTMLInputElement | null>(null)

function onWasmFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  wasmFile.value = input.files?.[0] ?? null
}

/** 安装完成后清空选择：ref 置空只改了展示，原生控件里还留着文件名，必须一起清掉 */
function resetWasmFile() {
  wasmFile.value = null
  if (wasmInput.value) wasmInput.value.value = ''
}

// 当前构建版本（升级后刷新本页即可确认是否生效）
const buildInfo = ref<VersionInfo | null>(null)

// ---- 概览统计 ----
const stats = ref<AdminStats | null>(null)
const statsLoading = ref(false)

const statCards = computed(() => [
  {
    key: 'users',
    label: t('admin.statUsers'),
    value: stats.value?.users.total ?? '—',
    sub: t('admin.statToday', { n: stats.value?.users.today ?? 0 }),
    icon: UserIcon,
    tone: 'brand',
  },
  {
    key: 'online',
    label: t('admin.statOnline'),
    value: stats.value?.online ?? '—',
    sub: t('admin.statOnlineSub'),
    icon: DesktopIcon,
    tone: 'success',
  },
  {
    key: 'convs',
    label: t('admin.statConvs'),
    value: stats.value ? stats.value.conversations.single + stats.value.conversations.group : '—',
    sub: t('admin.statConvSub', {
      s: stats.value?.conversations.single ?? 0,
      g: stats.value?.conversations.group ?? 0,
    }),
    icon: ChatIcon,
    tone: 'brand',
  },
  {
    key: 'msgs',
    label: t('admin.statMsgs'),
    value: stats.value?.messages.total ?? '—',
    sub: t('admin.statToday', { n: stats.value?.messages.today ?? 0 }),
    icon: DashboardIcon,
    tone: 'warning',
  },
  {
    key: 'plugins',
    label: t('admin.statPlugins'),
    value: stats.value?.plugins.installed ?? '—',
    sub: t('admin.statPluginSub', { n: stats.value?.plugins.enabled ?? 0 }),
    icon: ExtensionIcon,
    tone: 'success',
  },
  {
    key: 'banned',
    label: t('admin.statBanned'),
    value: stats.value?.users.banned ?? '—',
    sub: t('admin.statAdminSub', { n: stats.value?.users.admins ?? 0 }),
    icon: LockOnIcon,
    tone: 'danger',
  },
])

// ---- 用户筛选 ----
const keyword = ref('')
const roleFilter = ref<'' | 'user' | 'admin'>('')
const statusFilter = ref<'' | 'active' | 'banned'>('')

// ---- 用户详情 ----
const detailVisible = ref(false)
const detail = ref<AdminUserDetail | null>(null)
const detailLoading = ref(false)
const detailEditing = ref(false)
const detailSaving = ref(false)
const detailForm = reactive({ nickname: '', email: '' })

// TDesign 的 TableProps['columns'] 递归类型过深（TS2589），此处放宽为宽松列定义
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const columns = ref<any[]>([])
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const pluginColumns = ref<any[]>([])
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const auditColumns = ref<any[]>([])
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const serverPluginColumns = ref<any[]>([])

function buildColumns() {
  columns.value = [
    { colKey: 'user', title: t('admin.colUser'), width: 200 },
    { colKey: 'username', title: t('admin.colUsername') },
    { colKey: 'role', title: t('admin.colRole'), width: 90 },
    { colKey: 'status', title: t('admin.colStatus'), width: 160 },
    { colKey: 'ops', title: t('admin.colOps'), width: 300 },
  ]
  pluginColumns.value = [
    { colKey: 'name', title: t('admin.colPlugin'), width: 220 },
    { colKey: 'version', title: t('admin.colVersion'), width: 100 },
    { colKey: 'installCount', title: t('admin.colInstalls'), width: 100 },
    { colKey: 'enabledCount', title: t('admin.colEnabled'), width: 100 },
    { colKey: 'globalStatus', title: t('admin.colGlobal'), width: 120 },
    { colKey: 'ops', title: t('admin.colOps'), width: 160 },
  ]
  serverPluginColumns.value = [
    { colKey: 'name', title: t('admin.serverColName'), width: 200 },
    { colKey: 'version', title: t('admin.serverColVersion'), width: 100 },
    { colKey: 'runtime', title: t('admin.serverColRuntime'), width: 100 },
    { colKey: 'enabled', title: t('admin.serverColEnabled'), width: 100 },
    { colKey: 'pages', title: t('admin.serverColPages'), width: 90 },
    { colKey: 'routes', title: t('admin.serverColRoutes'), width: 90 },
    { colKey: 'events', title: t('admin.serverColEvents'), width: 90 },
    { colKey: 'jobs', title: t('admin.serverColJobs'), width: 90 },
    { colKey: 'ops', title: t('admin.serverColOps'), width: 180 },
  ]
  auditColumns.value = [
    { colKey: 'createdAt', title: t('admin.auditTime'), width: 170 },
    { colKey: 'action', title: t('admin.auditAction'), width: 120 },
    { colKey: 'targetName', title: t('admin.auditTarget'), width: 140 },
    { colKey: 'detail', title: t('admin.auditDetail') },
    { colKey: 'ip', title: t('admin.auditIp'), width: 130 },
  ]
}

onMounted(() => {
  if (auth.user?.role !== 'admin') {
    void router.replace('/chat')
    return
  }
  buildColumns()
  void fetchUsers()
  void fetchStats()
  systemApi
    .version()
    .then((v) => {
      buildInfo.value = v
    })
    .catch(() => undefined)
})

// 切到「审计」页签时重新拉取（见 switchTab）

async function fetchUsers() {
  loading.value = true
  try {
    const page = await adminApi.users(pagination.value.current, pagination.value.pageSize, {
      kw: keyword.value.trim(),
      role: roleFilter.value,
      status: statusFilter.value,
    })
    users.value = page.users ?? []
    pagination.value.total = page.total
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    loading.value = false
  }
}

function onPageChange(info: { current: number; pageSize: number }) {
  pagination.value.current = info.current
  pagination.value.pageSize = info.pageSize
  void fetchUsers()
}

// ---- 概览 ----

/**
 * 写操作后的统一刷新。
 * 审计与概览只在进入页面时拉过一次，操作后不重拉会一直显示旧数据
 * （典型表现：封禁/公告已经成功，审计页签里却看不到记录）。
 */
function refreshAfterWrite() {
  void fetchStats()
  void fetchAudits()
}

async function fetchStats() {
  statsLoading.value = true
  try {
    stats.value = await adminApi.stats()
  } catch {
    /* 概览失败不影响列表主流程 */
  } finally {
    statsLoading.value = false
  }
}

// ---- 筛选 ----

function updateModeOptions() {
  return [
    { label: t('admin.updateModeRelease'), value: 'release' },
    { label: t('admin.updateModeSource'), value: 'source' },
  ]
}

function mailProviderOptions() {
  return [
    { label: t('admin.mailProviderSmtp'), value: 'smtp' },
    { label: t('admin.mailProviderApi'), value: 'api' },
    { label: t('admin.mailProviderSes'), value: 'ses' },
  ]
}

function storageProviderOptions() {
  return [
    { label: t('admin.storageProviderCustom'), value: 'custom' },
    ...storageProviders.value.map((p) => ({ label: p.label, value: p.id })),
  ]
}

function filterRoleOptions() {
  return [
    { label: t('admin.filterAll'), value: '' },
    { label: t('admin.roleUser'), value: 'user' },
    { label: t('admin.roleAdmin'), value: 'admin' },
  ]
}

function filterStatusOptions() {
  return [
    { label: t('admin.filterAll'), value: '' },
    { label: t('admin.filterActive'), value: 'active' },
    { label: t('admin.filterBanned'), value: 'banned' },
  ]
}

function applyFilter() {
  pagination.value.current = 1
  void fetchUsers()
}

function resetFilter() {
  keyword.value = ''
  roleFilter.value = ''
  statusFilter.value = ''
  applyFilter()
}

// ---- 详情 / 强制下线 ----

async function openDetail(row: AdminUserRow) {
  detailVisible.value = true
  detailLoading.value = true
  detailEditing.value = false
  detail.value = null
  try {
    detail.value = await adminApi.userDetail(row.id)
    detailForm.nickname = detail.value.user.nickname
    detailForm.email = detail.value.user.email ?? ''
  } catch (e) {
    void MessagePlugin.error(te(e))
    detailVisible.value = false
  } finally {
    detailLoading.value = false
  }
}

// 非站长管理员只能编辑普通用户；管理员 / 站长资料由站长处理，避免改邮箱接管高权限账号。
function canEditDetail(row: { role: string; owner?: boolean }) {
  if (auth.user?.owner) return true
  return row.role !== 'admin' && !row.owner
}

function startEditDetail() {
  if (!detail.value) return
  detailForm.nickname = detail.value.user.nickname
  detailForm.email = detail.value.user.email ?? ''
  detailEditing.value = true
}

async function saveDetail() {
  if (!detail.value) return
  const nickname = detailForm.nickname.trim()
  if (!nickname) {
    void MessagePlugin.warning(t('admin.nicknameEmpty'))
    return
  }
  detailSaving.value = true
  try {
    const r = await adminApi.updateUser(detail.value.user.id, {
      nickname,
      email: detailForm.email.trim(),
    })
    detail.value.user = r.user
    detailEditing.value = false
    void MessagePlugin.success(t('admin.editUserOk'))
    void fetchUsers()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    detailSaving.value = false
  }
}

async function kick(row: AdminUserRow) {
  try {
    const r = await adminApi.kick(row.id)
    void MessagePlugin.success(r.wasOnline ? t('admin.kickOk') : t('admin.kickOffline'))
    refreshAfterWrite()
    void fetchUsers()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

function formatDate(iso: string): string {
  return formatLocaleDateTime(iso)
}

// ---- 全站公告 ----

async function doAnnounce() {
  const content = announceText.value.trim()
  if (!content) return
  announceSending.value = true
  try {
    const r = await adminApi.announce(content)
    announceText.value = ''
    // 站长自己也会收到 message 帧：记下已读位置，回到聊天页时不再弹自己的公告
    markAnnouncementSeen(r.messageId)
    void MessagePlugin.success(t('admin.announceOk', { n: r.recipients }))
    refreshAfterWrite()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    announceSending.value = false
  }
}

// ---- 角色调整 ----

function confirmDialog(header: string, body: string): Promise<boolean> {
  return new Promise((resolve) => {
    const d = DialogPlugin.confirm({
      header,
      body,
      onConfirm: () => {
        d.hide()
        resolve(true)
      },
      onClose: () => {
        d.hide()
        resolve(false)
      },
    })
  })
}

// 角色展示与可编辑性：站长 > 管理员 > 用户。
// 站长身份由后端 owner 标记给出（DB 里 role=owner，接口归一成 admin + owner:true），
// 因此这里必须用 owner 区分站长与管理员，否则两者在界面上无法分辨。
function roleLabel(row: { role: string; owner?: boolean }) {
  if (row.owner) return t('admin.roleOwner')
  return row.role === 'admin' ? t('admin.roleAdmin') : t('admin.roleUser')
}

function roleActionLabel(row: { role: string }) {
  return row.role === 'admin' ? t('admin.revokeAdmin') : t('admin.grantAdmin')
}

// 只有站长可以调整角色；站长不能被降级（换站长只能走转让），自己也不能改自己。
function canChangeRole(row: { id: number; owner?: boolean }) {
  if (!auth.user?.owner) return false
  if (row.owner) return false
  return row.id !== auth.user?.id
}

async function setRole(row: AdminUserRow) {
  const next = row.role === 'admin' ? 'user' : 'admin'
  const ok = await confirmDialog(
    t('admin.setRoleTitle'),
    next === 'admin'
      ? t('admin.setRoleAdminBody', { name: row.nickname })
      : t('admin.setRoleUserBody', { name: row.nickname }),
  )
  if (!ok) return
  try {
    await adminApi.setRole(row.id, next)
    void MessagePlugin.success(t('admin.setRoleOk'))
    refreshAfterWrite()
    void fetchUsers()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

// ---- 强制卸载插件 ----

async function purgePlugin(row: AdminPluginRow) {
  const ok = await confirmDialog(
    t('admin.purgeTitle'),
    t('admin.purgeBody', { name: row.name, n: row.installCount }),
  )
  if (!ok) return
  try {
    const r = await adminApi.purgePlugin(row.name)
    void MessagePlugin.success(t('admin.purgeOk', { n: r.affected }))
    refreshAfterWrite()
    void fetchPlugins()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

// ---- 审计 ----

async function fetchAudits() {
  auditsLoading.value = true
  try {
    const page = await adminApi.audits(
      auditPagination.value.current,
      auditPagination.value.pageSize,
    )
    audits.value = page.audits ?? []
    auditPagination.value.total = page.total
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    auditsLoading.value = false
  }
}

function onAuditPageChange(info: { current: number; pageSize: number }) {
  auditPagination.value.current = info.current
  auditPagination.value.pageSize = info.pageSize
  void fetchAudits()
}

/** 动作名 → 可读文案 */
function actionLabel(action: string): string {
  const map: Record<string, string> = {
    ban: t('admin.actBan'),
    unban: t('admin.actUnban'),
    kick: t('admin.actKick'),
    reset_password: t('admin.actResetPassword'),
    set_role: t('admin.actSetRole'),
    update_user: t('admin.editUser'),
    purge_plugin: t('admin.actPurgePlugin'),
    disable_plugin: t('admin.actDisablePlugin'),
    restore_plugin: t('admin.actRestorePlugin'),
    announce: t('admin.actAnnounce'),
    web_update: t('admin.actWebUpdate'),
    auto_update: t('admin.actAutoUpdate'),
  }
  return map[action] ?? action
}

async function fetchPlugins() {
  pluginsLoading.value = true
  try {
    const page = await adminApi.plugins(
      pluginPagination.value.current,
      pluginPagination.value.pageSize,
    )
    // 后端空列表历史上可能序列化成 null（Go nil slice），TDesign 表格拿到 null 会抛错
    plugins.value = page.plugins ?? []
    pluginPagination.value.total = page.total
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    pluginsLoading.value = false
  }
}

function onPluginPageChange(info: { current: number; pageSize: number }) {
  pluginPagination.value.current = info.current
  pluginPagination.value.pageSize = info.pageSize
  void fetchPlugins()
}

// ---- 服务端插件 ----
async function fetchServerPlugins() {
  serverPluginsLoading.value = true
  try {
    const list = await adminApi.serverPlugins.list()
    serverPlugins.value = Array.isArray(list) ? list : []
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    serverPluginsLoading.value = false
  }
}

async function installServerPlugin() {
  const raw = manifestText.value.trim()
  if (!raw) return
  try {
    JSON.parse(raw)
  } catch {
    void MessagePlugin.error(t('admin.serverManifestInvalid'))
    return
  }
  manifestInstalling.value = true
  try {
    const row = await adminApi.serverPlugins.install(raw)
    if (wasmFile.value) {
      try {
        await adminApi.serverPlugins.uploadWasm(row.id, wasmFile.value)
      } catch (e) {
        // 两步是「先落 manifest、再传 wasm」：第二步失败会留下一个半装插件，
        // 管理员既看不出状态、重装 manifest 还会产生重复记录。这里删除刚创建的
        // manifest 回滚到安装前，保证安装动作的原子性；回滚失败也不掩盖原始错误。
        await adminApi.serverPlugins.remove(row.id).catch(() => undefined)
        await fetchServerPlugins()
        throw e
      }
    }
    void MessagePlugin.success(t('admin.serverInstallOk'))
    manifestText.value = ''
    resetWasmFile()
    await fetchServerPlugins()
    refreshAfterWrite()
  } catch (e) {
    // 安装失败也让列表回到服务端真实状态（含上面的回滚）
    await fetchServerPlugins()
    void MessagePlugin.error(te(e))
  } finally {
    manifestInstalling.value = false
  }
}

async function toggleServerPlugin(row: ServerPluginRow) {
  try {
    await adminApi.serverPlugins.toggle(row.id, !row.enabled)
    row.enabled = !row.enabled
    void MessagePlugin.success(t('admin.serverToggleOk'))
    refreshAfterWrite()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

function removeServerPlugin(row: ServerPluginRow) {
  const dlg = DialogPlugin.confirm({
    header: t('admin.serverRemoveTitle'),
    body: t('admin.serverRemoveBody', { name: row.name }),
    confirmBtn: { content: t('admin.serverRemove'), theme: 'danger' },
    onConfirm: async () => {
      try {
        await adminApi.serverPlugins.remove(row.id)
        void MessagePlugin.success(t('admin.serverRemoveOk'))
        await fetchServerPlugins()
        refreshAfterWrite()
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dlg.destroy()
    },
  })
}

// ===== 封禁 =====

const banVisible = ref(false)
const banTarget = ref<AdminUserRow | null>(null)
const banDays = ref(3)
const banReason = ref('')

function openBan(row: AdminUserRow) {
  banTarget.value = row
  banDays.value = 3
  banReason.value = ''
  banVisible.value = true
}

async function doBan() {
  if (!banTarget.value) return
  try {
    await adminApi.ban(banTarget.value.id, banDays.value, banReason.value.trim())
    banVisible.value = false
    void MessagePlugin.success(t('admin.banOk'))
    refreshAfterWrite()
    await fetchUsers()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function unban(row: AdminUserRow) {
  try {
    await adminApi.unban(row.id)
    void MessagePlugin.success(t('admin.unbanOk'))
    refreshAfterWrite()
    await fetchUsers()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function resetPassword(row: AdminUserRow) {
  const dialog = DialogPlugin.confirm({
    header: t('admin.resetTitle'),
    body: t('admin.resetBody', { name: row.nickname }),
    onConfirm: async () => {
      try {
        const r = await adminApi.resetPassword(row.id)
        DialogPlugin.alert({
          header: t('admin.newPasswordTitle'),
          body: t('admin.newPasswordBody', { pwd: r.newPassword }),
        })
        refreshAfterWrite()
        await fetchUsers()
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}

function isBanned(row: AdminUserRow): boolean {
  return !!row.bannedUntil && new Date(row.bannedUntil).getTime() > Date.now()
}

async function toggleGlobalDisabled(row: AdminPluginRow) {
  const next = !row.globalDisabled
  const dialog = DialogPlugin.confirm({
    header: next ? t('admin.disableTitle') : t('admin.enableTitle'),
    body: next
      ? t('admin.disableBody', { name: row.name, n: row.installCount })
      : t('admin.enableBody', { name: row.name }),
    confirmBtn: next ? { content: t('admin.disableBtn'), theme: 'danger' } : t('admin.enableBtn'),
    onConfirm: async () => {
      try {
        const r = await adminApi.setPluginGlobalDisabled(row.name, next)
        void MessagePlugin.success(
          next ? t('admin.disabledOk', { n: r.affected }) : t('admin.enabledOk'),
        )
        refreshAfterWrite()
        await fetchPlugins()
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}
</script>

<template>
  <div class="mc-admin">
  <OwnerTransferPanel />
    <header class="mc-admin__header">
      <div class="mc-admin__brand">
        <span class="mc-admin__brand-icon" aria-hidden="true"><SettingIcon /></span>
        <div>
          <h2>{{ t('admin.title') }}</h2>
          <p>{{ t('admin.subtitle') }}</p>
        </div>
      </div>
      <div class="mc-admin__header-right">
        <span
          v-if="buildInfo"
          class="mc-admin__build num"
          :title="t('admin.buildVersion')"
        >
          {{ buildInfo.version }} | {{ buildInfo.commit }}
        </span>
        <UiButton
          variant="outline"
          size="small"
          shape="square"
          :aria-label="t('settings.title')"
          :title="t('settings.title')"
          @click="router.push('/settings')"
        >
          <template #icon><SettingIcon /></template>
        </UiButton>
        <UiButton variant="outline" size="small" @click="router.push('/chat')">
          <template #icon><ArrowLeftIcon /></template>
          {{ t('admin.backToChat') }}
        </UiButton>
      </div>
    </header>

    <!-- 概览统计 -->
    <section class="mc-admin__stats" :class="{ 'is-loading': statsLoading }">
      <div
        v-for="card in statCards"
        :key="card.key"
        class="mc-admin__stat"
        :class="`mc-admin__stat--${card.tone}`"
      >
        <div class="mc-admin__stat-head">
          <span class="mc-admin__stat-label">{{ card.label }}</span>
          <component :is="card.icon" class="mc-admin__stat-icon" />
        </div>
        <strong class="mc-admin__stat-value num">{{ card.value }}</strong>
        <span class="mc-admin__stat-sub">{{ card.sub }}</span>
        <span class="mc-admin__stat-accent" aria-hidden="true" />
      </div>
    </section>

    <!-- 全站公告 -->
    <section class="mc-admin__announce">
      <div class="mc-admin__announce-icon" aria-hidden="true"><NotificationIcon /></div>
      <div class="mc-admin__announce-body">
        <div class="mc-admin__announce-head">
          <h3>{{ t('admin.announceTitle') }}</h3>
          <p>{{ t('admin.announceDesc') }}</p>
        </div>
        <div class="mc-admin__announce-form">
          <UiInput
            v-model="announceText"
            :placeholder="t('admin.announcePlaceholder')"
            :maxlength="200"
            @enter="doAnnounce"
          />
          <UiButton theme="primary" :loading="announceSending" @click="doAnnounce">
            {{ t('admin.announceSend') }}
          </UiButton>
        </div>
      </div>
    </section>

    <div class="mc-admin__tabs">
      <div class="mc-admin__tabbar" role="tablist">
        <button
          v-for="item in tabItems"
          :key="item.value"
          type="button"
          role="tab"
          class="mc-admin__tab"
          :class="{ 'is-active': tab === item.value }"
          :aria-selected="tab === item.value"
          @click="switchTab(item.value)"
        >
          <component :is="item.icon" />
          <span>{{ item.label }}</span>
        </button>
      </div>

      <!-- 面板统一标题 -->
      <div class="mc-admin__panel-head">
        <div class="mc-admin__panel-heading">
          <component :is="tabIcons[tab]" class="mc-admin__panel-icon" />
          <div>
            <h3>{{ panelMeta.title }}</h3>
            <p v-if="panelMeta.hint">{{ panelMeta.hint }}</p>
          </div>
        </div>
        <div class="mc-admin__panel-meta">
          <UiTag v-if="panelCount !== null" variant="outline" size="small">
            {{ t('admin.itemsTotal', { n: panelCount }) }}
          </UiTag>
          <span v-if="auth.user?.role === 'admin'" class="mc-admin__role-pill">
            <LockOnIcon />
            {{ auth.user?.owner ? t('admin.roleOwner') : t('admin.roleAdmin') }}
          </span>
        </div>
      </div>

      <div v-if="tab === 'users'" class="mc-admin__panel" role="tabpanel">
        <div class="mc-admin__filters">
          <UiInput
            v-model="keyword"
            class="mc-admin__search"
            :placeholder="t('admin.searchUser')"
            clearable
            @enter="applyFilter"
            @clear="applyFilter"
          >
            <template #prefix-icon><SearchIcon /></template>
          </UiInput>
          <UiSelect
            v-model="roleFilter"
            :options="filterRoleOptions()"
            :placeholder="t('admin.filterRole')"
            class="mc-admin__filter-select"
            @change="applyFilter"
          />
          <UiSelect
            v-model="statusFilter"
            :options="filterStatusOptions()"
            :placeholder="t('admin.filterStatus')"
            class="mc-admin__filter-select"
            @change="applyFilter"
          />
          <UiButton size="small" variant="outline" @click="resetFilter">
            <template #icon><RefreshIcon /></template>
            {{ t('admin.resetFilter') }}
          </UiButton>
        </div>

        <TTable
          row-key="id"
          :data="users"
          :columns="columns"
          :loading="loading"
          :pagination="pagination"
          @page-change="onPageChange"
        >
          <template #user="{ row }">
            <div class="mc-admin__user">
              <AvatarBadge
                :name="row.nickname"
                :src="row.avatarThumb || row.avatar"
                :color="row.avatarColor"
                :size="30"
              />
              <span>{{ row.nickname }}</span>
            </div>
          </template>

          <template #role="{ row }">
            <UiTag :theme="row.owner ? 'warning' : row.role === 'admin' ? 'primary' : 'default'" variant="light" size="small">
              {{ roleLabel(row) }}
            </UiTag>
          </template>

          <template #status="{ row }">
            <UiTag v-if="isBanned(row)" theme="danger" variant="light" size="small">
              {{
                row.banReason
                  ? t('admin.banned', { reason: row.banReason })
                  : t('admin.bannedShort')
              }}
            </UiTag>
            <UiTag v-else theme="success" variant="light" size="small">{{
              t('admin.normal')
            }}</UiTag>
          </template>

          <template #empty>
            <div class="mc-admin__empty">
              <SearchIcon />
              <p>{{ t('admin.emptyUsers') }}</p>
            </div>
          </template>

          <template #ops="{ row }">
            <div class="mc-admin__ops">
              <UiButton variant="text" size="small" @click="openDetail(row)">
                {{ t('admin.detail') }}
              </UiButton>
              <UiButton
                v-if="!isBanned(row)"
                variant="text"
                theme="danger"
                size="small"
                @click="openBan(row)"
              >
                {{ t('admin.ban') }}
              </UiButton>
              <UiButton v-else variant="text" size="small" @click="unban(row)">
                {{ t('admin.unban') }}
              </UiButton>
              <UiButton variant="text" theme="danger" size="small" @click="kick(row)">
                {{ t('admin.kick') }}
              </UiButton>
              <UiButton variant="text" size="small" v-if="canChangeRole(row)" @click="setRole(row)">
                {{ roleActionLabel(row) }}
              </UiButton>
              <UiButton variant="text" size="small" @click="resetPassword(row)">
                {{ t('admin.resetPassword') }}
              </UiButton>
            </div>
          </template>
        </TTable>
      </div>

      <!-- 群聊管理：面板组件自加载群列表，switchTab 不需要额外拉取 -->
      <div v-if="tab === 'groups'" class="mc-admin__panel" role="tabpanel">
        <AdminGroupsPanel />
      </div>

      <div v-if="tab === 'plugins'" class="mc-admin__panel" role="tabpanel">
        <p class="mc-admin__hint">{{ t('admin.pluginHint') }}</p>
        <TTable
          row-key="name"
          :data="plugins"
          :columns="pluginColumns"
          :loading="pluginsLoading"
          :pagination="pluginPagination"
          @page-change="onPluginPageChange"
        >
          <template #empty>
            <div class="mc-admin__empty">
              <ExtensionIcon />
              <p>{{ t('admin.emptyPlugins') }}</p>
            </div>
          </template>

          <template #name="{ row }">
            <span class="mc-admin__plugin-name">{{ row.name }}</span>
          </template>
          <template #installCount="{ row }">
            <span class="mc-admin__num">{{ row.installCount }}</span>
          </template>
          <template #enabledCount="{ row }">
            <span class="mc-admin__num">{{ row.enabledCount }}</span>
          </template>
          <template #globalStatus="{ row }">
            <UiTag v-if="row.globalDisabled" theme="danger" variant="light" size="small">
              {{ t('admin.disabledTag') }}
            </UiTag>
            <UiTag v-else theme="success" variant="light" size="small">{{
              t('admin.globalNormal')
            }}</UiTag>
          </template>
          <template #ops="{ row }">
            <div class="mc-admin__ops">
              <UiButton variant="text" size="small" @click="toggleGlobalDisabled(row)">
                {{ row.globalDisabled ? t('admin.globalEnable') : t('admin.globalDisable') }}
              </UiButton>
              <UiButton variant="text" theme="danger" size="small" @click="purgePlugin(row)">
                {{ t('admin.purge') }}
              </UiButton>
            </div>
          </template>
        </TTable>
      </div>

      <!-- 服务端插件：管理员安装 manifest，为全站提供页面与静态接口 -->
      <div v-if="tab === 'serverPlugins'" class="mc-admin__panel" role="tabpanel">
        <div class="mc-serverplugins__install">
          <label class="mc-serverplugins__field">
            <span>{{ t('admin.serverManifestLabel') }}</span>
            <textarea
              v-model="manifestText"
              class="mc-serverplugins__textarea"
              :placeholder="t('admin.serverManifestPlaceholder')"
              rows="8"
              spellcheck="false"
            />
          </label>
          <label class="mc-serverplugins__field">
            <span>{{ t('admin.serverWasmLabel') }}</span>
            <!-- 原生 file 控件各浏览器样式不一（深色页面里会出现白底方块），
                 这里整体隐藏原生控件、用同尺寸的外框展示文件名与按钮，视觉与 textarea 一致。 -->
            <span class="mc-serverplugins__file" :class="{ 'is-empty': !wasmFile }">
              <span class="mc-serverplugins__filename">
                {{ wasmFile ? wasmFile.name : t('admin.serverNoFile') }}
              </span>
              <span class="mc-serverplugins__filebtn">{{ t('admin.serverChooseFile') }}</span>
              <input
                ref="wasmInput"
                type="file"
                accept=".wasm,application/wasm"
                class="mc-serverplugins__fileinput"
                @change="onWasmFileChange"
              />
            </span>
          </label>
          <UiButton theme="primary" :loading="manifestInstalling" @click="installServerPlugin">
            {{ t('admin.serverInstall') }}
          </UiButton>
        </div>

        <TTable
          row-key="id"
          :data="serverPlugins"
          :columns="serverPluginColumns"
          :loading="serverPluginsLoading"
        >
          <template #empty>
            <div class="mc-admin__empty">
              <ServerIcon />
              <p>{{ t('admin.serverEmpty') }}</p>
            </div>
          </template>
          <template #name="{ row }">
            <span class="mc-admin__plugin-name">{{ row.name }}</span>
          </template>
          <template #enabled="{ row }">
            <UiTag v-if="row.enabled" theme="success" variant="light" size="small">
              {{ t('admin.serverEnabled') }}
            </UiTag>
            <UiTag v-else variant="outline" size="small">{{ t('admin.serverDisabled') }}</UiTag>
          </template>
          <template #pages="{ row }"><span class="mc-admin__num">{{ row.pages }}</span></template>
          <template #routes="{ row }"><span class="mc-admin__num">{{ row.routes }}</span></template>
          <template #events="{ row }"><span class="mc-admin__num">{{ row.events }}</span></template>
          <template #jobs="{ row }"><span class="mc-admin__num">{{ row.jobs }}</span></template>
          <template #ops="{ row }">
            <div class="mc-admin__ops">
              <UiButton variant="text" size="small" @click="toggleServerPlugin(row)">
                {{ row.enabled ? t('admin.serverDisable') : t('admin.serverEnable') }}
              </UiButton>
              <UiButton variant="text" theme="danger" size="small" @click="removeServerPlugin(row)">
                {{ t('admin.serverRemove') }}
              </UiButton>
            </div>
          </template>
        </TTable>
      </div>

      <div v-if="tab === 'audits'" class="mc-admin__panel" role="tabpanel">
        <p class="mc-admin__hint text-placeholder">{{ t('admin.auditHint') }}</p>
        <TTable
          row-key="id"
          :data="audits"
          :columns="auditColumns"
          :loading="auditsLoading"
          :pagination="auditPagination"
          @page-change="onAuditPageChange"
        >
          <template #empty>
            <div class="mc-admin__empty">
              <DashboardIcon />
              <p>{{ t('admin.emptyAudits') }}</p>
            </div>
          </template>

          <template #createdAt="{ row }">{{ formatDate(row.createdAt) }}</template>
          <template #action="{ row }">
            <UiTag variant="outline" size="small">{{ actionLabel(row.action) }}</UiTag>
          </template>
          <template #targetName="{ row }">
            {{ row.targetName || '—' }}
          </template>
          <template #detail="{ row }">
            <span class="mc-admin__audit-detail">{{ row.detail || '—' }}</span>
          </template>
          <template #ip="{ row }">
            <span class="text-placeholder num">{{ row.ip || '—' }}</span>
          </template>
        </TTable>
      </div>

      <div v-if="tab === 'invites'" class="mc-admin__panel" role="tabpanel">
        <p class="mc-admin__hint text-placeholder">{{ t('admin.invitesHint') }}</p>

        <div class="mc-invites__create">
          <label class="mc-settings__field">
            <span>{{ t('admin.inviteMaxUses') }}</span>
            <UiInputNumber v-model="inviteForm.maxUses" :min="1" :max="1000" :step="1" />
          </label>
          <label class="mc-settings__field">
            <span>{{ t('admin.inviteExpiresDays') }}</span>
            <UiInputNumber v-model="inviteForm.expiresDays" :min="0" :max="365" :step="1" />
          </label>
          <label class="mc-settings__field">
            <span>{{ t('admin.inviteCount') }}</span>
            <UiInputNumber v-model="inviteForm.count" :min="1" :max="20" :step="1" />
          </label>
          <UiButton theme="primary" :loading="invitesLoading" @click="createInvites">
            {{ t('admin.inviteGenerate') }}
          </UiButton>
        </div>
        <p class="mc-settings__warn">{{ t('admin.inviteExpiresHint') }}</p>

        <div v-if="invites.length" class="mc-invites__list">
          <div v-for="row in invites" :key="row.id" class="mc-invites__row">
            <button
              type="button"
              class="mc-invites__code num"
              :title="t('admin.inviteCopy')"
              @click="copyInvite(row.code)"
            >
              {{ row.code }}
            </button>
            <span class="mc-invites__uses text-placeholder num">{{ row.uses }}/{{ row.maxUses }}</span>
            <span class="mc-invites__date text-placeholder">{{ fmtInviteDate(row.expiresAt) }}</span>
            <span class="mc-invites__creator text-placeholder">{{ row.creator }}</span>
            <UiTag
              v-if="row.disabled"
              theme="default"
              variant="light"
            >{{ t('admin.inviteDisabled') }}</UiTag>
            <UiTag
              v-else-if="inviteExpired(row) || row.uses >= row.maxUses"
              theme="warning"
              variant="light"
            >{{ t('admin.inviteExhausted') }}</UiTag>
            <UiTag v-else theme="success" variant="light">{{ t('admin.inviteActive') }}</UiTag>
            <UiButton size="small" variant="text" @click="toggleInvite(row)">
              {{ row.disabled ? t('admin.inviteEnable') : t('admin.inviteDisable') }}
            </UiButton>
          </div>
        </div>
        <p v-else-if="!invitesLoading" class="mc-invites__empty text-placeholder">
          {{ t('admin.invitesEmpty') }}
        </p>
      </div>

      <div v-if="tab === 'settings'" class="mc-admin__panel" role="tabpanel">
        <p class="mc-admin__hint text-placeholder">{{ t('admin.settingsHint') }}</p>

        <!-- 加载失败：表单是默认值，保存会覆盖线上配置，所以先锁住并给重试 -->
        <p v-if="settingsLoadFailed" class="mc-settings__warn">
          {{ t('admin.settingsLoadFailed') }}
          <a role="button" tabindex="0" @click="fetchSettings" @keydown.enter="fetchSettings">
            {{ t('common.retry') }}
          </a>
        </p>

        <!-- 站点信息：改了即时生效，前端拉 /api/site -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.siteTitle') }}</h3>
            <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.siteDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.siteName') }}</span>
              <UiInput
                v-model="settingsForm.site.name"
                :maxlength="40"
                :placeholder="t('admin.siteNameHint')"
              />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.siteAllowRegister') }}</span>
              <div class="mc-settings__switch-row">
                <UiSwitch
                  :value="settingsForm.site.allowRegister"
                  @change="(v) => (settingsForm.site.allowRegister = v)"
                />
                <span class="text-placeholder">
                  {{
                    settingsForm.site.allowRegister
                      ? t('admin.allowRegisterOn')
                      : t('admin.allowRegisterOff')
                  }}
                </span>
              </div>
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.siteCallEnabled') }}</span>
              <div class="mc-settings__switch-row">
                <UiSwitch
                  :value="settingsForm.site.callEnabled"
                  @change="(v) => (settingsForm.site.callEnabled = v)"
                />
                <span class="text-placeholder">
                  {{
                    settingsForm.site.callEnabled
                      ? t('admin.callEnabledOn')
                      : t('admin.callEnabledOff')
                  }}
                </span>
              </div>
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.maintenanceMode') }}</span>
              <div class="mc-settings__switch-row">
                <UiSwitch
                  :value="settingsForm.site.maintenanceMode"
                  @change="(v) => (settingsForm.site.maintenanceMode = v)"
                />
                <span class="text-placeholder">
                  {{
                    settingsForm.site.maintenanceMode
                      ? t('admin.maintenanceOn')
                      : t('admin.maintenanceOff')
                  }}
                </span>
              </div>
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.requireInviteCode') }}</span>
              <div class="mc-settings__switch-row">
                <UiSwitch
                  :value="settingsForm.site.requireInviteCode"
                  @change="(v) => (settingsForm.site.requireInviteCode = v)"
                />
                <span class="text-placeholder">{{ t('admin.inviteHint') }}</span>
              </div>
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.requireEmailVerify') }}</span>
              <div class="mc-settings__switch-row">
                <UiSwitch
                  :value="settingsForm.site.requireEmailVerify"
                  @change="(v) => (settingsForm.site.requireEmailVerify = v)"
                />
                <span class="text-placeholder">{{ t('admin.emailVerifyHint') }}</span>
              </div>
            </label>
          </div>

          <p v-if="!settingsMeta.smtpEnabled && settingsForm.site.requireEmailVerify" class="mc-settings__warn">
            {{ t('admin.emailVerifyNoSmtp') }}
          </p>

          <label class="mc-settings__field mc-settings__field--wide">
            <span>{{ t('admin.maintenanceMessage') }}</span>
            <UiInput
              v-model="settingsForm.site.maintenanceMessage"
              :maxlength="200"
              :placeholder="t('admin.maintenanceMessageHint')"
            />
          </label>

          <p v-if="!settingsForm.site.allowRegister" class="mc-settings__warn">
            {{ t('admin.registerOffHint') }}
          </p>
          <p v-if="settingsForm.site.maintenanceMode" class="mc-settings__warn">
            {{ t('admin.maintenanceOnHint') }}
          </p>
        </section>

        <!-- 实时编译更新（watcher）：开关放在系统设置页；启用必须手动输入管理员密码 -->
        <section v-if="updateStatus && watchState?.hostScoped" class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.updateWatchTitle') }}</h3>
            <UiTag
              :theme="watchState?.enabled ? 'success' : watchState?.available ? 'default' : 'danger'"
              variant="light"
            >
              {{ watchState?.enabled ? t('admin.updateWatchOn') : t('admin.updateWatchOff') }}
            </UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.updateHint') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.updateWatchTitle') }}</span>
              <div class="mc-settings__switch-row">
                <UiSwitch
                  :value="watchState?.enabled === true"
                  :disabled="!watchState?.available || watchSubmitting"
                  @change="(v) => (v ? openWatchDialog() : disableWatch())"
                />
                <span class="text-placeholder">
                  {{
                    watchState?.enabled
                      ? t('admin.updateWatchOn')
                      : t('admin.updateWatchEnableHint')
                  }}
                </span>
              </div>
            </label>
            <label v-if="watchState?.available" class="mc-settings__field">
              <span>{{ t('admin.updateWatchInterval') }}</span>
              <span class="num">{{ watchState?.intervalSec }} {{ t('admin.updateWatchSeconds') }}</span>
            </label>
            <label v-if="watchState?.available" class="mc-settings__field">
              <span>{{ t('admin.updateWatchLastCheck') }}</span>
              <span class="num">{{ formatAutoTime(watchState?.lastCheck) }}</span>
            </label>
            <label v-if="watchState?.localSha" class="mc-settings__field">
              <span>{{ t('admin.updateWatchLocalCommit') }}</span>
              <span class="num">{{ watchState?.localSha?.slice(0, 7) }}</span>
            </label>
            <label v-if="watchState?.remoteSha" class="mc-settings__field">
              <span>{{ t('admin.updateWatchRemoteCommit') }}</span>
              <span class="num">{{ watchState?.remoteSha?.slice(0, 7) }}</span>
            </label>
            <label v-if="watchState?.available" class="mc-settings__field">
              <span>{{ t('admin.updateWatchResult') }}</span>
              <span class="num">
                {{
                  t(`admin.updateWatchResult_${watchState?.result}`, {
                    defaultValue: watchState?.result,
                  })
                }}
              </span>
            </label>
          </div>
          <p v-if="watchState?.lastError" class="mc-settings__warn">{{ watchState?.lastError }}</p>
          <p v-else-if="!watchState?.available" class="mc-settings__warn">
            {{ watchState?.skipReason || t('admin.updateWatchUnavailable') }}
          </p>
          <p v-if="updateLoadFailed" class="mc-settings__warn">{{ updateLoadError }}</p>
        </section>

        <!-- 聊天规则：服务端每次请求现读，无需重启 -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.chatTitle') }}</h3>
            <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.chatDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.maxMessageLength') }}</span>
              <UiInputNumber
                v-model="settingsForm.chat.maxMessageLength"
                :min="100"
                :max="5000"
                :step="100"
              />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.recallMinutes') }}</span>
              <UiInputNumber
                v-model="settingsForm.chat.recallMinutes"
                :min="0"
                :max="60"
                :step="1"
              />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.maxGroupMembers') }}</span>
              <UiInputNumber
                v-model="settingsForm.chat.maxGroupMembers"
                :min="2"
                :max="2000"
                :step="10"
              />
            </label>
            <label class="mc-settings__field mc-settings__field--wide">
              <span>{{ t('admin.blockedWords') }}</span>
              <textarea
                v-model="settingsForm.chat.blockedWords"
                class="mc-settings__textarea"
                rows="5"
                :maxlength="2000"
                :placeholder="t('admin.blockedWordsHint')"
              />
            </label>
          </div>
          <p class="mc-settings__warn">{{ t('admin.blockedWordsNote') }}</p>
          <p class="mc-settings__warn">{{ t('admin.recallZeroHint') }}</p>
        </section>

        <!-- 上传上限 -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.uploadTitle') }}</h3>
            <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.uploadDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.maxImageMB') }}</span>
              <UiInputNumber v-model="settingsForm.upload.maxImageMB" :min="1" :max="32" :step="1" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.maxAudioMB') }}</span>
              <UiInputNumber v-model="settingsForm.upload.maxAudioMB" :min="1" :max="32" :step="1" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.maxVideoMB') }}</span>
              <UiInputNumber v-model="settingsForm.upload.maxVideoMB" :min="1" :max="100" :step="1" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.maxFileMB') }}</span>
              <UiInputNumber v-model="settingsForm.upload.maxFileMB" :min="1" :max="200" :step="1" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.maxStorageMB') }}</span>
              <UiInputNumber
                v-model="settingsForm.upload.maxStorageMB"
                :min="0"
                :max="102400"
                :step="1024"
              />
            </label>
          </div>
          <p class="mc-settings__warn">{{ t('admin.maxStorageHint') }}</p>
          <p class="mc-settings__warn">{{ t('admin.uploadNginxHint', { mb: nginxBodyHint }) }}</p>
        </section>

        <!-- 运维：附件治理与数据库备份 -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.opsTitle') }}</h3>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.opsDesc') }}</p>
          <div v-if="storageStats" class="mc-ops__stats">
            <div class="mc-ops__stat">
              <span>{{ t('admin.opsFiles') }}</span><b>{{ storageStats.files }}</b>
            </div>
            <div class="mc-ops__stat">
              <span>{{ t('admin.opsSize') }}</span><b>{{ fmtBytes(storageStats.bytes) }}</b>
            </div>
            <div class="mc-ops__stat">
              <span>{{ t('admin.opsReferenced') }}</span><b>{{ storageStats.referenced }}</b>
            </div>
            <div class="mc-ops__stat">
              <span>{{ t('admin.opsOrphans') }}</span>
              <b>{{ storageStats.orphans }} | {{ fmtBytes(storageStats.orphanBytes) }}</b>
            </div>
          </div>
          <div class="mc-settings__actions">
            <UiButton variant="outline" size="small" :loading="storageBusy" @click="gcStorage(true)">
              {{ t('admin.gcDryRun') }}
            </UiButton>
            <UiButton
              variant="outline"
              theme="danger"
              size="small"
              :loading="storageBusy"
              @click="gcStorage(false)"
            >
              {{ t('admin.gcRun') }}
            </UiButton>
            <UiButton variant="outline" size="small" :loading="backupBusy" @click="doBackup">
              {{ t('admin.backupNow') }}
            </UiButton>
          </div>
          <p v-if="backupDir" class="text-placeholder mc-ops__dir">
            {{ t('admin.backupDir', { dir: backupDir }) }}
          </p>
          <div v-if="backups.length" class="mc-ops__backups">
            <div v-for="b in backups.slice(0, 5)" :key="b.name" class="mc-ops__backup">
              <span class="mc-ops__backup-name">{{ b.name }}</span>
              <span class="num text-placeholder">{{ fmtBytes(b.size) }}</span>
            </div>
          </div>
        </section>

        <!-- 登录安全 -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.securityTitle') }}</h3>
            <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.securityDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.loginMaxAttempts') }}</span>
              <UiInputNumber
                v-model="settingsForm.security.loginMaxAttempts"
                :min="0"
                :max="20"
                :step="1"
              />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.loginLockMinutes') }}</span>
              <UiInputNumber
                v-model="settingsForm.security.loginLockMinutes"
                :min="1"
                :max="1440"
                :step="5"
              />
            </label>
          </div>
          <p class="mc-settings__warn">{{ t('admin.loginLockHint') }}</p>
        </section>

        <!-- 邮件（SMTP）：找回密码依赖它 -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.smtpTitle') }}</h3>
            <UiTag :theme="settingsMeta.smtpEnabled ? 'success' : 'default'" variant="light">
              {{ settingsMeta.smtpEnabled ? t('admin.cfgActive') : t('admin.cfgInactive') }}
            </UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.smtpDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.mailProvider') }}</span>
              <UiSelect v-model="settingsForm.smtp.provider" :options="mailProviderOptions()" />
            </label>
            <template v-if="settingsForm.smtp.provider === 'api'">
              <label class="mc-settings__field mc-settings__field--wide">
                <span>{{ t('admin.mailApiUrl') }}</span>
                <UiInput
                  v-model="settingsForm.smtp.apiUrl"
                  placeholder="https://api.resend.com/emails"
                />
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.mailApiKey') }}</span>
                <UiInput
                  v-model="settingsForm.smtp.apiKey"
                  type="password"
                  :placeholder="t('admin.secretPlaceholder')"
                />
                <span v-if="secretMeta.smtpApiKey" class="mc-settings__hint">
                  {{ t('admin.secretSaved') }}
                </span>
              </label>
            </template>
            <template v-else-if="settingsForm.smtp.provider === 'ses'">
              <p class="mc-settings__note mc-settings__field--wide">{{ t('admin.sesTemplateMapHint') }}</p>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesSecretId') }}</span>
                <UiInput v-model="settingsForm.smtp.sesSecretId" placeholder="AKIDXXXXXXXX" />
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesSecretKey') }}</span>
                <UiInput
                  v-model="settingsForm.smtp.sesSecretKey"
                  type="password"
                  :placeholder="t('admin.secretPlaceholder')"
                />
                <span v-if="secretMeta.sesSecretKey" class="mc-settings__hint">
                  {{ t('admin.secretSaved') }}
                </span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesRegion') }}</span>
                <UiInput v-model="settingsForm.smtp.sesRegion" placeholder="ap-hongkong" />
                <span class="mc-settings__note">{{ t('admin.sesRegionHint') }}</span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesTemplateId') }}</span>
                <UiInput v-model="settingsForm.smtp.sesTemplateId" placeholder="12345" />
                <span class="mc-settings__note">{{ t('admin.sesTemplateHint') }}</span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesResetTemplateId') }}</span>
                <UiInput v-model="settingsForm.smtp.sesResetTemplateId" placeholder="12345" />
                <span class="mc-settings__note">{{ t('admin.sesResetTemplateHint') }}</span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesLoginTemplateId') }}</span>
                <UiInput v-model="settingsForm.smtp.sesLoginTemplateId" placeholder="12345" />
                <span class="mc-settings__note">{{ t('admin.sesLoginTemplateHint') }}</span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesNoticeTemplateId') }}</span>
                <UiInput v-model="settingsForm.smtp.sesNoticeTemplateId" placeholder="12345" />
                <span class="mc-settings__note">{{ t('admin.sesNoticeTemplateHint') }}</span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.sesAnnounceTemplateId') }}</span>
                <UiInput v-model="settingsForm.smtp.sesAnnounceTemplateId" placeholder="12345" />
                <span class="mc-settings__note">{{ t('admin.sesAnnounceTemplateHint') }}</span>
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.smtpFrom') }}</span>
                <UiInput v-model="settingsForm.smtp.from" :placeholder="t('admin.smtpFromHint')" />
              </label>
            </template>
            <template v-else>
            <label class="mc-settings__field">
              <span>{{ t('admin.smtpHost') }}</span>
              <UiInput v-model="settingsForm.smtp.host" placeholder="smtp.qq.com" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.smtpPort') }}</span>
              <UiInput v-model="settingsForm.smtp.port" placeholder="465" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.smtpUser') }}</span>
              <UiInput v-model="settingsForm.smtp.user" placeholder="you@qq.com" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.smtpPass') }}</span>
              <UiInput
                v-model="settingsForm.smtp.pass"
                type="password"
                :placeholder="t('admin.secretPlaceholder')"
              />
              <span v-if="secretMeta.smtpPass" class="mc-settings__hint">
                {{ t('admin.secretSaved') }}
              </span>
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.smtpFrom') }}</span>
              <UiInput v-model="settingsForm.smtp.from" :placeholder="t('admin.smtpFromHint')" />
            </label>
            <div class="mc-settings__grid mc-settings__grid--policy">
              <label class="mc-settings__field">
                <span>{{ t('admin.mailNoticeDedup') }}</span>
                <UiInputNumber
                  v-model="settingsForm.smtp.noticeDedupMinutes"
                  :min="0"
                  :max="1440"
                  :step="1"
                />
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.mailDailyLimit') }}</span>
                <UiInputNumber
                  v-model="settingsForm.smtp.dailyLimit"
                  :min="0"
                  :max="1000"
                  :step="1"
                />
              </label>
              <label class="mc-settings__field">
                <span>{{ t('admin.mailInterval') }}</span>
                <UiInputNumber
                  v-model="settingsForm.smtp.intervalSeconds"
                  :min="0"
                  :max="3600"
                  :step="1"
                />
              </label>
            </div>
            <p class="mc-settings__hint">
              {{ t('admin.mailPolicyHint') }}
            </p>
            </template>
          </div>
          <div class="mc-settings__actions">
            <UiInput
              v-model="testEmail"
              class="mc-settings__test-to"
              :placeholder="t('admin.testMailPlaceholder')"
            />
            <UiButton variant="outline" :loading="testingSMTP" @click="sendTestMail">
              {{ t('admin.sendTestMail') }}
            </UiButton>
          </div>
        </section>

        <!-- 邮件模板：SMTP 通道的本地 HTML -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.mailTemplateTitle') }}</h3>
          </div>
          <p class="mc-settings__desc">{{ t('admin.mailTemplateDesc') }}</p>
          <div v-if="mailTemplatesLoading" class="mc-settings__loading">
            <div class="settings-skeleton" />
          </div>
          <ul v-else class="mail-template-list">
            <li v-for="item in mailTemplates" :key="item.kind" class="mail-template-row">
              <div class="mail-template-row__info">
                <span class="mail-template-row__title">{{ item.title }}</span>
                <code class="mail-template-row__file">{{ item.name }}</code>
              </div>
              <span class="mail-template-row__state" :class="{ 'is-ok': item.exists }">
                {{
                  item.exists
                    ? t('admin.mailTemplateLocal', { bytes: item.bytes })
                    : t('admin.mailTemplateMissing')
                }}
              </span>
              <UiButton
                variant="outline"
                size="small"
                :loading="mailTemplateSyncingKind === item.kind"
                :disabled="mailTemplateSyncing"
                @click="syncOneMailTemplate(item.kind)"
              >
                {{ item.exists ? t('admin.mailTemplateRedownload') : t('admin.mailTemplateDownload') }}
              </UiButton>
            </li>
          </ul>
          <div class="mc-settings__actions">
            <UiButton
              variant="outline"
              :loading="mailTemplateSyncing && !mailTemplateSyncingKind"
              :disabled="mailTemplateSyncing || mailTemplatesLoading"
              @click="syncAllMailTemplates"
            >
              {{ t('admin.mailTemplateSyncAll') }}
            </UiButton>
            <span v-if="mailTemplateStatus" class="mail-template-status" role="status">
              {{ mailTemplateStatus }}
            </span>
          </div>
        </section>

        <!-- Redis：限流共享配额 -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.redisTitle') }}</h3>
            <UiTag :theme="settingsMeta.redisEnabled ? 'success' : 'default'" variant="light">
              {{ settingsMeta.redisEnabled ? t('admin.cfgActive') : t('admin.cfgInactive') }}
            </UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.redisDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field mc-settings__field--wide">
              <span>{{ t('admin.redisAddr') }}</span>
              <UiInput v-model="settingsForm.redis.addr" placeholder="127.0.0.1:6379" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.redisDB') }}</span>
              <UiInput v-model="settingsForm.redis.db" placeholder="0" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.redisPass') }}</span>
              <UiInput
                v-model="settingsForm.redis.pass"
                type="password"
                :placeholder="t('admin.secretPlaceholder')"
              />
              <span v-if="secretMeta.redisPass" class="mc-settings__hint">
                {{ t('admin.secretSaved') }}
              </span>
            </label>
          </div>
          <p class="mc-settings__warn">{{ t('admin.redisRestartHint') }}</p>
        </section>

        <!-- 对象存储（S3 兼容） -->
        <section class="mc-settings">
          <div class="mc-settings__head">
            <h3 class="mc-settings__title">{{ t('admin.storageTitle') }}</h3>
            <UiTag :theme="settingsMeta.storageApplied ? 'success' : 'default'" variant="light">
              {{ settingsMeta.storageApplied ? t('admin.cfgActive') : t('admin.cfgInactive') }}
            </UiTag>
          </div>
          <p class="mc-settings__desc text-placeholder">{{ t('admin.storageDesc') }}</p>
          <div class="mc-settings__grid">
            <label class="mc-settings__field">
              <span>{{ t('admin.storageProvider') }}</span>
              <UiSelect
                v-model="settingsForm.storage.provider"
                :options="storageProviderOptions()"
                @change="onStorageProviderChange(settingsForm.storage.provider)"
              />
            </label>
            <label class="mc-settings__field mc-settings__field--wide">
              <span>{{ t('admin.storageEndpoint') }}</span>
              <UiInput
                v-model="settingsForm.storage.endpoint"
                placeholder="https://s3.example.com"
              />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.storageRegion') }}</span>
              <UiInput v-model="settingsForm.storage.region" placeholder="us-east-1" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.storageBucket') }}</span>
              <UiInput v-model="settingsForm.storage.bucket" placeholder="modernchat" />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.storageAK') }}</span>
              <UiInput v-model="settingsForm.storage.accessKey" placeholder="AKIA..." />
            </label>
            <label class="mc-settings__field">
              <span>{{ t('admin.storageSK') }}</span>
              <UiInput
                v-model="settingsForm.storage.secretKey"
                type="password"
                :placeholder="t('admin.secretPlaceholder')"
              />
              <span v-if="secretMeta.storageKey" class="mc-settings__hint">
                {{ t('admin.secretSaved') }}
              </span>
            </label>
            <label class="mc-settings__field mc-settings__field--wide">
              <span>{{ t('admin.storagePublicBase') }}</span>
              <UiInput
                v-model="settingsForm.storage.publicBase"
                :placeholder="t('admin.storagePublicBaseHint')"
              />
            </label>
          </div>
          <p class="mc-settings__warn">{{ t('admin.storageRestartHint') }}</p>
          <div class="mc-settings__actions">
            <UiButton variant="outline" :loading="testingStorage" @click="testStorageConnection">
              {{ t('admin.testStorage') }}
            </UiButton>
          </div>
        </section>

        <div class="mc-settings__save">
          <UiButton
            theme="primary"
            :loading="savingSettings"
            :disabled="!settingsLoaded || settingsLoading"
            @click="saveSettings"
          >
            {{ t('admin.saveSettings') }}
          </UiButton>
        </div>
      </div>

      <!-- 在线更新（图形化） -->
      <div v-if="tab === 'updates'" class="mc-admin__panel" role="tabpanel">
        <p class="mc-admin__hint text-placeholder">{{ t('admin.updateHint') }}</p>

        <!-- 部署方式不支持 -->
        <div v-if="updateStatus && !updateAvailable" class="mc-admin__update-block">
          <p class="text-placeholder">{{ t('admin.updateUnavailable') }}</p>
        </div>

        <template v-else-if="updateStatus">
          <div class="mc-admin__update-block">
            <div class="mc-admin__update-row">
              <span>{{ t('admin.updateCurrent') }}</span>
              <span class="num">{{ updateVersionText }}</span>
            </div>
            <div class="mc-admin__update-row">
              <span>{{ t('admin.updatePhase') }}</span>
              <span class="num">
                <UiTag
                  :theme="updateStatus.phase === 'failed' ? 'danger' : updateBusy ? 'warning' : 'success'"
                  variant="light"
                  size="small"
                >
                  {{ t(`admin.updatePhase_${updateStatus.phase}`, { defaultValue: updateStatus.phase }) }}
                </UiTag>
              </span>
            </div>
            <div v-if="updateStatus.progress?.phase === 'downloading'" class="mc-admin__update-progress">
              <div class="mc-admin__update-progress-bar" :style="{ width: `${Math.min(100, updateStatus.progress?.percent ?? 0)}%` }"></div>
              <span class="num">{{ (updateStatus.progress?.percent ?? 0).toFixed(1) }}% · {{ fmtBytes(updateStatus.progress?.bytes ?? 0) }} / {{ fmtBytes(updateStatus.progress?.total ?? 0) }}</span>
            </div>
            <div class="mc-admin__update-row">
              <span>{{ t('admin.updateMode') }}</span>
              <UiSelect
                v-model="updateMode"
                :options="updateModeOptions()"
                :disabled="watchActive"
                class="mc-admin__filter-select"
              />
            </div>
            <div v-if="watchActive" class="mc-admin__watch-warn">
              {{ t('admin.updateWatchExclusiveHint') }}
            </div>
            <div v-else class="mc-admin__hint">{{ t('admin.updateModeHint') }}</div>
            <div v-if="updateStatus.mode === 'release' && updateStatus.repo" class="mc-admin__update-row">
              <span>{{ t('admin.updateSource') }}</span>
              <span class="num">GitHub | {{ updateStatus.repo }}</span>
            </div>
            <div v-if="updateStatus.error" class="mc-admin__update-row">
              <span>{{ t('admin.updateError') }}</span>
              <span class="mc-admin__audit-detail">{{ updateStatus.error }}</span>
            </div>
          </div>

          <!-- 编译完成→替换→重启：明确告知短暂断连，页面会自动重连 -->
          <div v-if="updateStatus.phase === 'restarting'" class="mc-admin__update-restarting">
            {{ t('admin.updateRestarting') }}
          </div>
          <!-- 源码模式编译中：产物全部生成后才原子替换并重启，此时页面仍然可用 -->
          <div v-else-if="updateStatus.phase === 'building' || updateStatus.phase === 'pulling'" class="mc-admin__hint">
            {{ t('admin.updateBuildingHint') }}
          </div>

          <!-- 自动更新运行态 -->
          <div class="mc-admin__update-block">
            <div class="mc-admin__update-row">
              <span>{{ t('admin.autoUpdateTitle') }}</span>
              <span class="num">
                <UiTag
                  :theme="updateStatus.auto?.enabled ? 'success' : 'default'"
                  variant="light"
                  size="small"
                >
                  {{ updateStatus.auto?.enabled ? t('admin.autoUpdateOn') : t('admin.autoUpdateOff') }}
                </UiTag>
              </span>
            </div>
            <template v-if="updateStatus.auto?.enabled">
              <div class="mc-admin__update-row">
                <span>{{ t('admin.autoUpdateInterval') }}</span>
                <span class="num">{{ updateStatus.auto.intervalMin }} {{ t('admin.autoUpdateMinutes') }}</span>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.autoUpdateLastCheck') }}</span>
                <span class="num">{{ formatAutoTime(updateStatus.auto.lastCheck) }}</span>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.autoUpdateNextCheck') }}</span>
                <span class="num">{{ formatAutoTime(updateStatus.auto.nextCheck) }}</span>
              </div>
              <div v-if="updateStatus.auto.lastTag" class="mc-admin__update-row">
                <span>{{ t('admin.autoUpdateRemoteTag') }}</span>
                <span class="num">{{ updateStatus.auto.lastTag }}</span>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.autoUpdateResult') }}</span>
                <span class="num">
                  {{ t(`admin.autoResult_${updateStatus.auto.result}`, { defaultValue: updateStatus.auto.result }) }}
                </span>
              </div>
              <div v-if="updateStatus.auto.lastError" class="mc-admin__update-row">
                <span>{{ t('admin.autoUpdateError') }}</span>
                <span class="mc-admin__audit-detail">{{ updateStatus.auto.lastError }}</span>
              </div>
            </template>
            <p v-else-if="updateStatus.auto?.skipReason" class="mc-admin__hint text-placeholder">
              {{ updateStatus.auto.skipReason }}
            </p>
            <div class="mc-admin__ops">
              <UiButton
                v-if="!updateStatus.auto?.enabled"
                size="small"
                theme="primary"
                :disabled="watchActive"
                @click="openAutoDialog"
              >
                {{ t('admin.autoUpdateEnable') }}
              </UiButton>
              <UiButton
                v-else
                size="small"
                variant="outline"
                theme="danger"
                :disabled="updateBusy || watchActive"
                @click="disableAutoUpdate"
              >
                {{ t('admin.autoUpdateDisable') }}
              </UiButton>
            </div>
          </div>

          <!-- 实时源码编译更新（调试）：默认关闭，启用需站长密码 -->
          <div v-if="watchState?.hostScoped" class="mc-admin__update-block">
            <div class="mc-admin__update-row">
              <span>{{ t('admin.updateWatchTitle') }}</span>
              <span class="num">
                <UiTag
                  :theme="watchState?.enabled ? 'success' : watchState?.available ? 'default' : 'danger'"
                  variant="light"
                  size="small"
                >
                  {{ watchState?.enabled ? t('admin.updateWatchOn') : t('admin.updateWatchOff') }}
                </UiTag>
              </span>
            </div>
            <template v-if="watchState?.available">
              <div class="mc-admin__update-row">
                <span>{{ t('admin.updateWatchInterval') }}</span>
                <span class="num">{{ watchState?.intervalSec }} {{ t('admin.updateWatchSeconds') }}</span>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.updateWatchLastCheck') }}</span>
                <span class="num">{{ formatAutoTime(watchState?.lastCheck) }}</span>
              </div>
              <div v-if="watchState?.localSha" class="mc-admin__update-row">
                <span>{{ t('admin.updateWatchLocalCommit') }}</span>
                <span class="num">{{ watchState?.localSha?.slice(0, 7) }}</span>
              </div>
              <div v-if="watchState?.remoteSha" class="mc-admin__update-row">
                <span>{{ t('admin.updateWatchRemoteCommit') }}</span>
                <span class="num">{{ watchState?.remoteSha?.slice(0, 7) }}</span>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.updateWatchResult') }}</span>
                <span class="num">
                  {{ t(`admin.updateWatchResult_${watchState?.result}`, { defaultValue: watchState?.result }) }}
                </span>
              </div>
              <div v-if="watchState?.lastError" class="mc-admin__update-row">
                <span>{{ t('admin.updateWatchError') }}</span>
                <span class="mc-admin__audit-detail">{{ watchState?.lastError }}</span>
              </div>
              <div class="mc-admin__ops">
                <UiButton
                  v-if="!watchState?.enabled"
                  size="small"
                  theme="primary"
                  @click="openWatchDialog"
                >
                  {{ t('admin.updateWatchEnable') }}
                </UiButton>
                <UiButton
                  v-else
                  size="small"
                  variant="outline"
                  theme="danger"
                  :disabled="updateBusy"
                  @click="disableWatch"
                >
                  {{ t('admin.updateWatchDisable') }}
                </UiButton>
              </div>
            </template>
            <p v-else class="mc-admin__hint text-placeholder">
              {{ watchState?.skipReason || t('admin.updateWatchUnavailable') }}
            </p>
          </div>

          <!-- 检查结果 -->
          <div v-if="updateCheck" class="mc-admin__update-block">
            <template v-if="updateCheck.upToDate">
              <p class="mc-admin__hint">{{ t('admin.updateUpToDate') }}</p>
            </template>
            <template v-else>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.updateRemoteVersion') }}</span>
                <span class="num">{{ updateCheck.remoteTag }} | {{ updateCheck.remote }}</span>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.updateRemoteMsg') }}</span>
                <span>{{ updateCheck.remoteMsg }}</span>
              </div>
              <!-- Release 说明：纯文本插值展示（禁 v-html），超长由样式裁剪 -->
              <div v-if="updateCheck.remoteNotes" class="mc-admin__update-notes">
                <div class="mc-admin__update-row">
                  <span>{{ t('admin.updateNotes') }}</span>
                </div>
                <p class="mc-admin__update-notes-body">{{ updateCheck.remoteNotes }}</p>
              </div>
              <div v-if="updateCheck.assets?.length" class="mc-admin__update-assets">
                <div v-for="a in updateCheck.assets" :key="a.name" class="mc-admin__update-row">
                  <span class="num">{{ a.name }}</span>
                  <span class="num">
                    {{ fmtBytes(a.size) }}<template v-if="a.sha256"> · {{ a.sha256.slice(0, 12) }}…</template>
                  </span>
                </div>
              </div>
              <div class="mc-admin__update-row">
                <span>{{ t('admin.updateMode') }}</span>
                <UiSelect v-model="updateMode" :options="updateModeOptions()" :disabled="watchActive" class="mc-admin__filter-select" />
              </div>
              <UiButton
                theme="primary"
                :loading="updateStarting"
                :disabled="updateBusy || watchActive"
                @click="startUpdate"
              >
                {{ t('admin.updateStart') }}
              </UiButton>
              <p class="mc-admin__hint text-placeholder">{{ t('admin.updateStartHint') }}</p>
            </template>
          </div>

          <!-- 操作按钮 -->
          <div class="mc-admin__ops">
            <UiButton size="small" variant="outline" :loading="updateChecking" :disabled="updateBusy || watchActive" @click="checkUpdate">
              {{ t('admin.updateCheckNow') }}
            </UiButton>
            <UiButton
              size="small"
              variant="outline"
              :disabled="updateBusy"
              @click="() => { fetchUpdateStatus(); scheduleUpdatePolling() }"
            >
              {{ t('admin.updateRefresh') }}
            </UiButton>
          </div>

          <!-- 更新日志窗口（默认只保留 30 行；加载更早前先卸载已加载行） -->
          <div class="mc-admin__update-block">
            <div class="mc-admin__update-row">
              <span>{{ t('admin.updateLogTitle') }}</span>
              <span v-if="logNotice" class="mc-admin__update-log-notice">{{ logNotice }}</span>
            </div>
            <pre
              v-if="updateLog && updateLog.lines.length"
              ref="logEl"
              class="mc-admin__update-log"
            >{{ updateLog.lines.join('\n') }}</pre>
            <p v-else class="mc-admin__hint text-placeholder">{{ t('admin.updateLogEmpty') }}</p>
            <div class="mc-admin__ops">
              <UiButton
                size="small"
                variant="outline"
                :loading="logLoading"
                :disabled="!updateLog?.more || logLoading"
                @click="loadOlderLog"
              >
                {{ t('admin.updateLogOlder') }}
              </UiButton>
              <UiButton
                size="small"
                variant="outline"
                :disabled="logPinned || logLoading"
                @click="backToLatestLog"
              >
                {{ t('admin.updateLogLatest') }}
              </UiButton>
            </div>
          </div>

          <!-- 任务历史：点击加载该任务的日志窗口（同样 30 行分页） -->
          <div class="mc-admin__update-block">
            <div class="mc-admin__update-row">
              <span>{{ t('admin.updateJobsTitle') }}</span>
              <span v-if="selectedJobId" class="mc-admin__update-log-notice">#{{ selectedJobId }}</span>
            </div>
            <div v-if="updateJobs.length" class="mc-admin__update-jobs">
              <button
                v-for="job in updateJobs"
                :key="job.id"
                type="button"
                class="mc-admin__update-job"
                :class="{ 'is-active': job.id === selectedJobId }"
                @click="selectJob(job)"
              >
                <span class="num">{{ formatAutoTime(job.startedAt) }}</span>
                <span>{{ job.trigger === 'auto' ? t('admin.updateJobAuto') : t('admin.updateJobManual') }}</span>
                <span class="num">{{ job.mode }}</span>
                <UiTag v-if="job.result === 'failed'" theme="danger" variant="light" size="small">
                  {{ job.result }}
                </UiTag>
                <span class="num">{{ job.toSha ? job.toSha.slice(0, 7) : '—' }}</span>
              </button>
            </div>
            <p v-else class="mc-admin__hint text-placeholder">{{ t('admin.updateJobsEmpty') }}</p>
            <template v-if="selectedJobId && jobLog">
              <div v-if="jobLogNotice" class="mc-admin__update-log-notice">{{ jobLogNotice }}</div>
              <pre v-if="jobLog.lines.length" class="mc-admin__update-log">{{ jobLog.lines.join('\n') }}</pre>
              <p v-else class="mc-admin__hint text-placeholder">{{ t('admin.updateLogEmpty') }}</p>
              <div class="mc-admin__ops">
                <UiButton
                  size="small"
                  variant="outline"
                  :loading="jobLogLoading"
                  :disabled="!jobLog.more || jobLogLoading"
                  @click="loadOlderJobLog"
                >
                  {{ t('admin.updateLogOlder') }}
                </UiButton>
                <UiButton size="small" variant="outline" @click="closeJobLog">
                  {{ t('admin.updateLogLatest') }}
                </UiButton>
              </div>
            </template>
          </div>
        </template>

        <!-- 状态接口失败：显式错误 + 重试（绝不无限转圈） -->
        <div v-else-if="updateLoadFailed" class="mc-admin__update-block">
          <p class="mc-admin__hint">{{ updateLoadError }}</p>
          <UiButton size="small" variant="outline" @click="fetchUpdateStatus">
            {{ t('admin.retry') }}
          </UiButton>
        </div>

        <p v-else class="text-placeholder">{{ t('admin.loading') }}</p>
      </div>
    </div>

    <!-- 实时源码更新第一重确认：风险提示 + 60 秒冷静倒计时 -->
    <UiDialog
      v-model:visible="watchWarnVisible"
      :header="t('admin.updateWatchWarnTitle')"
      width="560px"
      :confirm-disabled="watchWarnSeconds > 0"
      :confirm-btn="{ content: watchWarnConfirmLabel, theme: 'danger' }"
      @confirm="confirmWatchWarn"
      @close="closeWatchWarn"
    >
      <div class="mc-admin__watch-warn">
        <p>{{ t('admin.updateWatchWarnBody') }}</p>
        <p class="mc-admin__watch-warn-ask">{{ t('admin.updateWatchWarnAsk') }}</p>
        <p v-if="watchWarnSeconds > 0" class="mc-admin__watch-warn-count">
          {{ t('admin.updateWatchWarnCountdown', { seconds: watchWarnSeconds }) }}
        </p>
      </div>
    </UiDialog>

    <!-- 实时源码更新第二重确认：当前登录密码 + 10 秒冷静倒计时（仅站长） -->
    <UiDialog
      v-model:visible="watchVisible"
      :header="t('admin.updateWatchEnableTitle')"
      :confirm-disabled="watchPurpose === 'watch' && watchConfirmSeconds > 0"
      :confirm-btn="{ content: watchPasswordConfirmLabel }"
      @confirm="submitWatchEnable"
      @close="closeWatchPassword"
    >
      <p class="mc-admin__hint">{{ t('admin.updateWatchEnableHint') }}</p>
      <UiInput
        v-model="watchPassword"
        type="password"
        :placeholder="t('admin.updateWatchPasswordPlaceholder')"
        @keyup.enter="submitWatchEnable"
      />
    </UiDialog>

    <!-- 封禁弹窗 -->
    <UiDialog v-model:visible="banVisible" :header="t('admin.banTitle')" @confirm="doBan">
      <div class="mc-admin__ban">
        <UiInputNumber
          v-model="banDays"
          :min="0"
          :suffix="t('admin.daysSuffix')"
          style="width: 160px"
        />
        <p class="text-placeholder">{{ t('admin.banHint') }}</p>
        <UiInput v-model="banReason" :placeholder="t('admin.banReason')" clearable />
      </div>
    </UiDialog>

    <!-- 用户详情 -->
    <UiDialog
      v-model:visible="detailVisible"
      :header="t('admin.detailTitle')"
      width="520px"
      :footer="false"
    >
      <p v-if="detailLoading" class="text-placeholder">{{ t('admin.loading') }}</p>
      <div v-else-if="detail" class="mc-admin__detail">
        <div class="mc-admin__detail-head">
          <AvatarBadge
            :name="detail.user.nickname"
            :src="detail.user.avatar"
            :color="detail.user.avatarColor"
            :size="48"
          />
          <div class="mc-admin__detail-id">
            <strong>{{ detail.user.nickname }}</strong>
            <span class="text-placeholder">@{{ detail.user.username }}</span>
          </div>
          <UiTag :theme="detail.online ? 'success' : 'default'" variant="light" size="small">
            {{ detail.online ? t('admin.online') : t('admin.offline') }}
          </UiTag>
          <UiButton
            v-if="!detailEditing && canEditDetail(detail.user)"
            variant="text"
            size="small"
            @click="startEditDetail"
          >
            {{ t('admin.editUser') }}
          </UiButton>
        </div>

        <div v-if="detailEditing" class="mc-admin__detail-edit">
          <label class="mc-admin__detail-field">
            <span>{{ t('admin.editNickname') }}</span>
            <UiInput v-model="detailForm.nickname" :maxlength="20" />
          </label>
          <label class="mc-admin__detail-field">
            <span>{{ t('admin.editEmail') }}</span>
            <UiInput v-model="detailForm.email" :placeholder="t('admin.editEmailHint')" />
          </label>
          <div class="mc-admin__detail-actions">
            <UiButton variant="outline" size="small" :disabled="detailSaving" @click="detailEditing = false">
              {{ t('common.cancel') }}
            </UiButton>
            <UiButton theme="primary" size="small" :loading="detailSaving" @click="saveDetail">
              {{ t('common.save') }}
            </UiButton>
          </div>
        </div>

        <dl class="mc-admin__detail-grid">
          <div>
            <dt>{{ t('admin.detailConvs') }}</dt>
            <dd class="num">{{ detail.stats.conversations }}</dd>
          </div>
          <div>
            <dt>{{ t('admin.detailMsgs') }}</dt>
            <dd class="num">{{ detail.stats.messages }}</dd>
          </div>
          <div>
            <dt>{{ t('admin.detailPlugins') }}</dt>
            <dd class="num">{{ detail.stats.plugins }}</dd>
          </div>
          <div>
            <dt>{{ t('admin.detailJoined') }}</dt>
            <dd>{{ formatDate(detail.user.createdAt) }}</dd>
          </div>
        </dl>

        <p v-if="detail.user.bannedUntil" class="mc-admin__detail-ban">
          {{ t('admin.detailBanned', { reason: detail.user.banReason || '—' }) }}
        </p>
      </div>
    </UiDialog>
  </div>
</template>

<style scoped>
.mc-settings__grid--policy {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
@media (max-width: 720px) {
  .mc-settings__grid--policy {
    grid-template-columns: 1fr;
  }
}
.mc-admin {
  /* 后台是数据密集页：栅格 wide 档（1440）留出统计卡与表格的呼吸空间 */
  max-width: var(--mc-container-wide);
  margin: 0 auto;
  padding: var(--mc-sp-8) var(--mc-gutter) var(--mc-sp-12);
}

.mc-admin__header {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 16px;
  margin-bottom: 20px;
}

.mc-admin__brand {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.mc-admin__brand-icon {
  width: 40px;
  height: 40px;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  border-radius: var(--mc-radius-md);
  background: var(--mc-brand-soft);
  color: var(--td-brand-color);
}

.mc-admin__brand-icon > svg {
  width: 20px;
  height: 20px;
}

.mc-admin__header h2 {
  margin: 0;
  font-size: var(--mc-fs-heading);
  font-weight: 600;
  letter-spacing: -0.01em;
}

.mc-admin__brand p {
  margin: 2px 0 0;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-admin__header-right {
  display: flex;
  align-items: center;
  gap: 8px;
}

.mc-admin__build {
  display: inline-flex;
  align-items: center;
  padding: 4px 10px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-pill);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-secondary);
  font-size: var(--mc-fs-caption);
  white-space: nowrap;
}

.mc-admin__user {
  display: flex;
  align-items: center;
  gap: 8px;
}

.mc-admin__ops {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 2px 4px;
}

.mc-admin__ops > * {
  flex-shrink: 0;
}

.mc-admin__tabs {
  margin-top: 4px;
}

/* 分段页签：选中态是唯一品牌重心，未选中降为次级文字 */
.mc-admin__tabbar {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  padding: 4px;
  margin-bottom: 14px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-secondarycontainer);
}

.mc-admin__tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 12px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  font: inherit;
  font-size: var(--mc-fs-body);
  color: var(--td-text-color-secondary);
  cursor: pointer;
  opacity: 0.75;
  transition:
    color var(--mc-dur-instant) var(--mc-ease-out),
    background-color var(--mc-dur-instant) var(--mc-ease-out),
    opacity var(--mc-dur-instant) var(--mc-ease-out);
}

.mc-admin__tab > svg {
  width: 15px;
  height: 15px;
}

.mc-admin__tab:hover {
  color: var(--td-text-color-primary);
  background: var(--td-bg-color-container-hover);
  opacity: 1;
}

.mc-admin__tab.is-active {
  color: var(--td-text-color-anti);
  background: var(--td-brand-color);
  font-weight: 600;
  opacity: 1;
  box-shadow: var(--mc-shadow-1);
}

.mc-admin__tab:focus-visible {
  outline: 2px solid var(--td-brand-color);
  outline-offset: 2px;
}

.mc-admin__panel-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 16px 18px;
  margin-bottom: 14px;
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-admin__panel-heading {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}

.mc-admin__panel-icon {
  width: 18px;
  height: 18px;
  flex-shrink: 0;
  color: var(--td-brand-color);
}

.mc-admin__panel-head h3 {
  margin: 0;
  font-size: var(--mc-fs-title);
  font-weight: 600;
}

.mc-admin__panel-head p {
  margin: 2px 0 0;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-admin__panel-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.mc-admin__role-pill {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 4px 9px;
  border-radius: var(--mc-radius-pill);
  background: var(--mc-brand-soft);
  color: var(--td-brand-color);
  font-size: var(--mc-fs-caption);
  white-space: nowrap;
}

.mc-admin__role-pill > svg {
  width: 13px;
  height: 13px;
}

.mc-admin__hint {
  margin: 0 0 12px;
  font-size: 12px;
  line-height: 1.5;
}

/* 每个页签的内容收进一块卡片，页面背景变化时仍有稳定的阅读面 */
.mc-admin__panel {
  padding: 0 18px 18px;
  background: var(--td-bg-color-container);
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-lg);
  box-shadow: var(--mc-shadow-1);
}

.mc-admin__empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 36px 16px;
  color: var(--td-text-color-placeholder);
}

/* 服务端插件 manifest 安装区 */
.mc-serverplugins__install {
  display: flex;
  align-items: flex-end;
  gap: 12px;
  margin: 4px 0 16px;
}

.mc-serverplugins__field {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-serverplugins__textarea {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  padding: 10px 12px;
  font: inherit;
  font-size: var(--mc-fs-body);
  font-family: var(--mc-font-mono);
  line-height: 1.5;
  resize: vertical;
  background: var(--td-bg-color-page);
  color: var(--td-text-color-primary);
}

/* 自绘文件选择框：外框与 textarea 同风格，原生 input 整层透明覆盖，点击即选文件 */
.mc-serverplugins__file {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  box-sizing: border-box;
  height: 40px;
  padding: 0 6px 0 12px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-page);
  font-size: var(--mc-fs-body);
  transition:
    border-color 0.2s,
    box-shadow 0.2s;
}

.mc-serverplugins__file:hover,
.mc-serverplugins__file:focus-within {
  border-color: var(--td-brand-color);
  box-shadow: 0 0 0 2px var(--td-brand-color-1, rgba(0, 82, 217, 0.1));
}

.mc-serverplugins__filename {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--td-text-color-primary);
}

.mc-serverplugins__file.is-empty .mc-serverplugins__filename {
  color: var(--td-text-color-placeholder);
}

.mc-serverplugins__filebtn {
  flex: none;
  display: inline-flex;
  align-items: center;
  height: 28px;
  padding: 0 12px;
  border-radius: var(--mc-radius-sm);
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
  font-size: var(--mc-fs-sm);
  font-weight: 500;
  white-space: nowrap;
}

.mc-serverplugins__fileinput {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  opacity: 0;
  cursor: pointer;
}

.mc-admin__empty > svg {
  width: 24px;
  height: 24px;
}

.mc-admin__empty p {
  margin: 0;
  font-size: var(--mc-fs-sm);
}

.mc-admin__plugin-name {
  font-weight: 500;
}

/* 数字列右对齐 + 等宽 */
.mc-admin__num {
  display: block;
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.mc-admin__ban {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

/* 表头回归数据本身：无色带、12px 常规灰字 */
.mc-admin :deep(.t-table__header th) {
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-text-color-secondary);
  font-weight: 500;
  font-size: 12px;
  letter-spacing: 0.02em;
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-admin :deep(.t-table__header th:first-child) {
  border-top-left-radius: var(--mc-radius-sm);
}

.mc-admin :deep(.t-table__header th:last-child) {
  border-top-right-radius: var(--mc-radius-sm);
}

.mc-admin :deep(.t-table td) {
  font-variant-numeric: tabular-nums;
  border-bottom-color: var(--mc-hairline);
}

.mc-admin :deep(.t-table__row--hover:hover > td) {
  background: var(--td-bg-color-container-hover);
}

.mc-admin :deep(.t-pagination) {
  margin-top: 12px;
}

/* ===== 概览统计 ===== */
.mc-admin__stats {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 12px;
  margin-bottom: 18px;
  transition: opacity var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-admin__stats.is-loading {
  opacity: 0.55;
}

.mc-admin__stat {
  --stat-accent: var(--td-brand-color);
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 5px;
  min-height: 108px;
  padding: 14px 16px 16px;
  overflow: hidden;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-container);
  transition:
    border-color var(--mc-dur-fast) var(--mc-ease-out),
    box-shadow var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-admin__stat--success {
  --stat-accent: var(--td-success-color);
}

.mc-admin__stat--warning {
  --stat-accent: var(--td-warning-color);
}

.mc-admin__stat--danger {
  --stat-accent: var(--td-error-color);
}

.mc-admin__stat:hover {
  border-color: var(--stat-accent);
  box-shadow: var(--mc-shadow-1);
}

.mc-admin__stat-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.mc-admin__stat-icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  color: var(--stat-accent);
}

.mc-admin__stat-label {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.mc-admin__stat-value {
  font-size: var(--mc-fs-display);
  line-height: 1.15;
  letter-spacing: -0.02em;
  font-variant-numeric: tabular-nums;
}

.mc-admin__stat-sub {
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-admin__stat-accent {
  position: absolute;
  left: 16px;
  right: 16px;
  bottom: 0;
  height: 2px;
  border-radius: 2px 2px 0 0;
  background: var(--stat-accent);
  opacity: 0.55;
}

/* ===== 筛选栏 ===== */
.mc-admin__filters {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 12px;
  margin-bottom: 14px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-page);
}

.mc-admin__search {
  flex: 1;
  min-width: 200px;
  max-width: 360px;
}

.mc-admin__filter-select {
  width: 132px;
  flex-shrink: 0;
}

@media (max-width: 479px) {
  .mc-admin__filter-select {
    width: 100%;
  }
}

/* ===== 系统设置 ===== */
.mc-settings {
  padding: 16px 18px;
  margin-bottom: 14px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-lg);
  background: var(--td-bg-color-page);
}

.mc-settings:last-of-type {
  margin-bottom: 0;
}

.mc-settings__head {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 4px;
}

.mc-settings__title {
  margin: 0;
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
}

.mc-settings__desc {
  margin: 0 0 12px;
  font-size: var(--mc-fs-sm);
  line-height: 1.5;
}

.mc-settings__grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 10px 16px;
}

.mc-settings__field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

/* UiInput 根元素会带上本组件的 scope id，可直接命中。
   设置页的输入框密排在卡片上，bg-surface 与卡片同色、8% 白的边框几乎看不见，
   改成"凹下"的底色 + 更明显的描边，边界才清楚。 */
.mc-settings__field > div {
  background: var(--td-bg-color-page);
  border-color: var(--td-component-border);
}

.mc-settings__textarea {
  width: 100%;
  min-height: 100px;
  resize: vertical;
  padding: 8px 10px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: 13px;
  line-height: 1.5;
  outline: none;
}

.mc-settings__textarea:focus {
  /* 聚焦态由边框色承担（输入类控件的等价 ring），故上面去默认轮廓 */
  border-color: var(--td-brand-color);
}

.mc-settings__field--wide {
  grid-column: 1 / -1;
}

/* 运维：附件统计与备份列表 */
.mc-ops__stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 10px;
  margin-top: 4px;
}

.mc-ops__stat {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
}

.mc-ops__stat span {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.mc-ops__stat b {
  font-size: 15px;
  font-weight: 600;
  color: var(--td-text-color-primary);
}

.mc-ops__dir {
  margin: 10px 0 0;
  font-size: 12px;
  word-break: break-all;
}

.mc-ops__backups {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 8px;
}

.mc-ops__backup {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 6px 10px;
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  font-size: 13px;
}

.mc-ops__backup-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-settings__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}

.mc-settings__test-to {
  width: 260px;
}

.mc-settings__warn {
  margin: 10px 0 0;
  font-size: var(--mc-fs-sm);
  color: var(--td-warning-color);
}

/* 密钥已设置：浅色小字，避免与「必填」类提示混淆 */
.mc-settings__hint {
  margin-top: 4px;
  font-size: 12px;
  color: var(--td-success-color);
}

/* 说明性小字：中性色，与上面「密钥已设置」的绿色成功态区分 */
.mc-settings__note {
  margin-top: 4px;
  font-size: 12px;
  line-height: 1.5;
  color: var(--td-text-color-placeholder);
}

/* 邀请码管理 */
.mc-invites__create {
  display: grid;
  grid-template-columns: repeat(3, minmax(120px, 1fr)) auto;
  align-items: end;
  gap: 12px;
  margin-bottom: 12px;
}

.mc-invites__list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin-top: 16px;
}

.mc-invites__row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 10px;
  border-bottom: 1px solid var(--mc-hairline);
  font-size: var(--mc-fs-sm);
}

.mc-invites__code {
  flex: 1;
  min-width: 0;
  padding: 2px 0;
  border: none;
  background: transparent;
  font: inherit;
  font-family: var(--mc-font-mono);
  color: var(--td-brand-color);
  text-align: left;
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-invites__code:hover {
  text-decoration: underline;
}

.mc-invites__uses,
.mc-invites__date,
.mc-invites__creator {
  flex-shrink: 0;
  font-size: var(--mc-fs-caption);
}

.mc-invites__empty {
  margin: 40px 0;
  text-align: center;
}

/* 开关 + 说明文字同行 */
.mc-settings__switch-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 32px;
  font-size: var(--mc-fs-sm);
}

.mc-settings__save {
  padding-top: 16px;
}

/* ===== 全站公告 ===== */
.mc-admin__announce {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 14px 16px;
  margin-bottom: 18px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-lg);
  background:
    linear-gradient(90deg, var(--mc-brand-soft), transparent 42%),
    var(--td-bg-color-container);
}

.mc-admin__announce-icon {
  width: 32px;
  height: 32px;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  border-radius: var(--mc-radius-md);
  background: var(--td-brand-color-light);
  color: var(--td-brand-color);
}

.mc-admin__announce-body {
  flex: 1;
  min-width: 0;
}

.mc-admin__announce-head h3 {
  margin: 0;
  font-size: var(--mc-fs-emphasis);
  font-weight: 600;
}

.mc-admin__announce-head p {
  margin: 2px 0 10px;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-admin__announce-form {
  display: flex;
  align-items: center;
  gap: 10px;
}

.mc-admin__announce-form > :first-child {
  flex: 1;
  min-width: 0;
}

/* ===== 审计详情列（超长省略） ===== */
.mc-admin__audit-detail {
  display: inline-block;
  max-width: 360px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}

/* ===== 在线更新 ===== */
.mc-admin__update-block {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-bottom: 16px;
  padding: 14px 16px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
}
.mc-admin__watch-warn {
  display: flex;
  flex-direction: column;
  gap: 10px;
  line-height: 1.7;
}
.mc-admin__watch-warn-ask {
  font-weight: 600;
  color: var(--td-text-color-primary);
}
.mc-admin__watch-warn-count {
  color: var(--td-error-color, #d54941);
  font-variant-numeric: tabular-nums;
}
.mc-admin__update-row {
  display: flex;
  gap: 12px;
  align-items: baseline;
}
.mc-admin__update-row > span:first-child {
  color: var(--td-text-color-placeholder);
  flex-shrink: 0;
  min-width: 90px;
}
.mc-admin__update-progress {
  position: relative;
  height: 22px;
  overflow: hidden;
  border-radius: 999px;
  background: var(--td-bg-color-component);
}
.mc-admin__update-progress-bar {
  height: 100%;
  border-radius: inherit;
  background: var(--td-brand-color);
  transition: width 0.2s ease;
}
.mc-admin__update-progress > span {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: 12px;
}
.mc-admin__update-assets {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 160px;
  overflow: auto;
}
.mc-admin__update-log {
  margin: 0;
  padding: 12px 14px;
  max-height: 320px;
  overflow: auto;
  font-family: var(--mc-font-mono);
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-all;
  background: var(--td-bg-color-secondarycontainer);
  border-radius: var(--mc-radius-md);
}
.mc-admin__update-restarting {
  padding: 10px 14px;
  border-radius: var(--mc-radius-md);
  background: var(--td-warning-color-1, rgba(255, 184, 0, 0.12));
  color: var(--td-warning-color, #b7791f);
  font-size: 13px;
  line-height: 1.6;
}
.mc-admin__update-log-notice {
  color: var(--td-text-color-placeholder);
  font-size: 12px;
}
.mc-admin__update-jobs {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 220px;
  overflow: auto;
}
.mc-admin__update-job {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 10px;
  border: 1px solid var(--td-border-level-1-color, var(--td-component-stroke));
  border-radius: var(--mc-radius-sm);
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.mc-admin__update-job:hover,
.mc-admin__update-job.is-active {
  background: var(--td-bg-color-component);
}
.mc-admin__update-notes {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.mc-admin__update-notes > .mc-admin__update-row > span:first-child {
  color: var(--td-text-color-placeholder);
}
.mc-admin__update-notes-body {
  margin: 0;
  padding: 10px 12px;
  max-height: 200px;
  overflow: auto;
  font-size: 12px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
  color: var(--td-text-color-primary);
  background: var(--td-bg-color-secondarycontainer);
  border-radius: var(--mc-radius-md);
}

/* ===== 用户详情 ===== */
.mc-admin__detail-head {
  display: flex;
  align-items: center;
  gap: 12px;
  padding-bottom: 14px;
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-admin__detail-edit {
  display: grid;
  gap: 10px;
  padding: 14px 0;
  border-bottom: 1px solid var(--mc-hairline);
}

.mc-admin__detail-field {
  display: grid;
  gap: 6px;
  color: var(--td-text-color-secondary);
  font-size: 12px;
}

.mc-admin__detail-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

.mc-admin__detail-id {
  display: flex;
  flex-direction: column;
  gap: 2px;
  flex: 1;
  min-width: 0;
}

.mc-admin__detail-id strong {
  font-size: 16px;
}

.mc-admin__detail-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 14px 20px;
  margin: 16px 0 0;
}

.mc-admin__detail-grid dt {
  font-size: 12px;
  color: var(--mc-text-faint);
  margin-bottom: 2px;
}

.mc-admin__detail-grid dd {
  margin: 0;
  font-size: 16px;
  font-weight: 500;
}

.mc-admin__detail-ban {
  margin: 16px 0 0;
  padding: 10px 12px;
  border-radius: var(--mc-radius-sm);
  background: var(--td-error-color-1, #fff0ed);
  color: var(--td-error-color, #d54941);
  font-size: 13px;
  line-height: 1.6;
}

@media (max-width: 1023px) {
  .mc-admin__stats {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

@media (max-width: 479px) {
  .mc-admin {
    padding: var(--mc-sp-5) var(--mc-sp-3) var(--mc-sp-10);
  }

  .mc-admin__header {
    align-items: flex-start;
    flex-direction: column;
  }

  .mc-admin__header-right {
    width: 100%;
  }

  .mc-admin__build {
    margin-right: auto;
  }

  .mc-admin__stats {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .mc-admin__panel {
    padding: 0 12px 12px;
  }

  .mc-admin__panel-head {
    padding: 14px 0;
  }

  .mc-admin__announce {
    flex-direction: column;
  }

  .mc-admin__announce-form {
    align-items: stretch;
    flex-direction: column;
  }

  .mc-admin__detail-grid {
    grid-template-columns: 1fr;
  }
}

/* 邮件模板列表（SMTP 本地 HTML） */
.mc-settings__loading {
  padding: var(--mc-sp-3) 0;
}

.mail-template-list {
  display: grid;
  gap: var(--mc-sp-3);
  margin: var(--mc-sp-3) 0 0;
  padding: 0;
  list-style: none;
}

.mail-template-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--mc-sp-3);
  padding-bottom: var(--mc-sp-3);
  border-bottom: 1px solid var(--mc-hairline);
}

.mail-template-row:last-child {
  padding-bottom: 0;
  border-bottom: none;
}

.mail-template-row__info {
  display: flex;
  flex: 1 1 12rem;
  align-items: baseline;
  gap: var(--mc-sp-3);
  min-width: 0;
}

.mail-template-row__title {
  font-size: var(--mc-fs-body);
  color: var(--td-text-color-primary);
}

.mail-template-row__file {
  font-family: var(--mc-font-mono);
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-faint);
}

.mail-template-row__state {
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-faint);
}

.mail-template-row__state.is-ok {
  color: var(--td-success-color);
}

.mail-template-status {
  font-size: var(--mc-fs-caption);
  color: var(--td-text-color-secondary);
}

.settings-skeleton {
  height: 88px;
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-secondarycontainer);
  animation: mail-template-pulse 1.6s var(--mc-ease-out) infinite;
}

@keyframes mail-template-pulse {
  50% {
    opacity: 0.55;
  }
}

@media (prefers-reduced-motion: reduce) {
  .settings-skeleton {
    animation: none;
  }
}
</style>
