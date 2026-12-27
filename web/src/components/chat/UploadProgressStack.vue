<template>
  <TransitionGroup v-if="uploadTasks.length" name="upload-card" tag="div" class="upload-stack">
    <div v-for="task in uploadTasks" :key="task.id" class="upload-card" :class="`is-${task.status}`">
      <div class="upload-card__head">
        <span class="upload-card__name" :title="task.name">{{ task.name }}</span>
        <span class="upload-card__percent">
          <template v-if="task.status === 'uploading'">{{ task.percent }}%</template>
          <template v-else-if="task.status === 'done'">已完成</template>
          <template v-else-if="task.status === 'cancelled'">已取消</template>
          <template v-else>失败</template>
        </span>
      </div>

      <div class="upload-card__track">
        <div
          class="upload-card__bar"
          :style="{ width: `${task.status === 'error' ? 100 : task.percent}%` }"
        />
      </div>

      <div class="upload-card__foot">
        <span class="upload-card__meta">{{ formatSize(task.loaded) }} / {{ formatSize(task.size) }}</span>
        <div class="upload-card__actions">
          <button
            v-if="task.status === 'uploading'"
            type="button"
            class="upload-card__action"
            @click="cancelUpload(task.id)"
          >
            取消
          </button>
          <button
            v-if="task.status === 'error'"
            type="button"
            class="upload-card__action"
            @click="retryUpload(task.id)"
          >
            重试
          </button>
          <button
            v-if="task.status !== 'uploading'"
            type="button"
            class="upload-card__action is-muted"
            @click="dismissUpload(task.id)"
          >
            移除
          </button>
        </div>
      </div>

      <p v-if="task.error" class="upload-card__error">{{ task.error }}</p>
    </div>
  </TransitionGroup>
</template>

<script setup lang="ts">
import { cancelUpload, dismissUpload, retryUpload, uploadTasks } from '@/core/network/upload'

function formatSize(bytes: number): string {
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB']
  const index = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)))
  return `${(bytes / 1024 ** index).toFixed(index === 0 ? 0 : 1)} ${units[index]}`
}
</script>

<style scoped>
.upload-stack {
  position: fixed;
  /* 固定定位不跟 body 安全区：横屏时避开右侧刘海，底部避开手势条 */
  right: calc(18px + var(--mc-safe-right));
  bottom: calc(96px + var(--mc-safe-bottom));
  z-index: 60;
  display: flex;
  flex-direction: column;
  gap: 8px;
  /* 窄屏上 260px 固定宽会贴上左边缘，改为跟视口收缩 */
  width: min(260px, calc(100vw - 36px));
  pointer-events: none;
}

.upload-card {
  pointer-events: auto;
  padding: 10px 12px;
  border-radius: 12px;
  /* 深浅主题都跟随设计令牌容器色；fallback 只在令牌缺失时兜底，避免出现固定深色小窗。 */
  background: var(--td-bg-color-container, #fff);
  border: 1px solid var(--td-border-level-1-color, rgba(0, 0, 0, 0.08));
  box-shadow: var(--mc-shadow-2);
  color: var(--td-text-color-primary, #1f2329);
  font-size: 12px;
}

:global(html[theme-mode='dark']) .upload-card {
  background: var(--td-bg-color-container, #1f2126);
  border-color: var(--td-border-level-1-color, rgba(255, 255, 255, 0.12));
  color: var(--td-text-color-primary, #e8e9ed);
}

.upload-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.upload-card__name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.upload-card__percent {
  flex-shrink: 0;
  font-variant-numeric: tabular-nums;
  color: var(--td-text-color-secondary);
}

.upload-card__track {
  margin: 8px 0 6px;
  height: 4px;
  border-radius: 999px;
  background: var(--td-bg-color-component);
  overflow: hidden;
}

.upload-card__bar {
  height: 100%;
  border-radius: 999px;
  background: var(--td-brand-color);
  transition: width 0.18s ease-out;
}

.upload-card__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.upload-card__meta {
  color: var(--td-text-color-secondary);
  font-variant-numeric: tabular-nums;
}

.upload-card__actions {
  display: flex;
  gap: 6px;
}

.upload-card__action {
  padding: 2px 8px;
  border: 1px solid var(--td-border-level-1-color);
  border-radius: 999px;
  background: transparent;
  color: inherit;
  cursor: pointer;
  font-size: 11px;
}

.upload-card__action.is-muted {
  color: var(--td-text-color-secondary);
}

.upload-card.is-done .upload-card__bar {
  background: var(--td-success-color);
}

.upload-card.is-error .upload-card__bar {
  background: var(--td-error-color);
}

.upload-card.is-cancelled .upload-card__bar {
  background: var(--td-text-color-disabled);
}

.upload-card__error {
  margin: 6px 0 0;
  color: var(--td-error-color);
  line-height: 1.35;
}

.upload-card-enter-active,
.upload-card-leave-active {
  transition: opacity 0.18s ease, transform 0.18s ease;
}

.upload-card-enter-from,
.upload-card-leave-to {
  opacity: 0;
  transform: translateY(6px);
}
</style>