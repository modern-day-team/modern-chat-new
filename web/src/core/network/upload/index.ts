/**
 * 上传层统一出口。
 *
 * 模块切分（原先 646 行单文件拆开，各管一件事）：
 * - task.ts    上传卡片与并发闸门（取消 / 重试 / 移除）
 * - xhr.ts     带进度的 XHR 传输（唯一碰 XMLHttpRequest 的地方）
 * - retry.ts   只重试网络层失败的退避重试
 * - presign.ts 对象存储直传（签发 → 直传 → 确认）
 * - env.ts     响应体解包与错误文案
 * - deps.ts    应用能力注入点（站点开关 / 文案 / 上传缓存），由 main.ts 装配
 * - tracked.ts 主流程编排：建卡片 → 直传或 multipart → 进度 → 返回接口体（含 uploadForm 入口）
 *
 * 业务代码统一从这里 import（`@/core/network/upload`），不要逐个子模块引用。
 */
export * from './deps'
export * from './task'
export * from './xhr'
export * from './retry'
export * from './presign'
export * from './env'
export * from './tracked'
