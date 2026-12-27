/**
 * 端侧 Agent（P4 第一批）：
 * - 优先使用浏览器内置 AI（Chrome Prompt API / window.ai），模型与推理都在本地；
 * - 不可用时退回确定性的本地回显，仍不发任何网络请求；
 * - 调用方负责在 E2EE 会话内本地解密上下文、加密回复，服务端只见密文。
 */
export interface OnDeviceAgentResult {
  text: string
  model: string
}

interface LanguageModelSession {
  prompt: (text: string) => Promise<string>
  destroy?: () => void
}

interface LanguageModelAPI {
  create?: (options?: { systemPrompt?: string; temperature?: number }) => Promise<LanguageModelSession>
}

function languageModelAPI(): LanguageModelAPI | null {
  if (typeof window === 'undefined') return null
  // SAFETY: Chrome 内置 AI 的实验接口挂在 window.ai.languageModel（旧版）或
  // window.LanguageModel（新版），两个都是标准 DOM 类型里没有的运行时扩展，
  // 因此按可选属性断言；下面每个使用点都做了 typeof 守卫。
  const w = window as unknown as {
    ai?: { languageModel?: LanguageModelAPI }
    LanguageModel?: LanguageModelAPI
  }
  return w.ai?.languageModel ?? w.LanguageModel ?? null
}

export function onDeviceAgentAvailable(): boolean {
  const api = languageModelAPI()
  return !!api && typeof api.create === 'function'
}

export async function runOnDeviceAgent(
  prompt: string,
  context: string[],
): Promise<OnDeviceAgentResult> {
  const api = languageModelAPI()
  if (api?.create) {
    let session: LanguageModelSession | null = null
    try {
      session = await api.create({
        systemPrompt:
          '你是运行在用户浏览器内的端侧助手。请使用与用户相同的语言，简洁回答；不要声称执行了未执行的操作。',
        temperature: 0.7,
      })
      const ctx = context.slice(-8).join('\n')
      const answer = await session.prompt(`${ctx}\n用户：${prompt}\n助手：`)
      return { text: String(answer).trim(), model: 'browser-ai' }
    } catch {
      // 浏览器 AI 不可用/被禁用：退回本地回显
    } finally {
      session?.destroy?.()
    }
  }
  const text = [...prompt].slice(0, 200).join('')
  return { text: `（端侧演示）我收到了：${text}`, model: 'local-echo' }
}
