<script setup lang="ts">
import { computed, ref, watch } from 'vue'

import UiButton from '@/components/ui/UiButton.vue'
import UiDialog from '@/components/ui/UiDialog.vue'
import { useAppI18n } from '@/composables/useAppI18n'
import type { AgentApprovalState } from '@/types/proto'

const props = defineProps<{
  approval: AgentApprovalState | null
}>()

const emit = defineEmits<{ decision: [value: 'approve' | 'reject'] }>()
const { t } = useAppI18n()

const dismissed = ref(false)
let lastApprovalId = 0

watch(
  () => props.approval?.approvalId,
  (id) => {
    if (id !== lastApprovalId) {
      lastApprovalId = id ?? 0
      dismissed.value = false
    }
  },
)

const show = computed({
  get: () => !!props.approval && props.approval.status === 'pending' && !dismissed.value,
  set: (v: boolean) => {
    if (!v) dismissed.value = true
  },
})

const riskLabel = computed(() => {
  switch (props.approval?.risk) {
    case 'read':
      return t('agent.riskRead')
    case 'write':
      return t('agent.riskWrite')
    case 'external':
      return t('agent.riskExternal')
    default:
      return props.approval?.risk ?? ''
  }
})

function decide(value: 'approve' | 'reject') {
  dismissed.value = true
  emit('decision', value)
}
</script>

<template>
  <UiDialog v-model:visible="show" :header="t('agent.approvalTitle')" :width="520" :footer="false">
    <div v-if="approval" class="mc-approval">
      <div class="mc-approval__row">
        <span class="mc-approval__label">{{ t('agent.approvalTool') }}</span>
        <code class="mc-approval__code">{{ approval.tool }}</code>
      </div>
      <div class="mc-approval__row">
        <span class="mc-approval__label">{{ t('agent.approvalRisk') }}</span>
        <span class="mc-approval__risk" :class="`risk-${approval.risk}`">{{ riskLabel }}</span>
      </div>
      <div class="mc-approval__row mc-approval__row--block">
        <span class="mc-approval__label">{{ t('agent.approvalArgs') }}</span>
        <pre class="mc-approval__args">{{ approval.argsSummary || '—' }}</pre>
      </div>
      <p class="mc-approval__hint text-placeholder">{{ t('agent.approvalHint', { minutes: 2 }) }}</p>
      <div class="mc-approval__actions">
        <UiButton variant="outline" @click="decide('reject')">{{ t('agent.reject') }}</UiButton>
        <UiButton theme="primary" @click="decide('approve')">{{ t('agent.approve') }}</UiButton>
      </div>
    </div>
  </UiDialog>
</template>

<style scoped>
.mc-approval {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.mc-approval__row {
  display: flex;
  align-items: center;
  gap: 8px;
  font-size: 13px;
}

.mc-approval__row--block {
  align-items: flex-start;
  flex-direction: column;
  gap: 4px;
}

.mc-approval__label {
  flex-shrink: 0;
  color: var(--td-text-color-secondary);
  font-size: 12px;
}

.mc-approval__code {
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--td-bg-color-secondarycontainer);
  font-size: 12px;
}

.mc-approval__risk {
  padding: 1px 6px;
  border-radius: 4px;
  background: var(--td-bg-color-secondarycontainer);
  font-size: 12px;
}

.mc-approval__risk.risk-write,
.mc-approval__risk.risk-external {
  color: var(--td-warning-color);
}

.mc-approval__args {
  width: 100%;
  max-height: 180px;
  margin: 0;
  padding: 8px;
  overflow: auto;
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
}

.mc-approval__hint {
  margin: 0;
  font-size: 12px;
}

.mc-approval__actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 4px;
}
</style>