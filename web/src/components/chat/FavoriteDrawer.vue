<script setup lang="ts">
import UiButton from '@/components/ui/UiButton.vue'
import UiDrawer from '@/components/ui/UiDrawer.vue'
import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { computed, ref, watch } from 'vue'
import { MessagePlugin } from '@/components/ui/feedback'

import { UNKNOWN_AVATAR_COLOR } from '@/config/avatar'
import { useAppI18n } from '@/composables/useAppI18n'
import { formatFullHm } from '@/composables/format'
import { useConversationsStore } from '@/stores/conversations'
import { useE2EEStore } from '@/stores/e2ee'
import { useFavoritesStore } from '@/stores/favorites'
import type { FavoriteItem } from '@/types/proto'

const visible = defineModel<boolean>({ default: false })
const favorites = useFavoritesStore()
const convStore = useConversationsStore()
const e2ee = useE2EEStore()
// 收藏的 E2EE 消息正文按 messageId 缓存本地解密结果
const decrypted = ref<Record<number, string>>({})
const { t, te } = useAppI18n()

const loading = ref(false)
const busyId = ref<number | null>(null)

watch(
  visible,
  async (v) => {
    if (!v) return
    loading.value = true
    try {
      await favorites.load(true)
      const next: Record<number, string> = {}
      const queue = favorites.items.filter(
        (item) =>
          !item.isRecalled &&
          (item.content.startsWith('enc1.') || item.content.startsWith('enc2.')),
      )
      // 限制并发（最多 4 条）：避免收藏较多时同时触发大量取钥请求
      for (let i = 0; i < queue.length; i += 4) {
        const batch = queue.slice(i, i + 4)
        await Promise.all(
          batch.map(async (item) => {
            const plain = await e2ee
              .decrypt(item.conversationId, item.content, 'msg')
              .catch(() => null)
            if (plain) next[item.messageId] = plain
          }),
        )
      }
      decrypted.value = next
    } catch (e) {
      void MessagePlugin.error(te(e))
    } finally {
      loading.value = false
    }
  },
  { immediate: true },
)

/** 会话名：服务端已按群名 / 单聊对方昵称填充，极端情况下回退到本地会话列表 */
function convLabel(item: FavoriteItem): string {
  if (item.convName) return item.convName
  const c = convStore.convById(item.conversationId)
  if (!c) return t('favorites.unknownConv')
  return c.type === 1 ? (c.peer?.nickname ?? t('favorites.unknownConv')) : (c.name ?? t('favorites.unknownConv'))
}

function previewText(item: FavoriteItem): string {
  if (item.isRecalled) return t('message.recalledPreview')
  const plain = decrypted.value[item.messageId]
  if (plain) {
    return item.msgType === 'chatcard' ? t('message.quoteCard') : plain
  }
  if (item.content.startsWith('enc1.') || item.content.startsWith('enc2.')) return t('message.encryptedPreview')
  if (item.msgType === 'image') return t('chat.previewImage')
  if (item.msgType === 'audio') return t('chat.previewVoice')
  // 新增 sticker 类型后这里漏了一档，收藏的表情会显示成 /uploads/xxx.png
  if (item.msgType === 'sticker') return t('chat.previewSticker')
  if (item.msgType === 'video') return t('chat.previewVideo')
  // 卡片的 content 是快照 JSON，直接显示会是一坨大括号
  if (item.msgType === 'chatcard') return t('message.quoteCard')
  return item.content
}

function fmtTime(ts: string): string {
  return formatFullHm(ts)
}

const count = computed(() => favorites.items.length)

async function openItem(item: FavoriteItem) {
  visible.value = false
  if (!convStore.conversations.some((c) => c.id === item.conversationId)) {
    await convStore.loadConversations().catch(() => undefined)
  }
  await convStore.openConversation(item.conversationId)
}

