<script setup lang="ts">
import UiDialog from '@/components/ui/UiDialog.vue'
import UiPopup from '@/components/ui/UiPopup.vue'
import UiButton from '@/components/ui/UiButton.vue'
import UiInput from '@/components/ui/UiInput.vue'
import { computed, nextTick, ref, watch } from 'vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import { AddIcon, ChatIcon, SearchIcon, UserCircleIcon } from '@/components/ui/icons'
import { RecycleScroller } from 'vue-virtual-scroller'
import 'vue-virtual-scroller/dist/vue-virtual-scroller.css'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import ContextMenu, { type ContextMenuItem } from '@/components/common/ContextMenu.vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { copyText } from '@/composables/clipboard'
import { GROUP_AVATAR_COLOR } from '@/config/avatar'
import { convApi, searchApi, userApi } from '@/core/network/endpoints'
import { useAuthStore } from '@/stores/auth'
import { useConversationsStore } from '@/stores/conversations'
import { useFriendsStore } from '@/stores/friends'
import { useWsStore } from '@/stores/ws'
import type { Conversation, SearchHit, User } from '@/types/proto'
import ConversationRow from './ConversationRow.vue'

/** 会话 / 联系人列表栏（第二栏，视图由图标栏驱动） */
const props = defineProps<{ view: 'chats' | 'contacts' }>()
const emit = defineEmits<{ 'open-add-friend': [] }>()

const auth = useAuthStore()
const convStore = useConversationsStore()
const friendsStore = useFriendsStore()
const ws = useWsStore()
const { t, te } = useAppI18n()

// ===== 搜索（人 + 群） =====

const kw = ref('')
const searching = ref(false)
const userResults = ref<User[]>([])
const groupResults = ref<Conversation[]>([])
const messageResults = ref<SearchHit[]>([])
/** 搜索请求序号：快速改词/连续回车时，只接受最后一次请求的结果 */
let searchSeq = 0

async function onSearch() {
  const k = kw.value.trim()
  if (!k) {
    searchSeq += 1
    userResults.value = []
    groupResults.value = []
    messageResults.value = []
    return
  }
  const seq = ++searchSeq
  searching.value = true
  try {
    const [users, groups, messages, localMessages] = await Promise.all([
      userApi.search(k),
      convApi.searchGroups(k),
      searchApi.messages(k, undefined, 20),
      convStore.searchLocalEncryptedMessages(k, undefined, 20),
    ])
    // 已有更新的请求发出，丢弃本次过期结果（否则旧关键词覆盖新结果）
    if (seq !== searchSeq) return
    userResults.value = users.filter((u) => u.id !== auth.user?.id)
    groupResults.value = groups
    const merged = new Map<string, SearchHit>()
    for (const hit of [...(Array.isArray(messages) ? messages : []), ...localMessages]) {
      merged.set(`${hit.conversationId}:${hit.messageId}`, hit)
    }
    messageResults.value = [...merged.values()]
      .sort((a, b) => new Date(b.createdAt).getTime() - new Date(a.createdAt).getTime())
      .slice(0, 20)
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    if (seq === searchSeq) searching.value = false
  }
}

/** 点搜索结果：打开对应会话并尽量定位到原消息（太旧时只定位到会话） */
async function openMessageHit(hit: SearchHit) {
  const ok = await convStore.openConversationAtMessage(hit.conversationId, hit.messageId)
  kw.value = ''
  messageResults.value = []
  userResults.value = []
  groupResults.value = []
  if (!ok) void MessagePlugin.warning(t('chat.searchJumpOld'))
}

/** 搜索结果里的消息正文：媒体消息不能直接展示 URL */
function searchPreview(hit: SearchHit): string {
  if (hit.msgType === 'image') return t('chat.previewImage')
  if (hit.msgType === 'audio') return t('chat.previewVoice')
  if (hit.msgType === 'sticker') return t('message.quoteSticker')
  if (hit.msgType === 'video') return t('message.quoteVideo')
  if (hit.msgType === 'chatcard') return t('message.quoteCard')
  if (hit.msgType !== 'text') return t('message.unknownType', { type: hit.msgType })
  return hit.content
}

/**
 * 正在处理的条目（`single-3` / `join-5` / `req-7`）。
 * 这些操作都在列表项上单击触发，连续点两下会发两次请求：
 * 加群第二次必然报「已在群中」、同意好友第二次报「已处理」——对用户就是莫名报错。
 */
