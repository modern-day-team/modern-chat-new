<script setup lang="ts">
import { computed } from 'vue'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import UiBadge from '@/components/ui/UiBadge.vue'
import { dayOffset, formatHm, formatMonthDay } from '@/composables/format'
import { useAppI18n } from '@/composables/useAppI18n'
import { AVATAR_FALLBACK_COLOR, GROUP_AVATAR_COLOR } from '@/config/avatar'
import { useConversationsStore } from '@/stores/conversations'
import { useWsStore } from '@/stores/ws'
import { callRecordTitleKey, formatCallDuration, parseCallRecord } from '@/lib/messageRules'
import type { Conversation } from '@/types/proto'

const props = defineProps<{
  conversation: Conversation
  active: boolean
}>()

const emit = defineEmits<{
  select: [convId: number]
  menu: [event: MouseEvent, conversation: Conversation]
}>()

const convStore = useConversationsStore()
const ws = useWsStore()
const { t } = useAppI18n()

const title = computed(() =>
  props.conversation.type === 1
    ? (props.conversation.peer?.nickname ?? '')
    : (props.conversation.name ?? ''),
)

const avatar = computed(() => {
  const conv = props.conversation
  return conv.type === 1
    ? {
        name: conv.peer?.nickname ?? '?',
        color: conv.peer?.avatarColor ?? AVATAR_FALLBACK_COLOR,
        src: conv.peer?.avatarThumb || conv.peer?.avatar,
      }
    : { name: conv.name ?? '#', color: GROUP_AVATAR_COLOR, src: conv.avatar }
})

const online = computed(() => {
  const conv = props.conversation
  return conv.type === 1 && conv.peer ? ws.onlineUsers.has(conv.peer.id) : false
})

const draft = computed(() => convStore.draftOf(props.conversation.id))

const preview = computed(() => {
  const conv = props.conversation
  if (conv.lastMessageType === 'recalled') return t('message.recalledPreview')
  if (conv.lastMessageType === 'encrypted') return t('message.encryptedPreview')
  if (!conv.lastMessagePreview) return t('chat.noMessage')
  if (conv.lastMessageType === 'image') return t('chat.previewImage')
  if (conv.lastMessageType === 'audio') return t('chat.previewVoice')
  if (conv.lastMessageType === 'sticker') return t('chat.previewSticker')
  if (conv.lastMessageType === 'video') return t('chat.previewVideo')
  if (conv.lastMessageType === 'file') return t('message.quoteFile')
  if (conv.lastMessageType === 'chatcard') return t('message.quoteCard')
  if (conv.lastMessageType === 'call') {
    const rec = parseCallRecord(conv.lastMessagePreview)
    return rec
      ? `${t(callRecordTitleKey(rec.mediaType))} · ${formatCallDuration(rec.seconds)}`
      : t('call.recordTitle')
  }
  return conv.lastMessagePreview
})

const displayTime = computed(() => {
  const ts = props.conversation.lastMessageAt
  if (!ts) return ''
  const date = new Date(ts)
  if (Number.isNaN(date.getTime())) return ''
  const offset = dayOffset(date)
  if (offset === 0) return formatHm(date)
  if (offset === 1) return t('message.yesterday')
  return formatMonthDay(date)
})
</script>

<template>
  <button
    type="button"
    class="mc-conv-item"
    :class="{ active, 'is-pinned': conversation.pinned }"
    :aria-current="active ? 'true' : undefined"
    @click="emit('select', conversation.id)"
    @contextmenu.prevent="emit('menu', $event, conversation)"
  >
    <AvatarBadge
      :name="avatar.name"
      :src="avatar.src"
      :color="avatar.color"
      :online="online"
    />
    <span class="mc-conv-item__mid">
      <span class="mc-conv-item__name">
        {{ title }}
        <svg
          v-if="conversation.muted"
          class="mc-conv-item__mute"
          width="11"
          height="11"
          viewBox="0 0 24 24"
          fill="none"
          aria-hidden="true"
        >
          <path
            d="M12 3.5a2 2 0 0 1 2 2v5.2l2.2 2.6a1 1 0 0 1-.77 1.64H8.57a1 1 0 0 1-.77-1.64L10 10.7V5.5a2 2 0 0 1 2-2Z"
            stroke="currentColor"
            stroke-width="1.5"
          />
          <path d="M4 4l16 16" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
        </svg>
      </span>
      <span class="mc-conv-item__preview text-secondary">
        <span v-if="conversation.mentionUnread" class="mc-conv-item__mention">
          {{ t('chat.someoneAtMe') }}
        </span>
        <span v-else-if="draft" class="mc-conv-item__draft">{{ t('chat.draft') }}</span>
        {{ preview }}
      </span>
    </span>
    <span class="mc-conv-item__right">
      <span class="text-placeholder mc-conv-item__time num">{{ displayTime }}</span>
      <span
        v-if="conversation.muted && conversation.unreadCount > 0"
        class="mc-conv-item__dot"
        aria-hidden="true"
      />
      <UiBadge v-else-if="conversation.unreadCount > 0" :count="conversation.unreadCount" size="small" />
    </span>
  </button>
</template>

<style scoped>
.mc-conv-item {
  width: 100%;
  height: 60px;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 10px;
  border: none;
  border-radius: var(--mc-radius-md);
  background: transparent;
  box-sizing: border-box;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition:
    background-color var(--mc-dur-fast) var(--mc-ease-out),
    color var(--mc-dur-fast) var(--mc-ease-out),
    box-shadow var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-conv-item:hover {
  background: var(--td-bg-color-secondarycontainer);
}

.mc-conv-item:hover :deep(.mc-avatar) {
  transform: scale(1.04);
}

.mc-conv-item.active {
  background: var(--td-bg-color-container-active);
}

.mc-conv-item.active :deep(.mc-avatar) {
  box-shadow: 0 0 0 2px var(--mc-selection);
}

.mc-conv-item.is-pinned {
  box-shadow: inset 2px 0 0 var(--td-brand-color);
}

.mc-conv-item:focus-visible {
  outline: 2px solid var(--td-brand-color);
  outline-offset: -2px;
}

.mc-conv-item__mid {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.mc-conv-item__name {
  display: block;
  font-size: var(--mc-fs-emphasis);
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-conv-item.active .mc-conv-item__name {
  font-weight: 600;
}

.mc-conv-item__preview {
  display: block;
  font-size: 12px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-conv-item__right {
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  gap: 4px;
  flex-shrink: 0;
}

.mc-conv-item__time {
  font-size: 11px;
}

.mc-conv-item__mute {
  flex-shrink: 0;
  margin-left: 4px;
  vertical-align: -1px;
  color: var(--td-text-color-placeholder);
}

.mc-conv-item__mention,
.mc-conv-item__draft {
  margin-right: 3px;
}

.mc-conv-item__mention {
  color: var(--td-error-color);
}

.mc-conv-item__draft {
  color: var(--td-brand-color);
}

.mc-conv-item__dot {
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--td-error-color);
}
</style>
