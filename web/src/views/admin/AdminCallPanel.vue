<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import UiDialog from '@/components/ui/UiDialog.vue'
import UiInput from '@/components/ui/UiInput.vue'
import UiTag from '@/components/ui/UiTag.vue'
import { MessagePlugin } from '@/components/ui/feedback'
import { onMounted, onUnmounted, reactive, ref } from 'vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatLocaleDateTime } from '@/composables/format'
import { adminApi, type AdminCallConnection } from '@/api'

/**
 * 语音 / 视频通话管理面板（后台独立页签，仅配置了通话时显示）。
 *
 * 自加载 + 每 5 秒刷新：顶部是语音/视频通话服务器连接数，下面是批量断开按钮
 * （断开全部语音/视频通话 / 断开语音通话 / 断开视频通话），再下面是当前已建立的
 * 连接明细：哪个用户到哪个用户、语音还是视频、走什么协议（UDP/TCP + 端口）、
 * 是否走中转（TURN / SFU / 直连 / 内网），每行可单独「断开连接」。
 * 断开前都会弹窗填写管理员留言，被断开的用户会收到对应提示。
 */
const emit = defineEmits<{ (e: 'count', n: number): void }>()
const { t, te } = useAppI18n()

const stats = ref<{ voice: number; video: number } | null>(null)
const connections = ref<AdminCallConnection[]>([])
const loading = ref(false)
/** 上一次拉取是否失败：失败时不能显示「没有已建立的连接」，否则会让人误以为真的没有通话 */
const loadFailed = ref(false)
let timer: ReturnType<typeof setInterval> | null = null
let errorNotified = false

async function fetchStats() {
  try {
    stats.value = await adminApi.callStats()
  } catch {
    stats.value = null
  }
}

async function fetchConnections(silent = false) {
  loading.value = true
  try {
    const res = await adminApi.callConnections()
    connections.value = Array.isArray(res.connections) ? res.connections : []
    emit('count', connections.value.length)
    errorNotified = false
    loadFailed.value = false
  } catch (e) {
    if (!silent || !errorNotified) {
      errorNotified = true
      void MessagePlugin.error(te(e))
    }
    connections.value = []
    emit('count', 0)
    loadFailed.value = true
  } finally {
    loading.value = false
  }
}

function refresh() {
  void fetchStats()
  void fetchConnections()
}

onMounted(() => {
  refresh()
  timer = setInterval(() => {
    void fetchStats()
    void fetchConnections(true)
  }, 5000)
})
onUnmounted(() => {
  if (timer) { clearInterval(timer); timer = null }
})

/** 断开确认弹窗：kind=all|audio|video 为批量，single 为单条（带 callId/userId/mediaType）。 */
const dialog = reactive<{
  visible: boolean
  kind: 'all' | 'audio' | 'video' | 'single'
  callId: string
  userId: number
  mediaType: string
  reason: string
  busy: boolean
}>({ visible: false, kind: 'all', callId: '', userId: 0, mediaType: '', reason: '', busy: false })

function openBulk(kind: 'all' | 'audio' | 'video') {
  dialog.kind = kind
  dialog.callId = ''
  dialog.userId = 0
  dialog.mediaType = ''
  dialog.reason = ''
  dialog.visible = true
}

function openSingle(conn: AdminCallConnection) {
  dialog.kind = 'single'
  dialog.callId = conn.callId
  dialog.userId = conn.userId
  dialog.mediaType = conn.mediaType
  dialog.reason = ''
  dialog.visible = true
}

function dialogTitle(): string {
  if (dialog.kind === 'audio') return t('admin.dropAudio')
  if (dialog.kind === 'video') return t('admin.dropVideo')
  if (dialog.kind === 'single') {
    return dialog.mediaType === 'video' ? t('admin.dropVideo') : t('admin.dropAudio')
  }
  return t('admin.dropAllCall')
}

