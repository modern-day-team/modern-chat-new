/** 视频首帧缩略图缓存：src -> objectURL，跨消息共享；限制条数防止内存膨胀。 */
export const MAX_POSTER_CACHE = 60
export const posterCache = new Map<string, string>()