const busyKey = ref('')

async function startSingle(u: User) {
  if (busyKey.value) return
  busyKey.value = `single-${u.id}`
  try {
    const conv = await convApi.createSingle(u.id)
    convStore.upsertConversation(conv)
    await convStore.openConversation(conv.id)
    kw.value = ''
    userResults.value = []
    messageResults.value = []
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    busyKey.value = ''
  }
}

async function joinGroup(g: Conversation) {
  if (busyKey.value) return
  busyKey.value = `join-${g.id}`
  try {
    await convApi.join(g.id)
    await convStore.loadConversations()
    await convStore.openConversation(g.id)
    kw.value = ''
    groupResults.value = []
    messageResults.value = []
    void MessagePlugin.success(t('chat.joinedGroup', { name: g.name ?? '' }))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    busyKey.value = ''
  }
}

// ===== 好友 =====

async function handleRequest(id: number, accept: boolean) {
  if (busyKey.value) return
  busyKey.value = `req-${id}`
  try {
    await friendsStore.handle(id, accept)
    void MessagePlugin.success(accept ? t('friends.acceptOk') : t('friends.rejectOk'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    busyKey.value = ''
  }
}

async function removeFriend(friendId: number, nickname: string) {
  const dialog = DialogPlugin.confirm({
    header: t('friends.removeTitle'),
    body: t('friends.removeBody', { name: nickname }),
    confirmBtn: { content: t('friends.remove'), theme: 'danger' },
    onConfirm: async () => {
      try {
        await friendsStore.remove(friendId)
        void MessagePlugin.success(t('friends.removeOk'))
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}

async function openFriendChat(friendId: number) {
  try {
    const conv = await convApi.createSingle(friendId)
    convStore.upsertConversation(conv)
    await convStore.openConversation(conv.id)
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

// ===== 会话展示 =====

function convName(c: Conversation): string {
  return c.type === 1 ? (c.peer?.nickname ?? '') : (c.name ?? '')
}

// ===== 新建（加好友 / 建群）=====
// 信息架构：这两个是高频动作，常驻列表栏顶部，不再藏进图标栏的二级菜单。
const newMenuVisible = ref(false)
const createGroupVisible = ref(false)
const groupName = ref('')
const creatingGroup = ref(false)

function menuAddFriend() {
  newMenuVisible.value = false
  emit('open-add-friend')
}

function menuNewGroup() {
  newMenuVisible.value = false
  groupName.value = ''
  createGroupVisible.value = true
}

async function doCreateGroup() {
  const name = groupName.value.trim()
  if (!name || creatingGroup.value) return
  creatingGroup.value = true
  try {
    const conv = await convApi.createGroup(name)
    createGroupVisible.value = false
    groupName.value = ''
    await convStore.loadConversations()
    await convStore.openConversation(conv.id)
    void MessagePlugin.success(t('chat.createGroupOk'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    creatingGroup.value = false
  }
}

// ===== 会话右键菜单 =====

const convMenuVisible = ref(false)
const convMenuX = ref(0)
const convMenuY = ref(0)
const convMenuTarget = ref<Conversation | null>(null)

function openConvMenu(e: MouseEvent, c: Conversation) {
  convMenuTarget.value = c
  convMenuX.value = e.clientX
  convMenuY.value = e.clientY
  convMenuVisible.value = true
}

const convMenuItems = computed<ContextMenuItem[]>(() => {
  const c = convMenuTarget.value
  if (!c) return []
  const items: ContextMenuItem[] = [
    { key: 'pin', label: convStore.isPinned(c.id) ? t('chat.unpin') : t('chat.pin') },
    { key: 'mute', label: convStore.isMuted(c.id) ? t('chat.unmute') : t('chat.mute') },
    { key: 'archive', label: convStore.isArchived(c.id) ? t('chat.unarchive') : t('chat.archive') },
  ]
  // 有未读或有 @ 我未读都该给出「标记已读」；只看 unreadCount 时，
  // 免打扰会话（红点被压成小圆点）会没有任何入口
  if (c.unreadCount > 0 || c.mentionUnread) items.push({ key: 'read', label: t('chat.markRead') })
  items.push({ key: 'copyName', label: t('chat.copyName'), dividerBefore: true })
  items.push({ key: 'clear', label: t('chat.clearHistory'), danger: true })
  items.push({ key: 'delete', label: t('chat.deleteConversation'), danger: true })
  return items
})

/** 标记已读：直接用会话上的 lastMessageId 作为 upToId，不必先打开会话 */
async function markConvRead(c: Conversation) {
  const upTo = c.lastMessageId ?? 0
  if (upTo <= 0) return
  try {
    await convApi.read(c.id, upTo)
    c.unreadCount = 0
    // 服务端 MarkRead 会一并清 mention_unread：本地也要清，
    // 否则「有人@我」的红点要等刷新才消失
    c.mentionUnread = false
    c.lastReadMessageId = Math.max(c.lastReadMessageId ?? 0, upTo)
    void MessagePlugin.success(t('chat.markedRead'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  }
}

async function copyName(text: string) {
  const ok = await copyText(text)
  if (ok) void MessagePlugin.success(t('chat.copied'))
  else void MessagePlugin.error(t('chat.copyFailed'))
}

function onConvMenuSelect(key: string) {
  const c = convMenuTarget.value
  if (!c) return
  if (key === 'pin') void convStore.togglePin(c.id).catch((e) => MessagePlugin.error(te(e)))
  if (key === 'mute') void convStore.toggleMute(c.id).catch((e) => MessagePlugin.error(te(e)))
  if (key === 'archive') {
    void convStore
      .toggleArchive(c.id)
      .then(() =>
        MessagePlugin.success(
          convStore.isArchived(c.id) ? t('chat.archived') : t('chat.unarchived'),
        ),
      )
      .catch((e) => MessagePlugin.error(te(e)))
  }
  if (key === 'read') void markConvRead(c)
  if (key === 'copyName') void copyName(convName(c))
  if (key === 'clear') confirmClear(c)
  if (key === 'delete') confirmDelete(c)
}

function confirmClear(c: Conversation) {
  const dialog = DialogPlugin.confirm({
    header: t('chat.clearHistoryTitle'),
    body: t('chat.clearHistoryBody'),
    theme: 'danger',
    onConfirm: async () => {
      try {
        await convStore.clearConversation(c.id)
        void MessagePlugin.success(t('chat.clearHistoryOk'))
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}

function confirmDelete(c: Conversation) {
  const dialog = DialogPlugin.confirm({
    header: t('chat.deleteTitle'),
    body: t('chat.deleteBody'),
    theme: 'danger',
    onConfirm: async () => {
      try {
        await convStore.removeConversation(c.id)
        void MessagePlugin.success(t('chat.deleted'))
      } catch (e) {
        void MessagePlugin.error(te(e))
      }
      dialog.destroy()
    },
  })
}

const sortedConvs = computed(() => {
  // 系统公告会话在 store 维护的顺序缓存里已排除
  let list = convStore.orderedConversations
  const f = convStore.filter
  if (f === 'archived') {
    list = list.filter((c) => c.archived)
  } else {
    // 归档会话只出现在「归档」筛选里
    list = list.filter((c) => !c.archived)
    if (f === 'unread') list = list.filter((c) => c.unreadCount > 0)
    else if (f === 'single') list = list.filter((c) => c.type === 1)
    else if (f === 'group') list = list.filter((c) => c.type === 2)
  }
  return list
})

// 固定行高 + 复用可见行：500 个会话不再常驻 500 棵 DOM 子树。行高由
// ConversationRow 的 60px + cell 上下各 2px 组成，改样式时要同步改这里。
const CONV_ITEM_SIZE = 64
const convScroller = ref<{
  scrollToItem: (index: number, options?: ScrollToOptions) => void
} | null>(null)
let visibleStart = 0
let visibleEnd = 20

function onScrollerUpdate(
  _start: number,
  _end: number,
  nextVisibleStart: number,
  nextVisibleEnd: number,
) {
  visibleStart = nextVisibleStart
  visibleEnd = nextVisibleEnd
}

function revealActiveConversation(force = false) {
  if (props.view !== 'chats') return
  const id = convStore.currentConvId
  if (id == null) return
  void nextTick(() => {
    const index = sortedConvs.value.findIndex((c) => c.id === id)
    // 点击已在视口内的会话时不要把它强行滚到顶部；只有当前项在视口外
    // （或刚切回会话视图）才定位。
    if (index >= 0 && (force || index < visibleStart || index >= visibleEnd)) {
      convScroller.value?.scrollToItem(index)
    }
  })
}

watch(
  () => convStore.currentConvId,
  () => revealActiveConversation(),
)
watch(
  () => props.view,
  () => {
    visibleStart = 0
    visibleEnd = 20
    revealActiveConversation(true)
  },
)
</script>

<template>
  <aside class="mc-sidebar">
    <!-- 搜索：人 / 群 -->
    <div class="mc-sidebar__search">
      <UiInput
        v-model="kw"
        :placeholder="t('chat.searchPlaceholder')"
        clearable
        @change="onSearch"
        @enter="onSearch"
      >
        <template #prefix-icon><SearchIcon /></template>
      </UiInput>
      <!-- 新建：加好友 / 建群（高频动作，一层可达） -->
      <UiPopup
        v-model:visible="newMenuVisible"
        placement="bottom-right"
        :label="t('chat.moreMenu')"
      >
        <UiButton
          class="mc-sidebar__new"
          variant="outline"
          :aria-label="t('chat.moreMenu')"
          :title="t('chat.moreMenu')"
        >
          <AddIcon />
        </UiButton>
        <template #content>
          <ul class="mc-sidebar__new-menu">
            <li>
              <button type="button" @click="menuAddFriend">{{ t('chat.menuFriend') }}</button>
            </li>
            <li>
              <button type="button" @click="menuNewGroup">{{ t('chat.menuGroup') }}</button>
            </li>
          </ul>
        </template>
      </UiPopup>
    </div>

    <div v-if="kw.trim()" class="mc-sidebar__results">
      <div v-if="userResults.length" class="mc-sidebar__group-label">
        {{ t('chat.groupUsers') }}
      </div>
      <div v-if="userResults.length" class="mc-sidebar__result-list">
        <button
          v-for="u in userResults"
          :key="u.id"
          type="button"
          class="mc-sidebar__result-item"
          :class="{ 'is-busy': busyKey === `single-${u.id}` }"
          @click="startSingle(u)"
        >
          <AvatarBadge
            :name="u.nickname"
            :src="u.avatarThumb || u.avatar"
            :color="u.avatarColor"
            :size="32"
          />
          <span class="mc-sidebar__result-name">{{ u.nickname }}</span>
          <span class="text-placeholder">@{{ u.username }}</span>
        </button>
      </div>
      <div v-if="groupResults.length" class="mc-sidebar__group-label">
        {{ t('chat.groupChats') }}
      </div>
      <div v-if="groupResults.length" class="mc-sidebar__result-list">
        <button
          v-for="g in groupResults"
          :key="g.id"
          type="button"
          class="mc-sidebar__result-item"
          :class="{ 'is-busy': busyKey === `join-${g.id}` }"
          @click="joinGroup(g)"
        >
          <AvatarBadge
            :name="g.name ?? '#'"
            :src="g.avatar"
            :color="GROUP_AVATAR_COLOR"
            :size="32"
          />
          <span class="mc-sidebar__result-name">{{ g.name }}</span>
          <span class="text-placeholder num">{{
            t('chat.membersCount', { n: g.memberCount })
          }}</span>
        </button>
      </div>
      <div v-if="messageResults.length" class="mc-sidebar__group-label">
        {{ t('chat.groupMessages') }}
      </div>
      <button
        v-for="hit in messageResults"
        :key="hit.messageId"
        type="button"
        class="mc-sidebar__msg-hit"
        @click="openMessageHit(hit)"
      >
        <span class="mc-sidebar__msg-hit-top">
          <span class="mc-sidebar__msg-hit-conv">{{ hit.convName }}</span>
          <span class="text-placeholder mc-sidebar__msg-hit-meta num">{{
            hit.senderNickname
          }}</span>
        </span>
        <span class="mc-sidebar__msg-hit-text text-secondary">{{ searchPreview(hit) }}</span>
      </button>
      <div
        v-if="!userResults.length && !groupResults.length && !messageResults.length && !searching"
        class="text-placeholder mc-sidebar__empty"
      >
        {{ t('chat.noResults') }}
      </div>
    </div>

    <!-- 会话列表 -->
    <div v-else-if="props.view === 'chats'" class="mc-sidebar__list mc-sidebar__list--virtual">
      <RecycleScroller
        v-if="sortedConvs.length"
        ref="convScroller"
        class="mc-sidebar__scroller"
        :items="sortedConvs"
        :item-size="CONV_ITEM_SIZE"
        key-field="id"
        :buffer="400"
        @update="onScrollerUpdate"
      >
        <template #before><div class="mc-sidebar__edge" /></template>
        <template #default="{ item }">
          <div class="mc-sidebar__conv-cell">
            <ConversationRow
              :conversation="item"
              :active="item.id === convStore.currentConvId"
              @select="convStore.openConversation"
              @menu="openConvMenu"
            />
          </div>
        </template>
        <template #after><div class="mc-sidebar__edge mc-sidebar__edge--after" /></template>
      </RecycleScroller>
      <div v-else class="mc-sidebar__empty">
        <ChatIcon />
        <p>{{ t('chat.noConversation') }}</p>
      </div>
    </div>

    <!-- 联系人 -->
    <div v-else class="mc-sidebar__list">
      <div class="mc-sidebar__add-friend">
        <UiButton block variant="outline" @click="emit('open-add-friend')">{{
          t('friends.addTitle')
        }}</UiButton>
      </div>

      <template v-if="friendsStore.pendingRequests.length">
        <div class="mc-sidebar__group-label">{{ t('friends.requests') }}</div>
        <div v-for="r in friendsStore.pendingRequests" :key="r.id" class="mc-friend-item">
          <AvatarBadge
            :name="r.from.nickname"
            :src="r.from.avatarThumb || r.from.avatar"
            :color="r.from.avatarColor"
            :size="32"
          />
          <span class="mc-sidebar__friend-name">{{ r.from.nickname }}</span>
          <div class="mc-friend-item__actions">
            <UiButton
              size="small"
              theme="primary"
              variant="text"
              :loading="busyKey === `req-${r.id}`"
              :disabled="!!busyKey && busyKey !== `req-${r.id}`"
              @click="handleRequest(r.id, true)"
            >
              {{ t('friends.accept') }}
            </UiButton>
            <UiButton
              size="small"
              variant="text"
              :disabled="!!busyKey && busyKey !== `req-${r.id}`"
              @click="handleRequest(r.id, false)"
            >
              {{ t('friends.reject') }}
            </UiButton>
          </div>
        </div>
      </template>

      <div class="mc-sidebar__group-label">
        {{ t('friends.mine', { n: friendsStore.accepted.length }) }}
      </div>
      <div v-for="f in friendsStore.accepted" :key="f.id" class="mc-friend-item">
        <AvatarBadge
          :name="f.friend.nickname"
          :src="f.friend.avatarThumb || f.friend.avatar"
          :color="f.friend.avatarColor"
          :size="32"
          :online="ws.onlineUsers.has(f.friend.id)"
        />
        <span class="mc-sidebar__friend-name">{{ f.friend.nickname }}</span>
        <div class="mc-friend-item__actions">
          <UiButton size="small" variant="text" @click="openFriendChat(f.friend.id)">{{
            t('friends.send')
          }}</UiButton>
          <UiButton
            size="small"
            variant="text"
            theme="danger"
            @click="removeFriend(f.friend.id, f.friend.nickname)"
          >
            {{ t('friends.remove') }}
          </UiButton>
        </div>
      </div>
      <div v-if="!friendsStore.accepted.length" class="mc-sidebar__empty">
        <UserCircleIcon />
        <p>{{ t('friends.empty') }}</p>
      </div>
    </div>

    <!-- 会话右键菜单 -->
    <ContextMenu
      v-model:visible="convMenuVisible"
      :x="convMenuX"
      :y="convMenuY"
      :items="convMenuItems"
      @select="onConvMenuSelect"
    />

    <!-- 新建群聊 -->
    <UiDialog
      v-model:visible="createGroupVisible"
      :header="t('chat.createGroupTitle')"
      :confirm-btn="{ content: t('chat.createGroup'), theme: 'primary' }"
      :confirm-btn-loading="creatingGroup"
      @confirm="doCreateGroup"
    >
      <UiInput
        v-model="groupName"
        :placeholder="t('chat.groupName')"
        clearable
        @enter="doCreateGroup"
      />
    </UiDialog>
  </aside>
</template>

<style scoped>
.mc-sidebar {
  /* 宽度由布局 store 提供（可拖拽调整），默认值与历史实现一致 */
  width: var(--mc-w-conv, 300px);
  flex-shrink: 0;
  display: flex;
  flex-direction: column;
  border-right: 1px solid var(--td-component-border);
  background: var(--td-bg-color-container);
  overflow: hidden;
}

.mc-sidebar__search {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 12px 10px;
  background: var(--td-bg-color-container);
  border-bottom: 1px solid var(--mc-hairline);
}

/* 新建按钮：与搜索框等高，不抢视觉重心 */
.mc-sidebar__new {
  width: 32px;
  height: 32px;
  padding: 0;
  flex-shrink: 0;
  border-radius: var(--mc-radius-sm);
}

.mc-sidebar__new-menu {
  list-style: none;
  margin: 0;
  padding: 4px;
  min-width: 132px;
}

.mc-sidebar__new-menu button {
  display: block;
  width: 100%;
  padding: 8px 10px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: none;
  font: inherit;
  font-size: 13px;
  text-align: left;
  color: var(--td-text-color-primary);
  cursor: pointer;
  transition: background-color var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-sidebar__new-menu button:hover {
  background: var(--td-bg-color-secondarycontainer);
}

.mc-sidebar__results,
.mc-sidebar__list {
  flex: 1;
  overflow-y: auto;
  padding: 6px 8px 12px;
  animation: mc-fade-up var(--mc-dur-base) var(--mc-ease-out);
}

.mc-sidebar__list--virtual {
  padding: 0;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

.mc-sidebar__scroller {
  flex: 1;
  min-height: 0;
}

.mc-sidebar__conv-cell {
  height: 64px;
  padding: 2px 8px;
  box-sizing: border-box;
}

.mc-sidebar__edge {
  height: 6px;
}

.mc-sidebar__edge--after {
  height: 12px;
}

.mc-sidebar__group-label {
  font-size: 12px;
  font-weight: 500;
  letter-spacing: 0.02em;
  color: var(--mc-text-faint);
  padding: 16px 8px 6px;
}

.mc-sidebar__empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 10px;
  padding: 44px 20px;
  color: var(--mc-text-faint);
  text-align: center;
  animation: mc-fade-up var(--mc-dur-slow) var(--mc-ease-out);
}

/* 空态图标收进一个浅底圆形，避免裸图标在列表里显得单薄 */
.mc-sidebar__empty svg {
  width: 40px;
  height: 40px;
  padding: 10px;
  border-radius: 50%;
  background: var(--td-bg-color-secondarycontainer);
  opacity: 0.85;
  box-sizing: border-box;
}

.mc-sidebar__empty p {
  margin: 0;
  font-size: 12px;
  line-height: 1.6;
}

.mc-sidebar__add-friend {
  display: flex;
  gap: 6px;
  padding: 6px 8px 10px;
}

.mc-sidebar__result-list {
  display: flex;
  flex-direction: column;
}

.mc-sidebar__result-item {
  cursor: pointer;
  width: 100%;
  border: none;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  border-radius: var(--mc-radius-sm);
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  animation: mc-fade-up var(--mc-dur-base) var(--mc-ease-out) both;
}

/* 正在处理（发起会话 / 加群）：给出进行中文案之外的视觉反馈，并挡掉重复点击 */
.mc-sidebar__result-item.is-busy {
  opacity: 0.55;
  pointer-events: none;
}

.mc-sidebar__result-name {
  font-weight: 500;
}

/* 聊天记录搜索结果：两行（会话名 + 发送者 / 内容） */
.mc-sidebar__msg-hit {
  display: flex;
  flex-direction: column;
  gap: 2px;
  width: 100%;
  padding: 8px 10px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: transparent;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background-color var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-sidebar__msg-hit:hover {
  background: var(--td-bg-color-secondarycontainer);
}

.mc-sidebar__msg-hit-top {
  display: flex;
  align-items: center;
  gap: 8px;
}

.mc-sidebar__msg-hit-conv {
  flex: 1;
  min-width: 0;
  font-size: var(--mc-fs-body);
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-sidebar__msg-hit-meta {
  flex-shrink: 0;
  font-size: 11px;
}

.mc-sidebar__msg-hit-text {
  font-size: 12px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-sidebar__friend-name {
  display: block;
  font-size: var(--mc-fs-emphasis);
  font-weight: 500;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.mc-friend-item {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border-radius: var(--mc-radius-md);
  transition: background-color var(--mc-dur-fast) var(--mc-ease-out);
}

.mc-friend-item:hover {
  background: var(--td-bg-color-secondarycontainer);
}

.mc-friend-item__actions {
  margin-left: auto;
  display: flex;
  gap: 2px;
}
</style>