async function confirmDrop() {
  if (dialog.busy) return
  dialog.busy = true
  const message = dialog.reason.trim()
  try {
    if (dialog.kind === 'single') {
      await adminApi.dropCallConnection(dialog.callId, dialog.userId, message)
      void MessagePlugin.success(t('admin.dropConnDone'))
    } else {
      const scope = dialog.kind === 'all' ? 'all' : dialog.kind
      const r = await adminApi.dropCalls(scope, message)
      void MessagePlugin.success(t('admin.dropDoneCall', { v: r.voice, d: r.video }))
    }
    dialog.visible = false
    refresh()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    dialog.busy = false
  }
}

/** 连接行的「用户 → 对端」：群聊显示「用户 → 群名」，单聊显示「用户 → 对端用户」。 */
function peerText(conn: AdminCallConnection): string {
  const from = conn.fromUserName || conn.userName
  const to = conn.group ? (conn.peerName || t('admin.callGroupFallback')) : (conn.peerName || conn.toUserName)
  return `${from} → ${to}`
}

/** 协议 / 端口：如 UDP/50200、TCP/443；未上报时显示「—」。 */
function protocolText(conn: AdminCallConnection): string {
  if (!conn.protocol) return '—'
  const proto = conn.protocol.toUpperCase()
  return conn.port > 0 ? `${proto}/${conn.port}` : proto
}

/** 线路：TURN 中转 / SFU 中转 / 直连（P2P）/ 内网直连；未上报时显示「—」。 */
function routeText(conn: AdminCallConnection): string {
  if (conn.relayKind === 'turn') return t('admin.callRouteTurn')
  if (conn.relayKind === 'sfu') return t('admin.callRouteSfu')
  if (conn.candidateType === 'relay') return t('admin.callRouteRelay')
  if (conn.candidateType === 'host') return t('admin.callRouteLan')
  if (conn.candidateType === 'srflx' || conn.candidateType === 'prflx') return t('admin.callRouteP2p')
  return '—'
}

function mediaLabel(conn: AdminCallConnection): string {
  return conn.mediaType === 'video' ? t('admin.callMediaVideo') : t('admin.callMediaVoice')
}
</script>

