<script setup lang="ts">
// E2EE 会话设置面板：首次设置恢复口令、开启/关闭会话加密、跨设备恢复、补发密钥。
import { computed, ref, watch } from 'vue'
import UiButton from '@/components/ui/UiButton.vue'
import UiDialog from '@/components/ui/UiDialog.vue'
import UiInput from '@/components/ui/UiInput.vue'
import { MessagePlugin } from '@/components/ui/feedback'
import { useAppI18n } from '@/composables/useAppI18n'
import { useConversationsStore } from '@/stores/conversations'
import { useE2EEStore } from '@/stores/e2ee'

const visible = defineModel<boolean>('visible', { default: false })

const { t } = useAppI18n()
const convStore = useConversationsStore()
const e2ee = useE2EEStore()

const convId = computed(() => convStore.currentConvId ?? 0)
const enabled = computed(() => e2ee.isEnabled(convId.value))
const busy = ref(false)
const passphrase = ref('')
const restorePass = ref('')
const unlockPass = ref('')
const stored = ref(false)

watch(
  () => visible.value,
  (v) => {
    if (!v) return
    void e2ee.refreshEnabled(convId.value)
    void e2ee.hasLocalIdentity().then((v2) => { stored.value = v2 })
  },
)

async function unlock() {
  busy.value = true
  try {
    const ok = await e2ee.unlockLocal(unlockPass.value)
    unlockPass.value = ''
    MessagePlugin[ok ? 'success' : 'error'](ok ? t('e2ee.unlockDone') : t('e2ee.unlockFail'))
  } catch {
    MessagePlugin.error(t('e2ee.unlockFail'))
  } finally {
    busy.value = false
  }
}

async function setupIdentity() {
  if (passphrase.value.length < 8) {
    MessagePlugin.warning(t('e2ee.passShort'))
    return
  }
  busy.value = true
  try {
    await e2ee.createIdentity(passphrase.value)
    passphrase.value = ''
    stored.value = true
    MessagePlugin.success(t('e2ee.setupDone'))
  } catch {
    MessagePlugin.error(t('e2ee.setupFail'))
  } finally {
    busy.value = false
  }
}

async function restore() {
  busy.value = true
  try {
    const ok = await e2ee.restoreFromBackup(restorePass.value)
    restorePass.value = ''
    if (ok) stored.value = true
    MessagePlugin[ok ? 'success' : 'error'](ok ? t('e2ee.restoreDone') : t('e2ee.restoreFail'))
  } catch {
    MessagePlugin.error(t('e2ee.restoreFail'))
  } finally {
    busy.value = false
  }
}

async function toggle() {
  busy.value = true
  try {
    if (enabled.value) {
      await e2ee.disable(convId.value)
    } else {
      const ok = await e2ee.enable(convId.value)
      MessagePlugin[ok ? 'success' : 'warning'](ok ? t('e2ee.enableDone') : t('e2ee.noPeers'))
    }
  } catch (err) {
    MessagePlugin.error(err instanceof Error ? err.message : t('e2ee.opFail'))
  } finally {
    busy.value = false
  }
}

async function redistribute() {
  busy.value = true
  try {
    const ok = await e2ee.redistribute(convId.value)
    MessagePlugin[ok ? 'success' : 'warning'](ok ? t('e2ee.redistributeDone') : t('e2ee.noKey'))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <UiDialog
    v-model:visible="visible"
    :header="t('e2ee.title')"
    :footer="false"
    width="460px"
  >
    <div class="mc-e2ee">
      <div class="mc-e2ee__status">
        <span class="mc-e2ee__label">{{ t('e2ee.status') }}</span>
        <span class="mc-e2ee__value">{{ enabled ? t('e2ee.on') : t('e2ee.off') }}</span>
      </div>
      <p class="mc-e2ee__hint">{{ t('e2ee.hint') }}</p>

      <template v-if="!e2ee.hasIdentity">
        <div v-if="stored" class="mc-e2ee__section">
          <h4>{{ t('e2ee.unlockTitle') }}</h4>
          <p class="mc-e2ee__note">{{ t('e2ee.unlockNote') }}</p>
          <UiInput v-model="unlockPass" type="password" :placeholder="t('e2ee.unlockPlaceholder')" />
          <UiButton size="small" :loading="busy" @click="unlock">{{ t('e2ee.unlockBtn') }}</UiButton>
        </div>
        <div v-else class="mc-e2ee__section">
          <h4>{{ t('e2ee.setupTitle') }}</h4>
          <UiInput v-model="passphrase" type="password" :placeholder="t('e2ee.passPlaceholder')" />
          <p class="mc-e2ee__note">{{ t('e2ee.passNote') }}</p>
          <UiButton size="small" :loading="busy" @click="setupIdentity">{{ t('e2ee.setupBtn') }}</UiButton>
          <h4 class="mc-e2ee__restore-h">{{ t('e2ee.restoreTitle') }}</h4>
          <UiInput v-model="restorePass" type="password" :placeholder="t('e2ee.restorePlaceholder')" />
          <UiButton size="small" variant="outline" :loading="busy" @click="restore">{{ t('e2ee.restoreBtn') }}</UiButton>
        </div>
      </template>

      <template v-else>
        <div class="mc-e2ee__actions">
          <UiButton size="small" :loading="busy" @click="toggle">
            {{ enabled ? t('e2ee.disableBtn') : t('e2ee.enableBtn') }}
          </UiButton>
          <UiButton v-if="enabled" size="small" variant="outline" :loading="busy" @click="redistribute">
            {{ t('e2ee.redistributeBtn') }}
          </UiButton>
        </div>
      </template>
      <p class="mc-e2ee__warn">{{ t('e2ee.warning') }}</p>
    </div>
  </UiDialog>
</template>

<style scoped>
.mc-e2ee { display: flex; flex-direction: column; gap: 12px; padding: 4px 2px; }
.mc-e2ee__status { display: flex; align-items: center; justify-content: space-between; }
.mc-e2ee__label { color: var(--td-text-color-secondary); }
.mc-e2ee__value { font-weight: 600; color: var(--td-brand-color); }
.mc-e2ee__hint, .mc-e2ee__note, .mc-e2ee__warn { color: var(--td-text-color-secondary); font-size: 12px; margin: 0; }
.mc-e2ee__warn { color: var(--td-warning-color); }
.mc-e2ee__section { display: flex; flex-direction: column; gap: 8px; }
.mc-e2ee__section h4 { margin: 0; font-size: 13px; }
.mc-e2ee__restore-h { margin-top: 8px !important; }
.mc-e2ee__actions { display: flex; gap: 8px; }
</style>