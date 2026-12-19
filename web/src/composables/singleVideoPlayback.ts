let installed = false

/**
 * 同一时刻只允许一个 <video> 播放：任一视频开始播放时暂停其它所有视频。
 * play 事件不冒泡，用捕获阶段监听才能收到。
 */
export function installSingleVideoPlayback() {
  if (installed || typeof document === 'undefined') return
  installed = true
  document.addEventListener(
    'play',
    (event) => {
      const target = event.target
      if (!(target instanceof HTMLVideoElement)) return
      for (const video of document.querySelectorAll('video')) {
        if (video !== target && !video.paused) video.pause()
      }
    },
    true,
  )
}
