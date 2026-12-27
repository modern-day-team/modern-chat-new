/**
 * 密文信封的**判定层**（内核必需，不含任何密码学原语）。
 *
 * 内核渲染必须知道"这条消息是不是密文"：密文不进插件渲染管线、会话列表显示
 * 「[加密消息]」、客户端接入规则按前缀决定是否上报 protected-urls。这些判断只
 * 依赖字符串前缀，与加解密实现无关，因此留在内核；真正的 AES-GCM 原语在
 * 可选层 `@/optional/e2ee/message`，由动态 import 按需加载。
 */

export const ENC_PREFIX = 'enc1.'
export const ENC2_PREFIX = 'enc2.'

export function isEncrypted(content: unknown): content is string {
  return (
    typeof content === 'string' &&
    (content.startsWith(ENC_PREFIX) || content.startsWith(ENC2_PREFIX))
  )
}