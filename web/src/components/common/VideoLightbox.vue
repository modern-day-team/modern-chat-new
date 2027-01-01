<script setup lang="ts">
import { defineAsyncComponent, onBeforeUnmount, onMounted } from 'vue'

import { useAppI18n } from '@/composables/useAppI18n'
import { useVideoPreview } from '@/composables/videoPreview'

// 视频播放器只在真正点开预览时按需加载，避免随 App.vue 静态进入首屏预加载。
const VideoPlayer = defineAsyncComponent(() => import('../chat/VideoPlayer.vue'))

const { t } = useAppI18n()
const { request, closeVideoPreview } = useVideoPreview()

function onKeydown(event: KeyboardEvent) {
  if (event.key === 'Escape' && request.value) closeVideoPreview()
}

onMounted(() => window.addEventListener('keydown', onKeydown))
onBeforeUnmount(() => window.removeEventListener('keydown', onKeydown))
</script>

<template>
  <Teleport to="body">
    <div
      v-if="request"
      class="mc-vlb"
      role="dialog"
      aria-modal="true"
      :aria-label="t('message.videoPlay')"
      @click.self="closeVideoPreview()"
    >
      <div class="mc-vlb__panel">
        <VideoPlayer
          :src="request.src"
          :source-url="request.sourceUrl"
          :auto-load-bytes="request.autoLoadBytes"
          start-activated
        />
        <button type="button" class="mc-vlb__close" :aria-label="t('common.close')" @click="closeVideoPreview()">
          <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path d="M6 6l12 12M18 6L6 18" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" />
          </svg>
        </button>
      </div>
    </div>
  </Teleport>
</template>

<style scoped>
.mc-vlb {
  position: fixed;
  inset: 0;
  z-index: 3000;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: 24px;
  background: var(--mc-overlay-deep);
  outline: none;
}

.mc-vlb__panel {
  position: relative;
  width: min(1040px, 92vw, calc(86vh * 16 / 9));
  aspect-ratio: 16 / 9;
  border-radius: var(--mc-radius-lg);
  overflow: hidden;
  box-shadow: var(--mc-elev-3);
  background: var(--mc-video-stage);
}

.mc-vlb__close {
  position: absolute;
  top: 10px;
  right: 10px;
  z-index: 3;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border: 0;
  border-radius: 50%;
  background: var(--mc-video-backdrop);
  color: var(--mc-video-fg);
  cursor: pointer;
  transition: background 0.16s ease;
}

.mc-vlb__close:hover {
  background: var(--mc-video-backdrop-strong);
}

.mc-vlb__close:focus-visible {
  outline: 2px solid var(--mc-video-fg);
  outline-offset: 2px;
}
</style>
