import { ref } from 'vue'

export interface VideoPreviewRequest {
  src: string
  sourceUrl: string
  autoLoadBytes?: number
}

const request = ref<VideoPreviewRequest | null>(null)

/** 视频弹层播放的全局状态：聊天里点缩略图打开，根部 VideoLightbox 渲染。 */
export function useVideoPreview() {
  return {
    request,
    openVideoPreview(next: VideoPreviewRequest) {
      request.value = next
    },
    closeVideoPreview() {
      request.value = null
    },
  }
}
