<script setup lang="ts">
import UiTable from '@/components/ui/UiTable.vue'
import UiTag from '@/components/ui/UiTag.vue'
import { MessagePlugin } from '@/components/ui/feedback'
import { DashboardIcon } from '@/components/ui/icons'
import { onMounted, ref } from 'vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatLocaleDateTime } from '@/composables/format'
import { adminApi, type AdminAudit } from '@/api'

/**
 * 操作审计面板：分页列表 + 动作名中文化。
 *
 * 自加载：父组件按页签 v-if 挂载（审计记录持续增长，每次进入页签都重新拉取）。
 * 其它页签的操作成功后由父组件通过 ref 调 reload()，当前停留在本页签时也能
 * 立刻看到新记录；不在本页签时无需刷新（下次挂载自然会拉）。
 */
const emit = defineEmits<{ (e: 'count', n: number): void }>()
const { t, te } = useAppI18n()

const audits = ref<AdminAudit[]>([])
const auditsLoading = ref(false)
const auditPagination = ref({ current: 1, pageSize: 20, total: 0 })

// 列定义保持宽松结构（UiTable 封装按 colKey 渲染插槽），避免表格泛型递归过深
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const auditColumns = ref<any[]>([])

function buildColumns() {
  auditColumns.value = [
    { colKey: 'createdAt', title: t('admin.auditTime'), width: 170 },
    { colKey: 'action', title: t('admin.auditAction'), width: 170 },
    { colKey: 'targetName', title: t('admin.auditTarget'), width: 160 },
    { colKey: 'detail', title: t('admin.auditDetail') },
    { colKey: 'ip', title: t('admin.auditIp'), width: 130 },
  ]
}

async function fetchAudits() {
  auditsLoading.value = true
  try {
    const page = await adminApi.audits(
      auditPagination.value.current,
      auditPagination.value.pageSize,
    )
    audits.value = page.audits ?? []
    auditPagination.value.total = page.total
    emit('count', page.total)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    auditsLoading.value = false
  }
}

onMounted(() => {
  buildColumns()
  void fetchAudits()
})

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
    web_update_auto: t('admin.actAutoUpdate'),
    web_update_channel: t('admin.actWebUpdateChannel'),
    web_update_boot: t('admin.actWebUpdateBoot'),
    transfer_owner: t('admin.actTransferOwner'),
    accept_owner: t('admin.actAcceptOwner'),
    decline_owner: t('admin.actDeclineOwner'),
    cancel_owner: t('admin.actCancelOwner'),
    set_call_quota: t('admin.actSetCallQuota'),
    outbox_replay: t('admin.actOutboxReplay'),
    save_settings: t('admin.actSaveSettings'),
    test_smtp: t('admin.actTestSmtp'),
    plugin_install: t('admin.actPluginInstall'),
    plugin_update: t('admin.actPluginUpdate'),
    server_plugin_install: t('admin.actServerPluginInstall'),
    server_plugin_update: t('admin.actServerPluginUpdate'),
    server_plugin_wasm_upload: t('admin.actServerPluginWasmUpload'),
    server_plugin_toggle: t('admin.actServerPluginToggle'),
    server_plugin_delete: t('admin.actServerPluginDelete'),
    e2ee_rotate: t('admin.actE2eeRotate'),
    e2ee_toggle: t('admin.actE2eeToggle'),
    'github.login': t('admin.actGithubLogin'),
    'github.config': t('admin.actGithubConfig'),
    'github.token': t('admin.actGithubToken'),
  }
  return map[action] ?? action
}

function formatDate(iso: string): string {
  return formatLocaleDateTime(iso)
}

defineExpose({ reload: fetchAudits })
</script>

<template>
  <div class="mc-admin__panel" role="tabpanel">
    <p class="mc-admin__hint text-placeholder">{{ t('admin.auditHint') }}</p>
    <UiTable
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
        <UiTag variant="outline" size="small" class="mc-admin__audit-action">
          <span class="mc-admin__audit-action-text">{{ actionLabel(row.action) }}</span>
        </UiTag>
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
    </UiTable>
  </div>
</template>

<style scoped>
.mc-admin__hint {
  margin: 0 0 12px;
  font-size: 12px;
  line-height: 1.5;
}

.mc-admin__empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  padding: 36px 16px;
  color: var(--td-text-color-placeholder);
}

.mc-admin__empty > svg {
  width: 24px;
  height: 24px;
}

.mc-admin__empty p {
  margin: 0;
  font-size: var(--mc-fs-sm);
}

/* ===== 审计详情列（超长省略） ===== */
.mc-admin__audit-action {
  max-width: 100%;
  min-width: 0;
}

.mc-admin__audit-action-text {
  display: block;
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-admin__audit-detail {
  display: inline-block;
  max-width: 360px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}
</style>
