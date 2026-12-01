<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from '@/components/ui/feedback'
import { EditIcon } from 'tdesign-icons-vue-next'

import AvatarBadge from '@/components/common/AvatarBadge.vue'
import { useAppI18n } from '@/composables/useAppI18n'
import { AVATAR_FALLBACK_COLOR } from '@/config/avatar'
import { useAuthStore } from '@/stores/auth'

const emit = defineEmits<{ logout: [] }>()

const router = useRouter()
const auth = useAuthStore()
const { t, te } = useAppI18n()

const fileInput = ref<HTMLInputElement | null>(null)
const uploading = ref(false)

function pickFile() {
  if (uploading.value) return
  fileInput.value?.click()
}

/** 居中裁切成正方形并压到指定边长，输出 webp */
async function toSquareDataURL(bitmap: ImageBitmap, size: number, quality: number): Promise<string> {
  const canvas = document.createElement('canvas')
  canvas.width = size
  canvas.height = size
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('canvas unavailable')
  const edge = Math.min(bitmap.width, bitmap.height)
  ctx.drawImage(
    bitmap,
    (bitmap.width - edge) / 2,
    (bitmap.height - edge) / 2,
    edge,
    edge,
    0,
    0,
    size,
    size,
  )
  // 浏览器不支持 webp 时会回退 png，二者服务端都接受
  return canvas.toDataURL('image/webp', quality)
}

async function onFileChange(ev: Event) {
  const input = ev.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  if (!/^image\/(png|jpeg|webp)$/.test(file.type)) {
    void MessagePlugin.warning(t('profile.avatarInvalid'))
    return
  }
  uploading.value = true
  try {
    // 同一个 bitmap 裁两次：256px 详情图 + 64px 列表缩略图。
    // 列表接口只读缩略图，200 人群不再传 200 份 256KB 的 base64。
    const bitmap = await createImageBitmap(file)
    try {
      const avatar = await toSquareDataURL(bitmap, 256, 0.86)
      const avatarThumb = await toSquareDataURL(bitmap, 64, 0.7)
      await auth.updateMe({ avatar, avatarThumb })
    } finally {
      bitmap.close?.()
    }
    void MessagePlugin.success(t('profile.avatarUpdated'))
  } catch (e) {
    void MessagePlugin.error(te(e) || t('profile.avatarFailed'))
  } finally {
    uploading.value = false
  }
}

function goSettings() {
  void router.push('/settings')
}
</script>

<template>
  <div class="profile-card">
    <div class="profile-card__head">
      <!-- 头像：hover 相机遮罩，点击选图上传 -->
      <div class="profile-card__avatar" :aria-label="t('profile.changeAvatar')" @click="pickFile">
        <AvatarBadge
          :name="auth.user?.nickname ?? '?'"
          :src="auth.user?.avatar"
          :color="auth.user?.avatarColor ?? AVATAR_FALLBACK_COLOR"
          :size="72"
        />
        <span class="profile-card__cam">
          <svg viewBox="0 0 24 24" width="18" height="18" fill="none" aria-hidden="true">
            <path
              d="M3 8.6A2.6 2.6 0 0 1 5.6 6h1.1l.9-1.5A1.6 1.6 0 0 1 9 3.8h6a1.6 1.6 0 0 1 1.4.7l.9 1.5h1.1A2.6 2.6 0 0 1 21 8.6v8.8A2.6 2.6 0 0 1 18.4 20H5.6A2.6 2.6 0 0 1 3 17.4V8.6Z"
              stroke="currentColor"
              stroke-width="1.7"
              stroke-linejoin="round"
            />
            <circle cx="12" cy="13" r="3.5" stroke="currentColor" stroke-width="1.7" />
          </svg>
        </span>
      </div>

      <div class="profile-card__info">
        <div class="profile-card__name-row">
          <span class="profile-card__name">{{ auth.user?.nickname }}</span>
          <button type="button" class="profile-card__edit" :aria-label="t('settings.account')" @click="goSettings">
            <EditIcon />
          </button>
        </div>
        <span class="profile-card__username">@{{ auth.user?.username }}</span>
      </div>
    </div>

    <input
      ref="fileInput"
      class="profile-card__file"
      type="file"
      accept="image/png,image/jpeg,image/webp"
      @change="onFileChange"
    />

    <ul class="profile-card__menu">
      <li>
        <button type="button" @click="goSettings">{{ t('settings.title') }}</button>
      </li>
      <li v-if="auth.isAdmin">
        <button type="button" @click="router.push('/admin')">{{ t('admin.title') }}</button>
      </li>
      <li>
        <button type="button" class="is-danger" @click="emit('logout')">
          {{ t('settings.logout') }}
        </button>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.profile-card {
  width: 248px;
  padding: 18px 16px 10px;
}

.profile-card__head {
  display: flex;
  align-items: center;
  gap: 14px;
}

/* 头像：hover 显示相机遮罩，点击选图 */
.profile-card__avatar {
  position: relative;
  border-radius: 50%;
  cursor: pointer;
  line-height: 0;
}

.profile-card__cam {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: 50%;
  background: var(--mc-overlay);
  color: var(--td-text-color-anti);
  opacity: 0;
  transition: opacity var(--mc-dur-fast) var(--mc-ease-out);
}

.profile-card__avatar:hover .profile-card__cam,
.profile-card__avatar:focus-visible .profile-card__cam {
  opacity: 1;
}

.profile-card__avatar:focus-visible {
  outline: 2px solid var(--td-brand-color);
  outline-offset: 2px;
}

.profile-card__info {
  min-width: 0;
  flex: 1;
}

.profile-card__name-row {
  display: flex;
  align-items: center;
  gap: 4px;
}

.profile-card__name {
  font-size: 16px;
  font-weight: 600;
  letter-spacing: -0.01em;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.profile-card__edit {
  flex-shrink: 0;
  padding: 4px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: none;
  color: var(--mc-text-faint);
  cursor: pointer;
  line-height: 0;
  transition:
    background-color var(--mc-dur-fast) var(--mc-ease-out),
    color var(--mc-dur-fast) var(--mc-ease-out);
}

.profile-card__edit:hover {
  background: var(--td-bg-color-secondarycontainer);
  color: var(--td-brand-color);
}

.profile-card__username {
  display: block;
  margin-top: 3px;
  font-size: 12px;
  color: var(--mc-text-faint);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.profile-card__file {
  display: none;
}

.profile-card__menu {
  list-style: none;
  margin: 14px 0 0;
  padding: 10px 0 0;
  border-top: 1px solid var(--mc-hairline);
}

.profile-card__menu button {
  display: block;
  width: 100%;
  padding: 8px;
  border: none;
  border-radius: var(--mc-radius-sm);
  background: none;
  font: inherit;
  font-size: 13px;
  text-align: left;
  color: var(--td-text-color-primary);
  cursor: pointer;
  transition:
    background-color var(--mc-dur-fast) var(--mc-ease-out),
    color var(--mc-dur-fast) var(--mc-ease-out);
}

.profile-card__menu button:hover {
  background: var(--td-bg-color-secondarycontainer);
}

.profile-card__menu button.is-danger {
  color: var(--td-error-color, #d54941);
}

.profile-card__menu button.is-danger:hover {
  background: var(--td-error-color-1, rgba(213, 73, 65, 0.08));
}
</style>
