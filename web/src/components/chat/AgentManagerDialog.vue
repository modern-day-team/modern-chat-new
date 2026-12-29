<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import UiButton from '@/components/ui/UiButton.vue'
import UiDialog from '@/components/ui/UiDialog.vue'
import UiInput from '@/components/ui/UiInput.vue'
import UiInputNumber from '@/components/ui/UiInputNumber.vue'
import UiSelect from '@/components/ui/UiSelect.vue'
import UiSwitch from '@/components/ui/UiSwitch.vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatMonthDayHm } from '@/composables/format'
import { workflowApi, type AgentWorkflowInput } from '@/core/network/endpoints'
import { useAgentsStore } from '@/stores/agents'
import type { AgentPreset } from '@/optional/agent/preset'
import type { Agent, AgentWorkflow } from '@/types/proto'

const props = defineProps<{
  visible: boolean
  convId: number | null
  /** 市场深链预填：只填表单，用户点「创建」才落库（人工确认） */
  preset?: AgentPreset | null
}>()

const emit = defineEmits<{ 'update:visible': [value: boolean] }>()

const agents = useAgentsStore()
const { t, te } = useAppI18n()

const show = computed({
  get: () => props.visible,
  set: (v: boolean) => emit('update:visible', v),
})

const form = reactive({
  name: '',
  model: '',
  systemPrompt: '',
  ratePerMin: 6,
  dailyLimit: 200,
  maxTokens: 2048,
})
const creating = ref(false)
const busy = reactive<Record<number, boolean>>({})

const mine = computed(() => agents.mine)
const boundIds = computed(() => {
  const id = props.convId
  if (!id) return new Set<number>()
  return new Set((agents.convAgents[id] ?? []).map((a) => a.id))
})

const workflows = ref<AgentWorkflow[]>([])
const wfLoading = ref(false)
const wfCreating = ref(false)
const wfForm = reactive({
  name: '',
  prompt: '',
  intervalMinutes: 60,
  agentId: 0,
})
const boundAgents = computed(() =>
  props.convId ? (agents.convAgents[props.convId] ?? []) : [],
)
const wfAgentOptions = computed(() =>
  boundAgents.value.map((a) => ({ label: a.name, value: a.id })),
)

async function loadWorkflows() {
  if (!props.convId) return
  wfLoading.value = true
  try {
    workflows.value = await workflowApi.list(props.convId)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    wfLoading.value = false
  }
}