async function unfavorite(item: FavoriteItem) {
  if (busyId.value) return
  busyId.value = item.messageId
  try {
    await favorites.remove(item.messageId)
    void MessagePlugin.success(t('favorites.removed'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    busyId.value = null
  }
}
</script>

<template>
  <UiDrawer v-model:visible="visible" :header="`${t('favorites.title')}（${count}）`" size="440px">
    <div class="mc-fav">
      <div v-if="loading" class="text-placeholder mc-fav__empty">{{ t('common.loading') }}</div>
      <template v-else>
        <div v-for="item in favorites.items" :key="item.messageId" class="mc-fav__item">
          <div class="mc-fav__head">
            <AvatarBadge :name="item.senderNickname || '?'" :color="UNKNOWN_AVATAR_COLOR" :size="28" />
            <span class="mc-fav__sender">{{ item.senderNickname }}</span>
            <span class="mc-fav__conv text-placeholder">{{ convLabel(item) }}</span>
            <span class="mc-fav__time text-placeholder num">{{ fmtTime(item.createdAt) }}</span>
          </div>

          <div class="mc-fav__content">
            <!-- 表情也按图显示（比一行 [表情] 更直观），只是尺寸更小 -->
            <template
              v-if="!item.isRecalled && (item.msgType === 'image' || item.msgType === 'sticker')"
            >
              <img
                class="mc-fav__image"
                :class="{ 'is-sticker': item.msgType === 'sticker' }"
                :src="item.content"
                alt=""
                decoding="async"
              />
            </template>
            <p v-else class="mc-fav__text" :class="{ 'text-placeholder': item.isRecalled }">
              {{ previewText(item) }}
            </p>
          </div>

          <div class="mc-fav__ops">
            <UiButton size="small" variant="text" @click="openItem(item)">
              {{ t('favorites.open') }}
            </UiButton>
            <UiButton
              size="small"
              variant="text"
              theme="danger"
              :loading="busyId === item.messageId"
              :disabled="busyId !== null && busyId !== item.messageId"
              @click="unfavorite(item)"
            >
              {{ t('favorites.remove') }}
            </UiButton>
          </div>
        </div>

        <div v-if="!favorites.items.length" class="mc-fav__empty">
          <svg
            class="mc-fav__empty-icon"
            width="36"
            height="36"
            viewBox="0 0 24 24"
            fill="none"
            aria-hidden="true"
          >
            <path
              d="M12 3.6l2.6 5.3 5.9.9-4.3 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.5 9.8l5.9-.9z"
              stroke="currentColor"
              stroke-width="1.4"
              stroke-linejoin="round"
            />
          </svg>
          <p class="mc-fav__empty-title">{{ t('favorites.emptyTitle') }}</p>
          <p class="mc-fav__empty-hint text-placeholder">{{ t('favorites.empty') }}</p>
        </div>
      </template>
    </div>
  </UiDrawer>
</template>

<style scoped>
.mc-fav {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.mc-fav__item {
  border: 1px solid var(--mc-hairline);
  border-radius: var(--mc-radius-md);
  padding: 12px 14px;
  background: var(--td-bg-color-container);
  transition:
    border-color var(--mc-dur-fast) var(--mc-ease-out),
    box-shadow var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-fav__item:hover {
  border-color: var(--td-component-border);
  box-shadow: var(--mc-shadow-1);
}

.mc-fav__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.mc-fav__sender {
  font-size: 13px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 40%;
}

.mc-fav__conv {
  flex: 1;
  min-width: 0;
  font-size: 12px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-fav__time {
  font-size: 11px;
  flex-shrink: 0;
}

.mc-fav__content {
  margin: 8px 0 6px;
}

.mc-fav__text {
  margin: 0;
  font-size: 13px;
  line-height: 1.6;
  white-space: pre-wrap;
  word-break: break-word;
}

.mc-fav__image.is-sticker {
  max-width: 96px;
  max-height: 96px;
  object-fit: contain;
}

.mc-fav__image {
  display: block;
  max-width: 100%;
  max-height: 180px;
  border-radius: var(--mc-radius-sm);
  object-fit: cover;
}

.mc-fav__ops {
  display: flex;
  justify-content: flex-end;
  gap: 4px;
}

.mc-fav__empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  text-align: center;
  padding: 72px 24px;
}

.mc-fav__empty-icon {
  color: var(--td-text-color-placeholder);
  opacity: 0.7;
  margin-bottom: 4px;
}

.mc-fav__empty-title {
  margin: 0;
  font-size: var(--mc-fs-emphasis);
  font-weight: 500;
  color: var(--td-text-color-primary);
}

.mc-fav__empty-hint {
  margin: 0;
  font-size: var(--mc-fs-sm);
  line-height: 1.5;
  max-width: 240px;
}
</style>