// 接口层统一出口：业务代码只从 '@/core/network/endpoints' 导入。
// 类型集中在 ./types，按域拆分的 api 对象各自成文件，避免单文件上千行难定位。
export * from './types'
export * from './auth'
export * from './user'
export * from './chat'
export * from './agent'
export * from './plugin'
export * from './admin'
export * from './site'

// 供业务模块复用的登录/两步验证类型（与 proto.ts 同源）
export type { LoginResult, TwofaStatus, TwofaEnableResult } from '@/types/proto'