async function createWorkflow() {
  const name = wfForm.name.trim()
  const prompt = wfForm.prompt.trim()
  if (!props.convId || !name || !prompt || !wfForm.agentId) {
    void MessagePlugin.warning(t('agent.workflowNeedFields'))
    return
  }
  wfCreating.value = true
  try {
    const body: AgentWorkflowInput = {
      name,
      prompt,
      agentId: wfForm.agentId,
      convId: props.convId,
      intervalMinutes: wfForm.intervalMinutes,
    }
    const row = await workflowApi.create(body)
    workflows.value = [row, ...workflows.value]
    wfForm.name = ''
    wfForm.prompt = ''
    void MessagePlugin.success(t('agent.workflowCreated'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    wfCreating.value = false
  }
}

async function toggleWorkflow(w: AgentWorkflow, enabled: boolean) {
  try {
    const row = await workflowApi.update(w.id, { enabled })
    workflows.value = workflows.value.map((x) => (x.id === w.id ? row : x))
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

function removeWorkflow(w: AgentWorkflow) {
  let dlg: { destroy: () => void } | null = null
  dlg = DialogPlugin.confirm({
    header: t('agent.workflowDeleteTitle'),
    body: t('agent.workflowDeleteConfirm', { name: w.name }),
    theme: 'danger',
    confirmBtn: { content: t('agent.delete'), theme: 'danger' },
    onConfirm: async () => {
      try {
        await workflowApi.remove(w.id)
        workflows.value = workflows.value.filter((x) => x.id !== w.id)
      } catch (e) {
        void MessagePlugin.error(te(e))
      } finally {
        dlg?.destroy()
      }
    },
  })
}

async function refresh() {
  if (!props.visible) return
  try {
    await agents.loadMine(true)
    if (props.convId) await agents.loadConvAgents(props.convId, true)
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

watch(
  () => [props.visible, props.convId],
  ([v]) => {
    if (!v) return
    if (props.preset) {
      form.name = props.preset.name
      form.systemPrompt = props.preset.prompt
    }
    if (boundAgents.value.length && !wfForm.agentId) {
      wfForm.agentId = boundAgents.value[0]!.id
    }
    void refresh()
    void loadWorkflows()
  },
  { immediate: true },
)

async function createAgent() {
  const name = form.name.trim()
  if (!name) {
    void MessagePlugin.warning(t('agent.nameRequired'))
    return
  }
  creating.value = true
  try {
    const created = await agents.create({
      name,
      model: form.model.trim(),
      systemPrompt: form.systemPrompt.trim(),
      ratePerMin: form.ratePerMin,
      dailyLimit: form.dailyLimit,
      maxTokens: form.maxTokens,
    })
    // 创建后立即绑定到当前会话，少一步操作
    if (props.convId) await agents.bind(props.convId, created.id)
    form.name = ''
    form.model = ''
    form.systemPrompt = ''
    void MessagePlugin.success(t('agent.created'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    creating.value = false
  }
}

async function toggleBind(a: Agent) {
  const convId = props.convId
  if (!convId || busy[a.id]) return
  busy[a.id] = true
  try {
    if (boundIds.value.has(a.id)) await agents.unbind(convId, a.id)
    else await agents.bind(convId, a.id)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    busy[a.id] = false
  }
}

async function toggleEnabled(a: Agent, value: boolean) {
  if (busy[a.id]) return
  busy[a.id] = true
  try {
    await agents.update(a.id, { enabled: value })
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    busy[a.id] = false
  }
}

function removeAgent(a: Agent) {
  let dlg: { destroy: () => void } | null = null
  dlg = DialogPlugin.confirm({
    header: t('agent.deleteTitle'),
    body: t('agent.deleteConfirm', { name: a.name }),
    theme: 'danger',
    confirmBtn: { content: t('agent.delete'), theme: 'danger' },
    onConfirm: async () => {
      try {
        await agents.remove(a.id)
        void MessagePlugin.success(t('agent.deleted'))
      } catch (e) {
        void MessagePlugin.error(te(e))
      } finally {
        dlg?.destroy()
      }
    },
  })
}
</script>

<template>
  <UiDialog
    v-model:visible="show"
    :header="t('agent.manageTitle')"
    :width="640"
    :footer="false"
  >
    <div class="mc-agent-manager">
      <section>
        <h3 class="mc-agent-manager__title">{{ t('agent.mine') }}</h3>
        <p v-if="agents.mineLoading" class="text-placeholder">{{ t('common.loading') }}</p>
        <p v-else-if="!mine.length" class="text-placeholder">{{ t('agent.empty') }}</p>
        <ul v-else class="mc-agent-manager__list">
          <li v-for="a in mine" :key="a.id" class="mc-agent-manager__row">
            <AvatarBadge :name="a.name" :color="a.avatarColor" :size="30" />
            <div class="mc-agent-manager__meta">
              <span class="mc-agent-manager__name">{{ a.name }}</span>
              <span class="mc-agent-manager__sub text-placeholder">
                {{ a.model || t('agent.defaultModel') }} · {{ a.ratePerMin }}/min ·
                {{ a.dailyLimit }}/day
              </span>
            </div>
            <UiSwitch
              :value="a.enabled"
              size="small"
              :disabled="busy[a.id]"
              @change="(v) => toggleEnabled(a, v)"
            />
            <UiButton
              v-if="convId"
              size="small"
              :variant="boundIds.has(a.id) ? 'outline' : 'base'"
              :theme="boundIds.has(a.id) ? 'default' : 'primary'"
              :loading="busy[a.id]"
              @click="toggleBind(a)"
            >
              {{ boundIds.has(a.id) ? t('agent.unbind') : t('agent.bind') }}
            </UiButton>
            <UiButton size="small" variant="text" theme="danger" @click="removeAgent(a)">
              {{ t('agent.delete') }}
            </UiButton>
          </li>
        </ul>
      </section>

      <section class="mc-agent-manager__create">
        <h3 class="mc-agent-manager__title">{{ t('agent.create') }}</h3>
        <label class="mc-agent-manager__field">
          <span>{{ t('agent.name') }}</span>
          <UiInput
            v-model="form.name"
            :maxlength="30"
            :placeholder="t('agent.namePlaceholder')"
          />
        </label>
        <label class="mc-agent-manager__field">
          <span>{{ t('agent.model') }}</span>
          <UiInput
            v-model="form.model"
            :maxlength="64"
            :placeholder="t('agent.modelPlaceholder')"
          />
        </label>
        <label class="mc-agent-manager__field">
          <span>{{ t('agent.systemPrompt') }}</span>
          <textarea
            v-model="form.systemPrompt"
            class="mc-agent-manager__textarea"
            maxlength="4000"
            rows="3"
            :placeholder="t('agent.systemPromptPlaceholder')"
          />
        </label>
        <div class="mc-agent-manager__quotas">
          <label class="mc-agent-manager__field">
            <span>{{ t('agent.ratePerMin') }}</span>
            <UiInputNumber v-model="form.ratePerMin" :min="1" :max="60" />
          </label>
          <label class="mc-agent-manager__field">
            <span>{{ t('agent.dailyLimit') }}</span>
            <UiInputNumber v-model="form.dailyLimit" :min="1" :max="10000" />
          </label>
          <label class="mc-agent-manager__field">
            <span>{{ t('agent.maxTokens') }}</span>
            <UiInputNumber v-model="form.maxTokens" :min="128" :max="8192" :step="128" />
          </label>
        </div>
        <div class="mc-agent-manager__actions">
          <UiButton theme="primary" :loading="creating" @click="createAgent">
            {{ t('agent.create') }}
          </UiButton>
        </div>
      </section>

      <section v-if="convId" class="mc-agent-manager__create">
        <h3 class="mc-agent-manager__title">{{ t('agent.workflows') }}</h3>
        <p v-if="wfLoading" class="text-placeholder">{{ t('common.loading') }}</p>
        <p v-else-if="!workflows.length" class="text-placeholder">{{ t('agent.workflowEmpty') }}</p>
        <ul v-else class="mc-agent-manager__list">
          <li v-for="w in workflows" :key="w.id" class="mc-agent-manager__row">
            <div class="mc-agent-manager__meta">
              <span class="mc-agent-manager__name">{{ w.name }}</span>
              <span class="mc-agent-manager__sub text-placeholder">
                {{ t('agent.workflowEvery', { n: w.intervalMinutes }) }} ·
                {{ t('agent.workflowNext', { time: formatMonthDayHm(w.nextRunAt) }) }}
                <template v-if="w.lastError"> · {{ w.lastError }}</template>
              </span>
            </div>
            <UiSwitch :value="w.enabled" size="small" @change="(v) => toggleWorkflow(w, v)" />
            <UiButton size="small" variant="text" theme="danger" @click="removeWorkflow(w)">
              {{ t('agent.delete') }}
            </UiButton>
          </li>
        </ul>
        <div v-if="boundAgents.length" class="mc-agent-manager__wf-form">
          <label class="mc-agent-manager__field">
            <span>{{ t('agent.workflowName') }}</span>
            <UiInput v-model="wfForm.name" :maxlength="30" :placeholder="t('agent.workflowNamePlaceholder')" />
          </label>
          <label class="mc-agent-manager__field">
            <span>{{ t('agent.workflowPrompt') }}</span>
            <textarea
              v-model="wfForm.prompt"
              class="mc-agent-manager__textarea"
              maxlength="4000"
              rows="2"
              :placeholder="t('agent.workflowPromptPlaceholder')"
            />
          </label>
          <div class="mc-agent-manager__quotas">
            <label class="mc-agent-manager__field">
              <span>{{ t('agent.workflowInterval') }}</span>
              <UiInputNumber v-model="wfForm.intervalMinutes" :min="5" :max="10080" :step="5" />
            </label>
            <label class="mc-agent-manager__field">
              <span>{{ t('agent.workflowAgent') }}</span>
              <UiSelect v-model="wfForm.agentId" :options="wfAgentOptions" />
            </label>
          </div>
          <div class="mc-agent-manager__actions">
            <UiButton theme="primary" :loading="wfCreating" @click="createWorkflow">
              {{ t('agent.workflowCreate') }}
            </UiButton>
          </div>
        </div>
        <p v-else class="text-placeholder">{{ t('agent.workflowNeedAgent') }}</p>
      </section>
    </div>
  </UiDialog>
</template>

<style scoped>
.mc-agent-manager {
  display: flex;
  flex-direction: column;
  gap: 18px;
  max-height: min(70vh, 640px);
  overflow-y: auto;
  padding-right: 2px;
}

.mc-agent-manager__title {
  margin: 0 0 8px;
  font-size: 13px;
  font-weight: 600;
  color: var(--td-text-color-primary);
}

.mc-agent-manager__list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.mc-agent-manager__row {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-sm);
}

.mc-agent-manager__meta {
  display: flex;
  flex: 1;
  min-width: 0;
  flex-direction: column;
  gap: 2px;
}

.mc-agent-manager__name {
  overflow: hidden;
  font-size: 13px;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mc-agent-manager__sub {
  font-size: 11px;
}

.mc-agent-manager__create {
  padding-top: 6px;
  border-top: 1px solid var(--mc-hairline);
}

.mc-agent-manager__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-bottom: 10px;
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.mc-agent-manager__textarea {
  width: 100%;
  min-height: 72px;
  padding: 6px 8px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: 13px;
  line-height: 1.5;
  resize: vertical;
  outline: none;
}

.mc-agent-manager__textarea:focus {
  border-color: var(--td-brand-color);
}

.mc-agent-manager__quotas {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 10px;
}

.mc-agent-manager__actions {
  display: flex;
  justify-content: flex-end;
  margin-top: 4px;
}
</style>