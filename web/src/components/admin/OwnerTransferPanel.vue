<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'

import UiButton from '@/components/ui/UiButton.vue'
import { ownerApi, type OwnerPending, type OwnerStaff } from '@/api'
import { useAppI18n } from '@/composables/useAppI18n'
import { useAuthStore } from '@/stores/auth'

// 站长转让面板：站长可发起转让（需对方确认）、可撤回；被转让方在这里接受/拒绝。
// 只出现在管理面板的用户页顶部，普通用户看不到任何内容。
const auth = useAuthStore()
const { t } = useAppI18n()

const state = ref<OwnerPending | null>(null)
const picking = ref(false)
const staff = ref<OwnerStaff[]>([])
const busy = ref(false)

const isOwner = computed(() => state.value?.isOwner === true)
const incoming = computed(() => state.value?.incoming ?? [])
const outgoing = computed(() => state.value?.outgoing ?? null)
const visible = computed(() => isOwner.value || incoming.value.length > 0 || outgoing.value !== null)

async function refresh() {
  try {
    state.value = await ownerApi.pending()
  } catch {
    // 读不到就安静地隐藏，避免管理面板因为这一块报错
    state.value = null
  }
}

onMounted(refresh)

function confirmDialog(header: string, body: string): Promise<boolean> {
  return new Promise((resolve) => {
    const dlg = DialogPlugin.confirm({
      header,
      body,
      confirmBtn: t('admin.ownerConfirmOk'),
      cancelBtn: t('admin.ownerCancelBtn'),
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
}

async function openPicker() {
  picking.value = true
  try {
    staff.value = (await ownerApi.staff()).staff.filter((s) => !s.owner && s.id !== auth.user?.id)
  } catch {
    staff.value = []
  }
}

async function sendTransfer(target: OwnerStaff) {
  const ok = await confirmDialog(
    t('admin.ownerConfirmTitle'),
    t('admin.ownerConfirmBody', { name: target.nickname || target.username }),
  )
  if (!ok) return
  busy.value = true
  try {
    await ownerApi.transfer(target.id)
    MessagePlugin.success(t('admin.ownerTransferSent'))
    picking.value = false
    await refresh()
  } catch (e) {
    MessagePlugin.error((e as Error).message || t('admin.ownerFailed'))
  } finally {
    busy.value = false
  }
}

async function respond(id: number, accept: boolean) {
  busy.value = true
  try {
    await ownerApi.respond(id, accept)
    MessagePlugin.success(accept ? t('admin.ownerAccepted') : t('admin.ownerDeclined'))
    if (accept) {
      // 角色变了：整页重载，重新拉取登录态与权限
      window.location.reload()
      return
    }
    await refresh()
  } catch (e) {
    MessagePlugin.error((e as Error).message || t('admin.ownerFailed'))
  } finally {
    busy.value = false
  }
}

async function cancel(id: number) {
  busy.value = true
  try {
    await ownerApi.cancel(id)
    MessagePlugin.success(t('admin.ownerCancelled'))
    await refresh()
  } catch (e) {
    MessagePlugin.error((e as Error).message || t('admin.ownerFailed'))
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div v-if="visible" class="mc-owner">
    <!-- 有人想把站长转让给我 -->
    <div v-for="item in incoming" :key="'in-' + item.id" class="mc-owner__bar mc-owner__bar--ask">
      <div class="mc-owner__text">
        <div class="mc-owner__title">
          {{ t('admin.ownerIncoming', { name: item.fromNickname || item.fromUsername }) }}
        </div>
        <div class="mc-owner__desc">{{ t('admin.ownerIncomingDesc') }}</div>
      </div>
      <div class="mc-owner__actions">
        <UiButton size="small" variant="base" theme="primary" :loading="busy" @click="respond(item.id, true)">
          {{ t('admin.ownerAccept') }}
        </UiButton>
        <UiButton size="small" variant="outline" theme="default" :disabled="busy" @click="respond(item.id, false)">
          {{ t('admin.ownerDecline') }}
        </UiButton>
      </div>
    </div>

    <!-- 站长视角 -->
    <div v-if="isOwner" class="mc-owner__bar">
      <div class="mc-owner__text">
        <div class="mc-owner__title">
          <span class="mc-owner__title-main">{{ t('admin.ownerBarOwner') }}</span>
          <span v-if="!outgoing" class="mc-owner__hint">{{ t('admin.ownerBarDesc') }}</span>
          <span v-else class="mc-owner__hint">
            {{ t('admin.ownerOutgoing', { name: outgoing.toNickname || outgoing.toUsername }) }}
          </span>
        </div>
      </div>
      <div class="mc-owner__actions">
        <template v-if="outgoing">
          <UiButton size="small" variant="outline" theme="default" :disabled="busy" @click="cancel(outgoing.id)">
            {{ t('admin.ownerCancel') }}
          </UiButton>
        </template>
        <UiButton v-else size="small" variant="base" theme="primary" @click="picking ? (picking = false) : openPicker()">
          {{ t('admin.ownerTransfer') }}
        </UiButton>
      </div>
    </div>

    <!-- 选择接手人 -->
    <div v-if="isOwner && picking" class="mc-owner__picker">
      <div class="mc-owner__picker-head">{{ t('admin.ownerTransferPick') }}</div>
      <div v-if="staff.length === 0" class="mc-owner__empty">{{ t('admin.ownerNoStaff') }}</div>
      <button
        v-for="s in staff"
        :key="s.id"
        type="button"
        class="mc-owner__staff"
        :disabled="busy"
        @click="sendTransfer(s)"
      >
        <span class="mc-owner__staff-name">{{ s.nickname || s.username }}</span>
        <span class="mc-owner__staff-username">@{{ s.username }}</span>
        <span class="mc-owner__staff-send">{{ t('admin.ownerTransferSend') }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.mc-owner {
  display: flex;
  flex-direction: column;
  gap: var(--mc-sp-2);
  margin-bottom: var(--mc-sp-3);
}

.mc-owner__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--mc-sp-3);
  padding: var(--mc-sp-3) var(--mc-sp-4);
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  background: var(--td-bg-color-container);
}

.mc-owner__bar--ask {
  border-color: var(--td-warning-color-3, var(--mc-hairline));
  background: var(--td-warning-color-1, var(--td-bg-color-container));
}

.mc-owner__text {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.mc-owner__title {
  display: flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 2px var(--mc-sp-2);
  font-size: var(--mc-fs-body);
  font-weight: 600;
  color: var(--mc-text-strong);
}

.mc-owner__title-main {
  flex-shrink: 0;
  white-space: nowrap;
}

.mc-owner__hint {
  font-size: var(--mc-fs-caption);
  font-weight: 400;
  color: var(--mc-text-faint);
}

.mc-owner__desc {
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-muted);
}

.mc-owner__actions {
  display: flex;
  align-items: center;
  gap: var(--mc-sp-2);
  flex-shrink: 0;
}

.mc-owner__picker {
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  padding: var(--mc-sp-3);
  background: var(--td-bg-color-container);
  display: flex;
  flex-direction: column;
  gap: var(--mc-sp-2);
}

.mc-owner__picker-head {
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-muted);
}

.mc-owner__empty {
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-faint);
}

.mc-owner__staff {
  display: flex;
  align-items: center;
  gap: var(--mc-sp-2);
  width: 100%;
  padding: 8px 10px;
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-sm);
  background: transparent;
  cursor: pointer;
  text-align: left;
  color: var(--mc-text-strong);
  font: inherit;
}

.mc-owner__staff:hover:not(:disabled) {
  border-color: var(--td-brand-color);
  background: var(--td-brand-color-1, transparent);
}

.mc-owner__staff-name {
  font-weight: 600;
}

.mc-owner__staff-username {
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-faint);
}

.mc-owner__staff-send {
  margin-left: auto;
  font-size: var(--mc-fs-caption);
  color: var(--td-brand-color);
}
</style>