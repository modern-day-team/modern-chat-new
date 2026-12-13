/* {
  "name": "markdown-demo",
  "version": "1.0.0",
  "description": "示例插件：把 Markdown 原文作为 md 消息发送，由宿主安全渲染成富文本气泡",
  "permissions": ["conv:read", "message:send", "message:render", "ui:panel"],
  "allowedHosts": []
} */

/**
 * ModernChat 示例插件：Markdown 消息
 *
 * 安装方式：聊天页 → 侧栏「插件」→ 上传本文件 → 确认权限 → 启用。
 * 演示的能力：
 *   1. registerMessageRenderer  注册 md 消息类型，返回 markdown 节点由宿主渲染
 *   2. addSidePanel             侧栏输入 Markdown 并发送
 *   3. ui:action                面板输入/按钮动作回传
 *
 * 安全说明：插件只把原文放进 markdown 节点的 content，真正的解析与渲染在宿主侧
 * 完成（禁 v-html、链接仅 http(s)），插件无法注入 HTML 或脚本。
 */

var currentConvId = 0
var draft = '# 标题\n\n**粗体** 与 *斜体*，还有 `行内代码`。\n\n- 项目一\n- 项目二'

function __mcActivate(api) {
  // 记录当前会话，用于「发送」
  api.on('conv:open', function (p) {
    if (p && p.convId) currentConvId = p.convId
  })

  api.on('ui:action', function (p) {
    if (!p) return
    if (p.action === 'draft') {
      draft = typeof p.value === 'string' ? p.value : ''
      return
    }
    if (p.action === 'send') {
      if (!currentConvId) return
      // 传字符串原文：主站原样写入 content，msgType 为 md；渲染时 JSON.parse 失败即按原字符串处理
      api.send(currentConvId, draft, 'md').catch(function () {
        /* 发送失败静默；也可在此加面板提示 */
      })
    }
  })

  // 自定义消息类型渲染：把原文包成 markdown 节点，宿主负责安全解析
  api.registerMessageRenderer('md', function (payload) {
    var content = typeof payload === 'string' ? payload : ''
    return {
      title: '',
      body: [{ component: 'markdown', props: { content: content } }],
    }
  })

  renderPanel(api)
}

function renderPanel(api) {
  api.addSidePanel({
    title: 'Markdown（示例插件）',
    body: [
      { component: 'text', props: { content: '输入 Markdown，发送到当前会话后以富文本气泡显示。' } },
      {
        component: 'textarea',
        props: { value: draft, rows: 5, maxlength: 8000, placeholder: '支持 # 标题、**粗体**、`代码`、- 列表…' },
        action: 'draft',
      },
      { component: 'button', props: { text: '发送到当前会话' }, action: 'send' },
    ],
  }).catch(function () {
    /* 面板提交失败：忽略 */
  })
}
