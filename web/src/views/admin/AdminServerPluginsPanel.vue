<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import UiTable from '@/components/ui/UiTable.vue'
import UiTag from '@/components/ui/UiTag.vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import { ServerIcon } from '@/components/ui/icons'
import { onMounted, ref } from 'vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { adminApi, type ServerPluginRow } from '@/core/network/endpoints'

/**
 * 服务端插件面板：管理员粘贴 JSON manifest（可选附带 .wasm）安装，为全站提供
 * 页面 / API / 事件 / 定时任务；可启停与卸载。
 *
 * 自加载（父组件按页签 v-if 挂载）；写操作后 emit('written') 刷新概览与审计。
 */
const emit = defineEmits<{ (e: 'count', n: number): void; (e: 'written'): void }>()
const { t, te } = useAppI18n()

const serverPlugins = ref<ServerPluginRow[]>([])
const serverPluginsLoading = ref(false)
const manifestText = ref('')
const manifestInstalling = ref(false)
/** WASM 插件安装时选中的二进制；可留空用于声明式插件 */
const wasmFile = ref<File | null>(null)
const wasmInput = ref<HTMLInputElement | null>(null)

// 列定义保持宽松结构（UiTable 封装按 colKey 渲染插槽），避免表格泛型递归过深
// eslint-disable-next-line @typescript-eslint/no-explicit-any
const serverPluginColumns = ref<any[]>([])

function buildColumns() {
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
}

function onWasmFileChange(e: Event) {
  const input = e.target as HTMLInputElement
  wasmFile.value = input.files?.[0] ?? null
}

/** 安装完成后清空选择：ref 置空只改了展示，原生控件里还留着文件名，必须一起清掉 */
function resetWasmFile() {
  wasmFile.value = null
  if (wasmInput.value) wasmInput.value.value = ''
}

async function fetchServerPlugins() {
  serverPluginsLoading.value = true
  try {
    const list = await adminApi.serverPlugins.list()
    serverPlugins.value = Array.isArray(list) ? list : []
    emit('count', serverPlugins.value.length)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    serverPluginsLoading.value = false
  }
}

onMounted(() => {
  buildColumns()
  void fetchServerPlugins()
})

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
    emit('written')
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
    emit('written')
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
        emit('written')
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dlg.destroy()
    },
  })
}
</script>

<template>
  <div class="mc-admin__panel" role="tabpanel">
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

    <UiTable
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
    </UiTable>
  </div>
</template>

<style scoped>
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
</style>
