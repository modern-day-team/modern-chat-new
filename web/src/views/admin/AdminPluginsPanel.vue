<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import UiTable from '@/components/ui/UiTable.vue'
import UiTag from '@/components/ui/UiTag.vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import { ExtensionIcon } from '@/components/ui/icons'
import { onMounted, ref } from 'vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { adminApi, type AdminPluginRow } from '@/core/network/endpoints'
import { confirmDialog } from './confirmDialog'

/**
 * 用户插件聚合面板：按插件名聚合安装量 / 启用数，站长可全局下架或强制卸载。
 *
 * 自加载（父组件按页签 v-if 挂载）；写操作后 emit('written') 让父组件刷新概览
 * 与审计，本面板自己重新拉当前页。
 */
const emit = defineEmits<{ (e: 'count', n: number): void; (e: 'written'): void }>()
const { t, te } = useAppI18n()

const pluginsLoading = ref(false)
const plugins = ref<AdminPluginRow[]>([])
const pluginPagination = ref({ current: 1, pageSize: 20, total: 0 })

// 列定义保持宽松结构（UiTable 封装按 colKey 渲染插槽），避免表格泛型递归过深
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const pluginColumns = ref<any[]>([])

function buildColumns() {
  pluginColumns.value = [
    { colKey: 'name', title: t('admin.colPlugin'), width: 220 },
    { colKey: 'version', title: t('admin.colVersion'), width: 100 },
    { colKey: 'installCount', title: t('admin.colInstalls'), width: 100 },
    { colKey: 'enabledCount', title: t('admin.colEnabled'), width: 100 },
    { colKey: 'globalStatus', title: t('admin.colGlobal'), width: 120 },
    { colKey: 'ops', title: t('admin.colOps'), width: 160 },
  ]
}

async function fetchPlugins() {
  pluginsLoading.value = true
  try {
    const page = await adminApi.plugins(
      pluginPagination.value.current,
      pluginPagination.value.pageSize,
    )
    // 后端空列表历史上可能序列化成 null（Go nil slice），表格拿到 null 会抛错
    plugins.value = page.plugins ?? []
    pluginPagination.value.total = page.total
    emit('count', page.total)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    pluginsLoading.value = false
  }
}

onMounted(() => {
  buildColumns()
  void fetchPlugins()
})

function onPluginPageChange(info: { current: number; pageSize: number }) {
  pluginPagination.value.current = info.current
  pluginPagination.value.pageSize = info.pageSize
  void fetchPlugins()
}

async function purgePlugin(row: AdminPluginRow) {
  const ok = await confirmDialog(
    t('admin.purgeTitle'),
    t('admin.purgeBody', { name: row.name, n: row.installCount }),
  )
  if (!ok) return
  try {
    const r = await adminApi.purgePlugin(row.name)
    void MessagePlugin.success(t('admin.purgeOk', { n: r.affected }))
    emit('written')
    void fetchPlugins()
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function toggleGlobalDisabled(row: AdminPluginRow) {
  const next = !row.globalDisabled
  const dialog = DialogPlugin.confirm({
    header: next ? t('admin.disableTitle') : t('admin.enableTitle'),
    body: next
      ? t('admin.disableBody', { name: row.name, n: row.installCount })
      : t('admin.enableBody', { name: row.name }),
    confirmBtn: next ? { content: t('admin.disableBtn'), theme: 'danger' } : { content: t('admin.enableBtn') },
    onConfirm: async () => {
      try {
        const r = await adminApi.setPluginGlobalDisabled(row.name, next)
        void MessagePlugin.success(
          next ? t('admin.disabledOk', { n: r.affected }) : t('admin.enabledOk'),
        )
        emit('written')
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
  <div class="mc-admin__panel" role="tabpanel">
    <p class="mc-admin__hint">{{ t('admin.pluginHint') }}</p>
    <UiTable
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

.mc-admin__plugin-name {
  font-weight: 500;
}

/* 数字列右对齐 + 等宽 */
.mc-admin__num {
  display: block;
  text-align: right;
  font-variant-numeric: tabular-nums;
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
</style>
