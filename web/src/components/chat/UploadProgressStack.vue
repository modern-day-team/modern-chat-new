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
import { cancelUpload, dismissUpload, retryUpload, uploadTasks } from '@/api/uploadWithProgress'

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
  right: 18px;
  bottom: 96px;
  z-index: 60;
  display: flex;
  flex-direction: column;
  gap: 8px;
  width: 260px;
  pointer-events: none;
}

.upload-card {
  pointer-events: auto;
  padding: 10px 12px;
  border-radius: 12px;
  background: var(--panel-strong, #1f2126);
  border: 1px solid var(--border-subtle, rgba(255, 255, 255, 0.12));
  box-shadow: 0 10px 24px rgba(0, 0, 0, 0.28);
  color: var(--text-primary, #e8e9ed);
  font-size: 12px;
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
  color: var(--text-secondary, #9aa0aa);
}

.upload-card__track {
  margin: 8px 0 6px;
  height: 4px;
  border-radius: 999px;
  background: rgba(255, 255, 255, 0.1);
  overflow: hidden;
}

.upload-card__bar {
  height: 100%;
  border-radius: 999px;
  background: var(--accent, #4f8cff);
  transition: width 0.18s ease-out;
}

.upload-card__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.upload-card__meta {
  color: var(--text-secondary, #9aa0aa);
  font-variant-numeric: tabular-nums;
}

.upload-card__actions {
  display: flex;
  gap: 6px;
}

.upload-card__action {
  padding: 2px 8px;
  border: 1px solid var(--border-subtle, rgba(255, 255, 255, 0.16));
  border-radius: 999px;
  background: transparent;
  color: inherit;
  cursor: pointer;
  font-size: 11px;
}

.upload-card__action.is-muted {
  color: var(--text-secondary, #9aa0aa);
}

.upload-card.is-done .upload-card__bar {
  background: #47c07a;
}

.upload-card.is-error .upload-card__bar {
  background: #e5484d;
}

.upload-card.is-cancelled .upload-card__bar {
  background: #7d828c;
}

.upload-card__error {
  margin: 6px 0 0;
  color: #e5484d;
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