<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import UiInputNumber from '@/components/ui/UiInputNumber.vue'
import UiTag from '@/components/ui/UiTag.vue'
import { MessagePlugin } from '@/components/ui/feedback'
import { onMounted, reactive, ref } from 'vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { copyText } from '@/composables/clipboard'
import { formatMonthDayHm } from '@/composables/format'
import { adminApi, type InviteCode } from '@/core/network/endpoints'

/**
 * 注册邀请码面板：批量生成 / 停用启用 / 复制 / 过期与用尽状态。
 *
 * 自加载：父组件按页签 v-if 挂载（进入页签才请求），条数通过 count 事件回传给
 * 面板标题的「共 N 项」标签。
 */
const emit = defineEmits<{ (e: 'count', n: number): void }>()
const { t, te } = useAppI18n()

const invites = ref<InviteCode[]>([])
const invitesLoading = ref(false)
const inviteForm = reactive({ maxUses: 1, expiresDays: 7, count: 1 })

async function fetchInvites() {
  invitesLoading.value = true
  try {
    const list = await adminApi.invites()
    invites.value = Array.isArray(list) ? list : []
    emit('count', invites.value.length)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    invitesLoading.value = false
  }
}

onMounted(() => {
  void fetchInvites()
})

async function createInvites() {
  try {
    const created = await adminApi.createInvites({
      maxUses: inviteForm.maxUses,
      expiresDays: inviteForm.expiresDays,
      count: inviteForm.count,
    })
    invites.value = [...(Array.isArray(created) ? created : []), ...invites.value]
    emit('count', invites.value.length)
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
</script>

<template>
  <div class="mc-admin__panel" role="tabpanel">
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
        <UiTag v-if="row.disabled" theme="default" variant="light">{{
          t('admin.inviteDisabled')
        }}</UiTag>
        <UiTag
          v-else-if="inviteExpired(row) || row.uses >= row.maxUses"
          theme="warning"
          variant="light"
          >{{ t('admin.inviteExhausted') }}</UiTag
        >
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
</template>

<style scoped>
.mc-admin__hint {
  margin: 0 0 12px;
  font-size: 12px;
  line-height: 1.5;
}

/* 表单字段壳：与设置页同款（本组件内独立声明，避免跨组件 scoped 失效） */
.mc-settings__field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: var(--mc-fs-sm);
  color: var(--td-text-color-secondary);
}

.mc-settings__warn {
  margin: 10px 0 0;
  font-size: var(--mc-fs-sm);
  color: var(--td-warning-color);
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
</style>
