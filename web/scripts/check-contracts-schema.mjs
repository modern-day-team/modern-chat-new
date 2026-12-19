#!/usr/bin/env node
/**
 * 跨端契约 schema 校验：用 JSON Schema 逐帧检查 contracts/ws-frames.json。
 *
 * 与 scripts/check-contracts.mjs 的分工：
 *   - check-contracts.mjs 只做「指纹 + 版本 + 帧名对齐」的廉价校验，跑在 repo job（无 npm 依赖）；
 *   - 本脚本做结构级校验（字段类型、必填、枚举、多余字段），依赖 ajv，跑在 web job（那里有 npm ci）。
 *
 * 为什么要「逐帧」而不是直接校验整个文件：
 * schema 用 oneOf + type 常量做判别，一条坏帧会让 ajv 把其它 17 个分支的失败原因全部吐出来
 * （几百行噪音，真正的错误被埋掉）。这里先按 type 找到对应 $defs 再单独校验，
 * 报错就能精确到「哪个帧、哪个字段、为什么」。
 *
 * 设计取舍：所有帧定义 additionalProperties=false。契约样本里出现「文档没写的字段」
 * 通常是漏同步，让它当场失败比等到某一端解析出 undefined 更好。
 *
 * 用法：
 *   node scripts/check-contracts-schema.mjs
 */
import { readFileSync } from 'node:fs'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import Ajv2020 from 'ajv/dist/2020.js'
import addFormats from 'ajv-formats'

const here = dirname(fileURLToPath(import.meta.url))
const root = resolve(here, '..', '..')
const schemaPath = join(root, 'contracts', 'ws-frames.schema.json')
const samplesPath = join(root, 'contracts', 'ws-frames.json')

const schema = JSON.parse(readFileSync(schemaPath, 'utf8'))
const samples = JSON.parse(readFileSync(samplesPath, 'utf8'))

const ajv = new Ajv2020({ allErrors: true, strict: true })
addFormats(ajv)
// 整份 schema 只注册一次，随后用指针取单个定义——重复 compile 同一个 $id 会报冲突。
ajv.addSchema(schema)
const skeletonValidator = (() => {
  const a = new Ajv2020({ allErrors: true, strict: true })
  addFormats(a)
  return a
})()

// 按方向建立 type → $defs 键名映射。
// read / typing / recall / reaction 这四个 type 在两个方向形状不同（客户端不带 userId，
// 服务端带），共用一张表会互相覆盖 —— 这正是接入 schema 后立刻暴露出来的第一个真问题。
const defByType = { clientToServer: new Map(), serverToClient: new Map() }
for (const [defName, def] of Object.entries(schema.$defs ?? {})) {
  if (!def || typeof def !== 'object' || !def.properties) continue
  const group = defName.startsWith('C_') ? 'clientToServer' : defName.startsWith('S_') ? 'serverToClient' : null
  if (!group) continue
  const t = def.properties.type
  const values = t?.const !== undefined ? [t.const] : (t?.enum ?? [])
  for (const v of values) defByType[group].set(v, defName)
}

// 1) 文档骨架（meta / 两个分组存在且是对象）。帧内容交给逐帧校验，避免 oneOf 噪音。
const skeleton = {
  $schema: schema.$schema,
  $id: schema.$id,
  type: 'object',
  required: schema.required,
  additionalProperties: false,
  properties: {
    meta: schema.properties.meta,
    clientToServer: { type: 'object', minProperties: 1 },
    serverToClient: { type: 'object', minProperties: 1 },
  },
}

const errors = []

function report(where, path, message, params) {
  const suffix = params && Object.keys(params).length ? ` ${JSON.stringify(params)}` : ''
  errors.push(`${where} ${path || '/'} ${message}${suffix}`)
}

let checkSkeleton
try {
  checkSkeleton = skeletonValidator.compile(skeleton)
} catch (err) {
  console.error(`schema 骨架无法编译：${err.message}`)
  process.exit(1)
}
if (!checkSkeleton(samples)) {
  for (const e of checkSkeleton.errors ?? []) {
    report('(文档)', e.instancePath, e.message, e.params)
  }
}

// 2) 逐帧校验。
const usedTypes = new Set()
for (const group of ['clientToServer', 'serverToClient']) {
  for (const [name, frame] of Object.entries(samples[group] ?? {})) {
    const where = `${group}/${name}`
    if (!frame || typeof frame !== 'object' || Array.isArray(frame)) {
      report(where, '', '帧必须是对象')
      continue
    }
    if (typeof frame.type !== 'string') {
      report(where, '/type', '缺少字符串 type')
      continue
    }
    usedTypes.add(frame.type)
    const defName = defByType[group]?.get(frame.type)
    if (!defName) {
      report(where, '/type', `schema 未定义该帧类型：${frame.type}`)
      continue
    }
    let validate
    try {
      validate = ajv.getSchema(`${schema.$id}#/$defs/${defName}`)
      if (!validate) throw new Error('未注册')
    } catch (err) {
      report(where, '', `定义 ${defName} 无法取用：${err.message}`)
      continue
    }
    if (!validate(frame)) {
      for (const e of validate.errors ?? []) {
        report(where, e.instancePath, e.message, e.params)
      }
    }
  }
}

if (errors.length > 0) {
  console.error(`${samplesPath} 不符合 schema（${errors.length} 处）：`)
  for (const line of errors) console.error(`  ${line}`)
  process.exit(1)
}

// 覆盖率自检：schema 定义了但样本没有的帧只提示、不失败——
// 样本是「有代表性的最小集合」，不要求穷举；真正的漂移由 additionalProperties 抓。
const allTypes = new Set([...defByType.clientToServer.keys(), ...defByType.serverToClient.keys()])
const missing = [...allTypes].filter((t) => !usedTypes.has(t)).sort()
if (missing.length > 0) {
  console.log(`提示：schema 已定义但样本未覆盖的帧（不视为失败）：${missing.join(', ')}`)
}

console.log(
  `契约 schema 校验通过：${usedTypes.size} 个帧样本，schema 定义 ${defByType.clientToServer.size} 个客户端帧 + ${defByType.serverToClient.size} 个服务端帧`,
)
