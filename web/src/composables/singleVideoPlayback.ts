let installed = false

/**
 * 通话浮窗里的视频（本地预览 / 远端画面）带 `data-call-video` 属性：
 * 它们不参与「同一时刻只播放一个视频」的互斥。
 */
function isCallVideo(video: HTMLVideoElement): boolean {
  return video.hasAttribute('data-call-video')
}

/**
 * 同一时刻只允许一个 <video> 播放：任一视频开始播放时暂停其它所有视频。
 * play 事件不冒泡，用捕获阶段监听才能收到。
 *
 * 通话视频（`data-call-video`）例外：
 * - 通话里同时有本地预览与远端画面两个 <video>，本地预览每次 play（包括每秒的播放自愈）
 *   若把远端画面暂停，对方画面就会卡在最后一帧、点一下才更新一帧；
 * - 通话视频开播也不去暂停其它视频（例如聊天里的视频消息），避免通话画面被反杀。
 */
export function installSingleVideoPlayback() {
  if (installed || typeof document === 'undefined') return
  installed = true
  document.addEventListener(
    'play',
    (event) => {
      const target = event.target
      if (!(target instanceof HTMLVideoElement)) return
      if (isCallVideo(target)) return
      for (const video of document.querySelectorAll('video')) {
        if (video === target || isCallVideo(video)) continue
        if (!video.paused) video.pause()
      }
    },
    true,
  )
}