<template>
  <div class="mc-admin__panel" role="tabpanel">
    <p class="mc-admin__hint text-placeholder">{{ t('admin.callPanelHint') }}</p>

    <!-- 通话服务器连接统计 -->
    <div class="mc-call__stats">
      <span class="mc-call__stat">{{ t('admin.callServerVoice', { n: stats?.voice ?? 0 }) }}</span>
      <span class="mc-call__stat">{{ t('admin.callServerVideo', { n: stats?.video ?? 0 }) }}</span>
    </div>

    <!-- 批量断开 -->
    <div class="mc-call__actions">
      <UiButton size="small" variant="outline" theme="danger" @click="openBulk('all')">
        {{ t('admin.dropAllCall') }}
      </UiButton>
      <UiButton size="small" variant="outline" theme="danger" @click="openBulk('audio')">
        {{ t('admin.dropAudio') }}
      </UiButton>
      <UiButton size="small" variant="outline" theme="danger" @click="openBulk('video')">
        {{ t('admin.dropVideo') }}
      </UiButton>
      <UiButton size="small" variant="outline" :loading="loading" @click="refresh">
        {{ t('admin.callRefresh') }}
      </UiButton>
    </div>

    <!-- 已建立的连接明细 -->
    <div v-if="connections.length" class="mc-call__table">
      <div class="mc-call__row mc-call__row--head">
        <span class="mc-call__col mc-call__col--media">{{ t('admin.callColMedia') }}</span>
        <span class="mc-call__col mc-call__col--peer">{{ t('admin.callColPeer') }}</span>
        <span class="mc-call__col mc-call__col--proto">{{ t('admin.callColProto') }}</span>
        <span class="mc-call__col mc-call__col--route">{{ t('admin.callColRoute') }}</span>
        <span class="mc-call__col mc-call__col--time">{{ t('admin.callColTime') }}</span>
        <span class="mc-call__col mc-call__col--op" />
      </div>
      <div v-for="conn in connections" :key="conn.callId + '-' + conn.userId" class="mc-call__row">
        <span class="mc-call__col mc-call__col--media">
          <UiTag :theme="conn.mediaType === 'video' ? 'primary' : 'success'" variant="light" size="small">
            {{ mediaLabel(conn) }}
          </UiTag>
        </span>
        <span class="mc-call__col mc-call__col--peer" :title="peerText(conn)">{{ peerText(conn) }}</span>
        <span class="mc-call__col mc-call__col--proto num">{{ protocolText(conn) }}</span>
        <span class="mc-call__col mc-call__col--route">{{ routeText(conn) }}</span>
        <span class="mc-call__col mc-call__col--time text-placeholder">
          {{ conn.connectedAt ? formatLocaleDateTime(conn.connectedAt) : '—' }}
        </span>
        <span class="mc-call__col mc-call__col--op">
          <UiButton size="small" variant="text" theme="danger" @click="openSingle(conn)">
            {{ t('admin.dropConn') }}
          </UiButton>
        </span>
      </div>
    </div>
    <p v-else-if="!loading && loadFailed" class="mc-call__empty text-placeholder">
      {{ t('admin.callLoadFailed') }}
    </p>
    <p v-else-if="!loading" class="mc-call__empty text-placeholder">{{ t('admin.callEmpty') }}</p>

    <!-- 断开确认：输入管理员留言 -->
    <UiDialog
      :visible="dialog.visible"
      :header="dialogTitle()"
      @update:visible="(v: boolean) => { if (!v) dialog.visible = false }"
    >
      <div class="mc-call__dialog">
        <p class="mc-call__dialog-hint">{{ t('admin.dropReasonLabel') }}</p>
        <UiInput v-model="dialog.reason" :placeholder="t('admin.dropReasonPlaceholder')" clearable />
        <div class="mc-call__dialog-actions">
          <UiButton variant="outline" size="small" @click="dialog.visible = false">
            {{ t('admin.cancel') }}
          </UiButton>
          <UiButton theme="danger" size="small" :loading="dialog.busy" @click="confirmDrop">
            {{ t('admin.dropConfirm') }}
          </UiButton>
        </div>
      </div>
    </UiDialog>
  </div>
</template>

<style scoped>
.mc-admin__hint {
  margin: 0 0 12px;
  font-size: 12px;
  line-height: 1.5;
}

.mc-call__stats {
  display: flex;
  flex-wrap: wrap;
  gap: 18px;
  padding: 10px 12px;
  margin-bottom: 12px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-page);
  font-size: 13px;
  color: var(--td-text-color-secondary);
}

.mc-call__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 14px;
}

.mc-call__table {
  display: flex;
  flex-direction: column;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  overflow: hidden;
}

.mc-call__row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px 12px;
  border-bottom: 1px solid var(--mc-hairline);
  font-size: var(--mc-fs-sm);
}

.mc-call__row:last-child {
  border-bottom: none;
}

.mc-call__row--head {
  background: var(--td-bg-color-page);
  color: var(--td-text-color-secondary);
  font-size: var(--mc-fs-caption);
}

.mc-call__col {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-call__col--media { width: 64px; flex-shrink: 0; }
.mc-call__col--peer { flex: 2 1 180px; }
.mc-call__col--proto { width: 110px; flex-shrink: 0; }
.mc-call__col--route { width: 96px; flex-shrink: 0; }
.mc-call__col--time { width: 150px; flex-shrink: 0; }
.mc-call__col--op { width: 84px; flex-shrink: 0; text-align: right; }

.mc-call__empty {
  margin: 40px 0;
  text-align: center;
}

.mc-call__dialog {
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 280px;
}

.mc-call__dialog-hint {
  margin: 0;
  font-size: 13px;
  color: var(--td-text-color-secondary);
}

.mc-call__dialog-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
