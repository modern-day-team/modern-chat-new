<script setup lang="ts">
import UiInput from '@/components/ui/UiInput.vue'
import UiInputNumber from '@/components/ui/UiInputNumber.vue'
import UiSelect from '@/components/ui/UiSelect.vue'
import UiSwitch from '@/components/ui/UiSwitch.vue'
import UiTag from '@/components/ui/UiTag.vue'
import UiButton from '@/components/ui/UiButton.vue'
import { computed, onBeforeUnmount, ref } from 'vue'
import { DialogPlugin, MessagePlugin } from '@/components/ui/feedback'
import { adminApi } from '@/api'
import { useAppI18n } from '@/composables/useAppI18n'
import type { AdminSettingsPayload, MailTemplateItem, StorageStats, BackupFile } from '@/api'

const { t, te } = useAppI18n()

// ---- 加载状态 ----
const settingsLoaded = ref(false)
const settingsLoading = ref(false)
const settingsLoadFailed = ref(false)

// ---- 保存 / 测试 ----
const savingSettings = ref(false)
const testingSMTP = ref(false)
const testEmail = ref('')

/** 服务器实际生效状态（与表单值不是一回事：Redis 改了要重启才生效） */
const settingsMeta = ref({ smtpEnabled: false, redisEnabled: false, storageApplied: false })
/** 密钥字段是否已设置 */
const secretMeta = ref({ smtpPass: false, smtpApiKey: false, sesSecretKey: false, redisPass: false, storageKey: false })

const storageProviders = ref<{ id: string; label: string; defaultRegion: string; endpointTemplate: string }[]>([])
const testingStorage = ref(false)

const settingsForm = ref<AdminSettingsPayload>({
  smtp: {
    provider: 'smtp', apiUrl: '', apiKey: '',
    sesSecretId: '', sesSecretKey: '', sesRegion: 'ap-hongkong', sesTemplateId: '', sesResetTemplateId: '', sesLoginTemplateId: '', sesNoticeTemplateId: '', sesAnnounceTemplateId: '',
    host: '', port: '465', user: '', from: '', pass: '',
    noticeDedupMinutes: 5, dailyLimit: 50, intervalSeconds: 60,
  },
  redis: { addr: '', db: '0', pass: '' },
  storage: { provider: 'custom', endpoint: '', region: '', bucket: '', accessKey: '', secretKey: '', publicBase: '' },
  site: { name: 'ModernChat', allowRegister: true, maintenanceMode: false, maintenanceMessage: '', requireInviteCode: false, requireEmailVerify: true, callEnabled: true, callForceRelay: false, callStunServers: '', callQuotaMinutes: 300, callVideoQuotaMinutes: 60, callVoiceGwUrl: '', callVoiceGwSecret: '', hasCallVoiceGwSecret: false, callTurnUrl: '', callTurnUser: '', callTurnPass: '', hasCallTurnPass: false, callSfuUrl: '', e2eeEnabled: true, mediaDomains: '' },
  chat: { maxMessageLength: 1000, recallMinutes: 2, maxGroupMembers: 200, blockedWords: '' },
  upload: { maxImageMB: 8, maxAudioMB: 5, maxFileMB: 20, maxVideoMB: 30, maxStorageMB: 0 },
  security: { loginMaxAttempts: 5, loginLockMinutes: 15 },
  uploadRelayFallback: false,
})

const nginxBodyHint = computed(() => {
  const max = Math.max(
    settingsForm.value.upload.maxImageMB,
    settingsForm.value.upload.maxAudioMB,
    settingsForm.value.upload.maxFileMB,
    settingsForm.value.upload.maxVideoMB,
  )
  return max + 2
})

// ---- 运维 ----
const storageStats = ref<StorageStats | null>(null)
const backupDir = ref('')
const backups = ref<BackupFile[]>([])
const storageBusy = ref(false)
const backupBusy = ref(false)

// ---- 邮件模板 ----
const mailTemplates = ref<MailTemplateItem[]>([])
const mailTemplatesLoading = ref(false)
const mailTemplateSyncing = ref(false)
const mailTemplateSyncingKind = ref('')
const mailTemplateStatus = ref('')

// ---- 方法 ----

async function fetchSettings() {
  settingsLoading.value = true
  try {
    const s = await adminApi.settings()
    settingsForm.value = {
      smtp: {
        provider: s.smtp.provider || 'smtp', apiUrl: s.smtp.apiUrl, apiKey: '',
        sesSecretId: s.smtp.sesSecretId || '', sesSecretKey: '',
        sesRegion: s.smtp.sesRegion || 'ap-hongkong',
        sesTemplateId: s.smtp.sesTemplateId || '', sesResetTemplateId: s.smtp.sesResetTemplateId || '',
        sesLoginTemplateId: s.smtp.sesLoginTemplateId || '', sesNoticeTemplateId: s.smtp.sesNoticeTemplateId || '',
        sesAnnounceTemplateId: s.smtp.sesAnnounceTemplateId || '',
        host: s.smtp.host, port: s.smtp.port || '465', user: s.smtp.user, from: s.smtp.from, pass: '',
        noticeDedupMinutes: s.smtp.noticeDedupMinutes ?? 5, dailyLimit: s.smtp.dailyLimit ?? 50, intervalSeconds: s.smtp.intervalSeconds ?? 60,
      },
      redis: { addr: s.redis.addr, db: s.redis.db || '0', pass: '' },
      storage: {
        provider: s.storage.provider || 'custom', endpoint: s.storage.endpoint, region: s.storage.region,
        bucket: s.storage.bucket, accessKey: s.storage.accessKey, secretKey: '', publicBase: s.storage.publicBase,
      },
      site: { ...s.site, mediaDomains: normalizeMediaDomainsText(s.site.mediaDomains) },
      chat: { ...s.chat }, upload: { ...s.upload }, security: { ...s.security },
      uploadRelayFallback: s.uploadRelayFallback ?? false,
    }
    void loadStorageStats()
    void loadBackups()
    void loadStorageProviders()
    settingsMeta.value = { smtpEnabled: s.smtpEnabled, redisEnabled: s.redisEnabled, storageApplied: s.storageApplied }
    secretMeta.value = {
      smtpPass: s.smtp.hasPass, smtpApiKey: s.smtp.hasApiKey, sesSecretKey: s.smtp.hasSesSecretKey,
      redisPass: s.redis.hasPass, storageKey: s.storage.hasSecretKey,
    }
    settingsLoaded.value = true
    settingsLoadFailed.value = false
  } catch (e) {
    settingsLoaded.value = false
    settingsLoadFailed.value = true
    void MessagePlugin.error(te(e))
  } finally {
    settingsLoading.value = false
  }
}

async function saveSettings() {
  if (!settingsLoaded.value) {
    void MessagePlugin.warning(t('admin.settingsNotLoaded'))
    return
  }
  savingSettings.value = true
  try {
    const r = await adminApi.saveSettings(settingsForm.value)
    void MessagePlugin.success(
      r.redisNeedsRestart || r.storageNeedsRestart
        ? t('admin.settingsSavedNeedRestart')
        : t('admin.settingsSaved'),
    )
    settingsForm.value.smtp.pass = ''
    settingsForm.value.smtp.apiKey = ''
    settingsForm.value.smtp.sesSecretKey = ''
    settingsForm.value.redis.pass = ''
    settingsForm.value.storage.secretKey = ''
    settingsForm.value.site.callVoiceGwSecret = ''
    settingsForm.value.site.callTurnPass = ''
    await fetchSettings()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    savingSettings.value = false
  }
}

async function sendTestMail() {
  const to = testEmail.value.trim()
  if (!to) return
  testingSMTP.value = true
  try {
    await adminApi.testSMTP(to)
    void MessagePlugin.success(t('admin.testMailOk'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    testingSMTP.value = false
  }
}

async function loadStorageProviders() {
  if (storageProviders.value.length) return
  try {
    const r = await adminApi.storageProviders()
    storageProviders.value = r.providers.map((p) => ({
      id: p.id,
      label: p.label,
      defaultRegion: p.defaultRegion,
      endpointTemplate: p.endpointTemplate,
    }))
  } catch {
    // 服务商预设拉取失败时保留「自定义」，不影响手动填 endpoint。
  }
}

function onStorageProviderChange(id: string) {
  const p = storageProviders.value.find((x) => x.id === id)
  if (!p) return
  if (!settingsForm.value.storage.region) settingsForm.value.storage.region = p.defaultRegion
  if (!settingsForm.value.storage.endpoint && p.endpointTemplate) {
    settingsForm.value.storage.endpoint = p.endpointTemplate.replace('{region}', settingsForm.value.storage.region)
  }
}

async function testStorageConnection() {
  testingStorage.value = true
  try {
    await adminApi.testStorage()
    void MessagePlugin.success(t('admin.testStorageOk'))
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    testingStorage.value = false
  }
}

async function fetchMailTemplates() {
  mailTemplatesLoading.value = true
  try {
    mailTemplates.value = (await adminApi.mailTemplates()).items
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    mailTemplatesLoading.value = false
  }
}

async function syncMailTemplates(kinds: string[]) {
  if (mailTemplateSyncing.value || kinds.length === 0) return
  mailTemplateSyncing.value = true
  mailTemplateSyncingKind.value = kinds.length === 1 ? (kinds[0] ?? '') : ''
  const failed: string[] = []
  mailTemplateStatus.value = t('admin.mailTemplateSyncing', { done: 0, total: kinds.length })
  try {
    for (const [i, kind] of kinds.entries()) {
      mailTemplateStatus.value = t('admin.mailTemplateSyncing', { done: i, total: kinds.length })
      try {
        const res = await adminApi.syncMailTemplates(kind)
        if (res.items.some((it) => it.status === 'failed')) failed.push(kind)
      } catch { failed.push(kind) }
    }
    mailTemplateStatus.value = failed.length
      ? t('admin.mailTemplateSyncFailed', { total: kinds.length, failed: failed.length })
      : t('admin.mailTemplateSyncDone', { total: kinds.length })
    await fetchMailTemplates()
  } finally {
    mailTemplateSyncing.value = false
    mailTemplateSyncingKind.value = ''
  }
}

const syncAllMailTemplates = () => syncMailTemplates(mailTemplates.value.map((it) => it.kind))
const syncOneMailTemplate = (kind: string) => syncMailTemplates([kind])

/**
 * 媒体域名白名单在「读取」时可能是换行分隔字符串（老/新后端都是字符串），
 * 也可能是字符串数组（旧版前端或公开接口 /api/site 的形态）：统一转成文本框用的文本。
 */
function normalizeMediaDomainsText(v: unknown): string {
  if (typeof v === 'string') return v
  if (Array.isArray(v)) return v.filter((x) => typeof x === 'string').join('\n')
  return ''
}

function fmtBytes(n: number): string {
  if (!n) return '0 B'
  if (n < 1024) return `${n} B`
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`
}

async function loadStorageStats() {
  try { storageStats.value = await adminApi.storageStats() } catch { /* 忽略 */ }
}

async function loadBackups() {
  try {
    const r = await adminApi.backups()
    backupDir.value = r.dir
    backups.value = r.backups ?? []
  } catch { /* 忽略 */ }
}

async function gcStorage(dryRun: boolean) {
  if (!dryRun) {
    const confirmed = await new Promise<boolean>((resolve) => {
      const dlg = DialogPlugin.confirm({
      header: t('admin.gcRun'), body: t('admin.gcConfirm'), theme: 'warning',
      onConfirm: () => { dlg.destroy(); resolve(true) },
      onClose: () => { dlg.destroy(); resolve(false) },
    })
    })
    if (!confirmed) return
  }
  storageBusy.value = true
  try {
    const r = await adminApi.gcStorage(dryRun)
    void MessagePlugin.success(
      dryRun ? t('admin.gcDryRunOk', { n: r.deleted }) : t('admin.gcOk', { n: r.deleted, size: fmtBytes(r.freedBytes) }),
    )
    await loadStorageStats()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    storageBusy.value = false
  }
}

async function doBackup() {
  backupBusy.value = true
  try {
    const r = await adminApi.runBackup()
    void MessagePlugin.success(t('admin.backupOk', { file: r.file }))
    await loadBackups()
  } catch (e) {
    void MessagePlugin.error(te(e))
  } finally {
    backupBusy.value = false
  }
}

function mailProviderOptions() {
  return [
    { label: t('admin.mailProviderSmtp'), value: 'smtp' },
    { label: t('admin.mailProviderApi'), value: 'api' },
    { label: t('admin.mailProviderSes'), value: 'ses' },
  ]
}

function storageProviderOptions() {
  return [
    { label: t('admin.storageProviderCustom'), value: 'custom' },
    ...storageProviders.value.map((p) => ({ label: p.label, value: p.id })),
  ]
}

defineExpose({ fetchSettings, settingsLoaded, settingsLoading })
onBeforeUnmount(() => {})
</script>

<template>
  <p class="mc-admin__hint text-placeholder">{{ t('admin.settingsHint') }}</p>

  <!-- 加载失败：表单是默认值，保存会覆盖线上配置，所以先锁住并给重试 -->
  <p v-if="settingsLoadFailed" class="mc-settings__warn">
    {{ t('admin.settingsLoadFailed') }}
    <a role="button" tabindex="0" @click="fetchSettings" @keydown.enter="fetchSettings">
      {{ t('common.retry') }}
    </a>
  </p>

  <!-- 站点信息 -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.siteTitle') }}</h3>
      <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.siteDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field">
        <span>{{ t('admin.siteName') }}</span>
        <UiInput v-model="settingsForm.site.name" :maxlength="40" :placeholder="t('admin.siteNameHint')" />
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.siteAllowRegister') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.site.allowRegister" @change="(v: boolean) => (settingsForm.site.allowRegister = v)" />
          <span class="text-placeholder">
            {{ settingsForm.site.allowRegister ? t('admin.allowRegisterOn') : t('admin.allowRegisterOff') }}
          </span>
        </div>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.siteE2EEEnabled') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.site.e2eeEnabled" @change="(v: boolean) => (settingsForm.site.e2eeEnabled = v)" />
          <span class="text-placeholder">
            {{ settingsForm.site.e2eeEnabled ? t('admin.e2eeEnabledOn') : t('admin.e2eeEnabledOff') }}
          </span>
        </div>
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.siteMediaDomains') }}</span>
        <textarea
          v-model="settingsForm.site.mediaDomains"
          class="mc-settings__textarea"
          rows="3"
          :placeholder="t('admin.siteMediaDomainsPlaceholder')"
        />
        <span class="mc-settings__note">{{ t('admin.siteMediaDomainsHint') }}</span>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.maintenanceMode') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.site.maintenanceMode" @change="(v: boolean) => (settingsForm.site.maintenanceMode = v)" />
          <span class="text-placeholder">
            {{ settingsForm.site.maintenanceMode ? t('admin.maintenanceOn') : t('admin.maintenanceOff') }}
          </span>
        </div>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.requireInviteCode') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.site.requireInviteCode" @change="(v: boolean) => (settingsForm.site.requireInviteCode = v)" />
          <span class="text-placeholder">{{ t('admin.inviteHint') }}</span>
        </div>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.requireEmailVerify') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.site.requireEmailVerify" @change="(v: boolean) => (settingsForm.site.requireEmailVerify = v)" />
          <span class="text-placeholder">{{ t('admin.emailVerifyHint') }}</span>
        </div>
      </label>
    </div>
    <p v-if="!settingsMeta.smtpEnabled && settingsForm.site.requireEmailVerify" class="mc-settings__warn">
      {{ t('admin.emailVerifyNoSmtp') }}
    </p>
    <label class="mc-settings__field mc-settings__field--wide">
      <span>{{ t('admin.maintenanceMessage') }}</span>
      <UiInput v-model="settingsForm.site.maintenanceMessage" :maxlength="200" :placeholder="t('admin.maintenanceMessageHint')" />
    </label>
    <p v-if="!settingsForm.site.allowRegister" class="mc-settings__warn">{{ t('admin.registerOffHint') }}</p>
    <p v-if="settingsForm.site.maintenanceMode" class="mc-settings__warn">{{ t('admin.maintenanceOnHint') }}</p>
  </section>

  <!-- 聊天规则 -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.chatTitle') }}</h3>
      <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.chatDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field">
        <span>{{ t('admin.maxMessageLength') }}</span>
        <UiInputNumber v-model="settingsForm.chat.maxMessageLength" :min="100" :max="5000" :step="100" />
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.recallMinutes') }}</span>
        <UiInputNumber v-model="settingsForm.chat.recallMinutes" :min="0" :max="60" :step="1" />
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.maxGroupMembers') }}</span>
        <UiInputNumber v-model="settingsForm.chat.maxGroupMembers" :min="2" :max="2000" :step="10" />
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.blockedWords') }}</span>
        <textarea v-model="settingsForm.chat.blockedWords" class="mc-settings__textarea" rows="5" :maxlength="2000" :placeholder="t('admin.blockedWordsHint')" />
      </label>
    </div>
    <p class="mc-settings__warn">{{ t('admin.blockedWordsNote') }}</p>
    <p class="mc-settings__warn">{{ t('admin.recallZeroHint') }}</p>
  </section>

  <!-- 上传上限 -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.uploadTitle') }}</h3>
      <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.uploadDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field"><span>{{ t('admin.maxImageMB') }}</span><UiInputNumber v-model="settingsForm.upload.maxImageMB" :min="1" :max="32" :step="1" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.maxAudioMB') }}</span><UiInputNumber v-model="settingsForm.upload.maxAudioMB" :min="1" :max="32" :step="1" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.maxVideoMB') }}</span><UiInputNumber v-model="settingsForm.upload.maxVideoMB" :min="1" :max="100" :step="1" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.maxFileMB') }}</span><UiInputNumber v-model="settingsForm.upload.maxFileMB" :min="1" :max="200" :step="1" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.maxStorageMB') }}</span><UiInputNumber v-model="settingsForm.upload.maxStorageMB" :min="0" :max="102400" :step="1024" /></label>
    </div>
    <p class="mc-settings__warn">{{ t('admin.maxStorageHint') }}</p>
    <p class="mc-settings__warn">{{ t('admin.uploadNginxHint', { mb: nginxBodyHint }) }}</p>
  </section>

  <!-- 运维 -->
  <section class="mc-settings">
    <div class="mc-settings__head"><h3 class="mc-settings__title">{{ t('admin.opsTitle') }}</h3></div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.opsDesc') }}</p>
    <div v-if="storageStats" class="mc-ops__stats">
      <div class="mc-ops__stat"><span>{{ t('admin.opsFiles') }}</span><b>{{ storageStats.files }}</b></div>
      <div class="mc-ops__stat"><span>{{ t('admin.opsSize') }}</span><b>{{ fmtBytes(storageStats.bytes) }}</b></div>
      <div class="mc-ops__stat"><span>{{ t('admin.opsReferenced') }}</span><b>{{ storageStats.referenced }}</b></div>
      <div class="mc-ops__stat"><span>{{ t('admin.opsOrphans') }}</span><b>{{ storageStats.orphans }} | {{ fmtBytes(storageStats.orphanBytes) }}</b></div>
    </div>
    <div class="mc-settings__actions">
      <UiButton variant="outline" size="small" :loading="storageBusy" @click="gcStorage(true)">{{ t('admin.gcDryRun') }}</UiButton>
      <UiButton variant="outline" theme="danger" size="small" :loading="storageBusy" @click="gcStorage(false)">{{ t('admin.gcRun') }}</UiButton>
      <UiButton variant="outline" size="small" :loading="backupBusy" @click="doBackup">{{ t('admin.backupNow') }}</UiButton>
    </div>
    <p v-if="backupDir" class="text-placeholder mc-ops__dir">{{ t('admin.backupDir', { dir: backupDir }) }}</p>
    <div v-if="backups.length" class="mc-ops__backups">
      <div v-for="b in backups.slice(0, 5)" :key="b.name" class="mc-ops__backup">
        <span class="mc-ops__backup-name">{{ b.name }}</span>
        <span class="num text-placeholder">{{ fmtBytes(b.size) }}</span>
      </div>
    </div>
  </section>

  <!-- 登录安全 -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.securityTitle') }}</h3>
      <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.securityDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field">
        <span>{{ t('admin.loginMaxAttempts') }}</span>
        <UiInputNumber v-model="settingsForm.security.loginMaxAttempts" :min="0" :max="20" :step="1" />
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.loginLockMinutes') }}</span>
        <UiInputNumber v-model="settingsForm.security.loginLockMinutes" :min="1" :max="1440" :step="5" />
      </label>
    </div>
    <p class="mc-settings__warn">{{ t('admin.loginLockHint') }}</p>
  </section>

  <!-- 邮件（SMTP） -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.smtpTitle') }}</h3>
      <UiTag :theme="settingsMeta.smtpEnabled ? 'success' : 'default'" variant="light">
        {{ settingsMeta.smtpEnabled ? t('admin.cfgActive') : t('admin.cfgInactive') }}
      </UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.smtpDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field">
        <span>{{ t('admin.mailProvider') }}</span>
        <UiSelect v-model="settingsForm.smtp.provider" :options="mailProviderOptions()" />
      </label>
      <template v-if="settingsForm.smtp.provider === 'api'">
        <label class="mc-settings__field mc-settings__field--wide">
          <span>{{ t('admin.mailApiUrl') }}</span>
          <UiInput v-model="settingsForm.smtp.apiUrl" placeholder="https://api.resend.com/emails" />
        </label>
        <label class="mc-settings__field">
          <span>{{ t('admin.mailApiKey') }}</span>
          <UiInput v-model="settingsForm.smtp.apiKey" type="password" :placeholder="t('admin.secretPlaceholder')" />
          <span v-if="secretMeta.smtpApiKey" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
        </label>
      </template>
      <template v-else-if="settingsForm.smtp.provider === 'ses'">
        <p class="mc-settings__note mc-settings__field--wide">{{ t('admin.sesTemplateMapHint') }}</p>
        <label class="mc-settings__field"><span>{{ t('admin.sesSecretId') }}</span><UiInput v-model="settingsForm.smtp.sesSecretId" placeholder="AKIDXXXXXXXX" /></label>
        <label class="mc-settings__field">
          <span>{{ t('admin.sesSecretKey') }}</span>
          <UiInput v-model="settingsForm.smtp.sesSecretKey" type="password" :placeholder="t('admin.secretPlaceholder')" />
          <span v-if="secretMeta.sesSecretKey" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
        </label>
        <label class="mc-settings__field"><span>{{ t('admin.sesRegion') }}</span><UiInput v-model="settingsForm.smtp.sesRegion" placeholder="ap-hongkong" /><span class="mc-settings__note">{{ t('admin.sesRegionHint') }}</span></label>
        <label class="mc-settings__field"><span>{{ t('admin.sesTemplateId') }}</span><UiInput v-model="settingsForm.smtp.sesTemplateId" placeholder="12345" /><span class="mc-settings__note">{{ t('admin.sesTemplateHint') }}</span></label>
        <label class="mc-settings__field"><span>{{ t('admin.sesResetTemplateId') }}</span><UiInput v-model="settingsForm.smtp.sesResetTemplateId" placeholder="12345" /><span class="mc-settings__note">{{ t('admin.sesResetTemplateHint') }}</span></label>
        <label class="mc-settings__field"><span>{{ t('admin.sesLoginTemplateId') }}</span><UiInput v-model="settingsForm.smtp.sesLoginTemplateId" placeholder="12345" /><span class="mc-settings__note">{{ t('admin.sesLoginTemplateHint') }}</span></label>
        <label class="mc-settings__field"><span>{{ t('admin.sesNoticeTemplateId') }}</span><UiInput v-model="settingsForm.smtp.sesNoticeTemplateId" placeholder="12345" /><span class="mc-settings__note">{{ t('admin.sesNoticeTemplateHint') }}</span></label>
        <label class="mc-settings__field"><span>{{ t('admin.sesAnnounceTemplateId') }}</span><UiInput v-model="settingsForm.smtp.sesAnnounceTemplateId" placeholder="12345" /><span class="mc-settings__note">{{ t('admin.sesAnnounceTemplateHint') }}</span></label>
        <label class="mc-settings__field"><span>{{ t('admin.smtpFrom') }}</span><UiInput v-model="settingsForm.smtp.from" :placeholder="t('admin.smtpFromHint')" /></label>
      </template>
      <template v-else>
        <label class="mc-settings__field"><span>{{ t('admin.smtpHost') }}</span><UiInput v-model="settingsForm.smtp.host" placeholder="smtp.qq.com" /></label>
        <label class="mc-settings__field"><span>{{ t('admin.smtpPort') }}</span><UiInput v-model="settingsForm.smtp.port" placeholder="465" /></label>
        <label class="mc-settings__field"><span>{{ t('admin.smtpUser') }}</span><UiInput v-model="settingsForm.smtp.user" placeholder="you@qq.com" /></label>
        <label class="mc-settings__field">
          <span>{{ t('admin.smtpPass') }}</span>
          <UiInput v-model="settingsForm.smtp.pass" type="password" :placeholder="t('admin.secretPlaceholder')" />
          <span v-if="secretMeta.smtpPass" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
        </label>
        <label class="mc-settings__field"><span>{{ t('admin.smtpFrom') }}</span><UiInput v-model="settingsForm.smtp.from" :placeholder="t('admin.smtpFromHint')" /></label>
        <div class="mc-settings__grid mc-settings__grid--policy">
          <label class="mc-settings__field"><span>{{ t('admin.mailNoticeDedup') }}</span><UiInputNumber v-model="settingsForm.smtp.noticeDedupMinutes" :min="0" :max="1440" :step="1" /></label>
          <label class="mc-settings__field"><span>{{ t('admin.mailDailyLimit') }}</span><UiInputNumber v-model="settingsForm.smtp.dailyLimit" :min="0" :max="1000" :step="1" /></label>
          <label class="mc-settings__field"><span>{{ t('admin.mailInterval') }}</span><UiInputNumber v-model="settingsForm.smtp.intervalSeconds" :min="0" :max="3600" :step="1" /></label>
        </div>
        <p class="mc-settings__hint">{{ t('admin.mailPolicyHint') }}</p>
      </template>
    </div>
    <div class="mc-settings__actions">
      <UiInput v-model="testEmail" class="mc-settings__test-to" :placeholder="t('admin.testMailPlaceholder')" />
      <UiButton variant="outline" :loading="testingSMTP" @click="sendTestMail">{{ t('admin.sendTestMail') }}</UiButton>
    </div>
  </section>

  <!-- 邮件模板 -->
  <section class="mc-settings">
    <div class="mc-settings__head"><h3 class="mc-settings__title">{{ t('admin.mailTemplateTitle') }}</h3></div>
    <p class="mc-settings__desc">{{ t('admin.mailTemplateDesc') }}</p>
    <div v-if="mailTemplatesLoading" class="mc-settings__loading"><div class="settings-skeleton" /></div>
    <ul v-else class="mail-template-list">
      <li v-for="item in mailTemplates" :key="item.kind" class="mail-template-row">
        <div class="mail-template-row__info">
          <span class="mail-template-row__title">{{ item.title }}</span>
          <code class="mail-template-row__file">{{ item.name }}</code>
        </div>
        <span class="mail-template-row__state" :class="{ 'is-ok': item.exists }">
          {{ item.exists ? t('admin.mailTemplateLocal', { bytes: item.bytes }) : t('admin.mailTemplateMissing') }}
        </span>
        <UiButton variant="outline" size="small" :loading="mailTemplateSyncingKind === item.kind" :disabled="mailTemplateSyncing" @click="syncOneMailTemplate(item.kind)">
          {{ item.exists ? t('admin.mailTemplateRedownload') : t('admin.mailTemplateDownload') }}
        </UiButton>
      </li>
    </ul>
    <div class="mc-settings__actions">
      <UiButton variant="outline" :loading="mailTemplateSyncing && !mailTemplateSyncingKind" :disabled="mailTemplateSyncing || mailTemplatesLoading" @click="syncAllMailTemplates">
        {{ t('admin.mailTemplateSyncAll') }}
      </UiButton>
      <span v-if="mailTemplateStatus" class="mail-template-status" role="status">{{ mailTemplateStatus }}</span>
    </div>
  </section>

  <!-- Redis -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.redisTitle') }}</h3>
      <UiTag :theme="settingsMeta.redisEnabled ? 'success' : 'default'" variant="light">
        {{ settingsMeta.redisEnabled ? t('admin.cfgActive') : t('admin.cfgInactive') }}
      </UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.redisDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field mc-settings__field--wide"><span>{{ t('admin.redisAddr') }}</span><UiInput v-model="settingsForm.redis.addr" placeholder="127.0.0.1:6379" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.redisDB') }}</span><UiInput v-model="settingsForm.redis.db" placeholder="0" /></label>
      <label class="mc-settings__field">
        <span>{{ t('admin.redisPass') }}</span>
        <UiInput v-model="settingsForm.redis.pass" type="password" :placeholder="t('admin.secretPlaceholder')" />
        <span v-if="secretMeta.redisPass" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
      </label>
    </div>
    <p class="mc-settings__warn">{{ t('admin.redisRestartHint') }}</p>
  </section>

  <!-- 对象存储 -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.storageTitle') }}</h3>
      <UiTag :theme="settingsMeta.storageApplied ? 'success' : 'default'" variant="light">
        {{ settingsMeta.storageApplied ? t('admin.cfgActive') : t('admin.cfgInactive') }}
      </UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.storageDesc') }}</p>
    <div class="mc-settings__grid">
      <label class="mc-settings__field">
        <span>{{ t('admin.storageProvider') }}</span>
        <UiSelect v-model="settingsForm.storage.provider" :options="storageProviderOptions()" @change="onStorageProviderChange(settingsForm.storage.provider)" />
      </label>
      <label class="mc-settings__field mc-settings__field--wide"><span>{{ t('admin.storageEndpoint') }}</span><UiInput v-model="settingsForm.storage.endpoint" placeholder="https://s3.example.com" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.storageRegion') }}</span><UiInput v-model="settingsForm.storage.region" placeholder="us-east-1" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.storageBucket') }}</span><UiInput v-model="settingsForm.storage.bucket" placeholder="modernchat" /></label>
      <label class="mc-settings__field"><span>{{ t('admin.storageAK') }}</span><UiInput v-model="settingsForm.storage.accessKey" placeholder="AKIA..." /></label>
      <label class="mc-settings__field">
        <span>{{ t('admin.storageSK') }}</span>
        <UiInput v-model="settingsForm.storage.secretKey" type="password" :placeholder="t('admin.secretPlaceholder')" />
        <span v-if="secretMeta.storageKey" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.storagePublicBase') }}</span>
        <UiInput v-model="settingsForm.storage.publicBase" :placeholder="t('admin.storagePublicBaseHint')" />
        <span class="mc-settings__warn">{{ t('admin.storagePublicBaseWarn') }}</span>
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.uploadRelayFallback') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.uploadRelayFallback" @change="(v: boolean) => (settingsForm.uploadRelayFallback = v)" />
          <span class="mc-settings__hint">{{ t('admin.uploadRelayFallbackHint') }}</span>
        </div>
      </label>
    </div>
    <p class="mc-settings__warn">{{ t('admin.storageRestartHint') }}</p>
    <div class="mc-settings__actions">
      <UiButton variant="outline" :loading="testingStorage" @click="testStorageConnection">{{ t('admin.testStorage') }}</UiButton>
    </div>
  </section>

  <!-- 语音 / 视频通话配置（独立分组，放在对象存储之后） -->
  <section class="mc-settings">
    <div class="mc-settings__head">
      <h3 class="mc-settings__title">{{ t('admin.callTitle') }}</h3>
      <UiTag theme="success" variant="light">{{ t('admin.cfgLive') }}</UiTag>
    </div>
    <p class="mc-settings__desc text-placeholder">{{ t('admin.callDesc') }}</p>
    <p class="mc-settings__warn">
      {{ t('admin.callPortWarning') }}
      <a class="mc-settings__doclink" href="https://github.com/modern-day-team/modern-chat-new/blob/main/docs/ops/%E8%AF%AD%E9%9F%B3%E8%A7%86%E9%A2%91%E9%80%9A%E8%AF%9D%E6%9C%8D%E5%8A%A1%E5%99%A8%E9%85%8D%E7%BD%AE.md" target="_blank" rel="noopener">{{ t('admin.callPortDocLink') }}</a>
    </p>
    <div class="mc-settings__grid">
    <label class="mc-settings__field">
      <span>{{ t('admin.siteCallEnabled') }}</span>
      <div class="mc-settings__switch-row">
        <UiSwitch :value="settingsForm.site.callEnabled" @change="(v: boolean) => (settingsForm.site.callEnabled = v)" />
        <span class="text-placeholder">
          {{ settingsForm.site.callEnabled ? t('admin.callEnabledOn') : t('admin.callEnabledOff') }}
        </span>
      </div>
    </label>
    <!-- 通话服务器配置：仅开启通话时显示，关闭时收起，避免无效配置让人误填 -->
    <template v-if="settingsForm.site.callEnabled">
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.callStunServers') }}</span>
        <UiInput v-model="settingsForm.site.callStunServers" :placeholder="t('admin.callStunServersPlaceholder')" />
        <span class="mc-settings__note">{{ t('admin.callStunServersHint') }}</span>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.callForceRelay') }}</span>
        <div class="mc-settings__switch-row">
          <UiSwitch :value="settingsForm.site.callForceRelay" @change="(v: boolean) => (settingsForm.site.callForceRelay = v)" />
          <span class="text-placeholder">
            {{ settingsForm.site.callForceRelay ? t('admin.callForceRelayOn') : t('admin.callForceRelayOff') }}
          </span>
        </div>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.callQuotaMinutes') }}</span>
        <UiInputNumber v-model="settingsForm.site.callQuotaMinutes" :min="0" :max="100000" :step="30" />
        <span class="mc-settings__note">{{ t('admin.callQuotaMinutesHint') }}</span>
        </label>
        <label class="mc-settings__field">
          <span>{{ t('admin.callVideoQuotaMinutes') }}</span>
          <UiInputNumber v-model="settingsForm.site.callVideoQuotaMinutes" :min="0" :max="100000" :step="10" />
          <span class="mc-settings__note">{{ t('admin.callVideoQuotaMinutesHint') }}</span>
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.callVoiceGwUrl') }}</span>
        <UiInput v-model="settingsForm.site.callVoiceGwUrl" :placeholder="t('admin.callVoiceGwUrlPlaceholder')" />
        <span class="mc-settings__note">{{ t('admin.callVoiceGwUrlHint') }}</span>
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.callVoiceGwSecret') }}</span>
        <UiInput
          v-model="settingsForm.site.callVoiceGwSecret"
          type="password"
          :placeholder="settingsForm.site.hasCallVoiceGwSecret ? t('admin.secretPlaceholder') : ''"
        />
        <span v-if="settingsForm.site.hasCallVoiceGwSecret" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.callTurnUrl') }}</span>
        <UiInput v-model="settingsForm.site.callTurnUrl" :placeholder="t('admin.callTurnUrlPlaceholder')" />
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.callTurnUser') }}</span>
        <UiInput v-model="settingsForm.site.callTurnUser" />
      </label>
      <label class="mc-settings__field">
        <span>{{ t('admin.callTurnPass') }}</span>
        <UiInput
          v-model="settingsForm.site.callTurnPass"
          type="password"
          :placeholder="settingsForm.site.hasCallTurnPass ? t('admin.secretPlaceholder') : ''"
        />
        <span v-if="settingsForm.site.hasCallTurnPass" class="mc-settings__hint">{{ t('admin.secretSaved') }}</span>
      </label>
      <label class="mc-settings__field mc-settings__field--wide">
        <span>{{ t('admin.callSfuUrl') }}</span>
        <UiInput v-model="settingsForm.site.callSfuUrl" :placeholder="t('admin.callSfuUrlPlaceholder')" />
        <span class="mc-settings__note">{{ t('admin.callSfuUrlHint') }}</span>
      </label>
    </template>
    </div>
  </section>


  <!-- 保存 -->
  <div class="mc-settings__save">
    <UiButton theme="primary" :loading="savingSettings" :disabled="!settingsLoaded || settingsLoading" @click="saveSettings">
      {{ t('admin.saveSettings') }}
    </UiButton>
  </div>
</template>

<style scoped>
/* 本组件在 7dba91f 从 AdminView 拆分出来时，原先挂在父组件里的
   .mc-ops__* / .mc-settings__* 规则随「死样式」一起被删掉：父组件的
   scoped 样式本来就命不中子组件内部，这些类名从此没有任何定义，
   运维统计卡片里的「文件总数 / 占用空间 / 被引用 / 孤儿」会挤成一行。
   这里把仍然被本组件模板用到的类补齐。 */

.mc-settings__field--wide {
  grid-column: 1 / -1;
}

.mc-settings__textarea {
  width: 100%;
  min-height: 100px;
  resize: vertical;
  padding: 8px 10px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  color: var(--td-text-color-primary);
  font: inherit;
  font-size: 13px;
  line-height: 1.5;
  outline: none;
}

.mc-settings__textarea:focus {
  border-color: var(--td-brand-color);
}

.mc-settings__hint {
  margin-top: 4px;
  font-size: 12px;
  color: var(--td-success-color);
}

.mc-settings__note {
  margin: 0;
  font-size: 12px;
  line-height: 1.5;
  color: var(--td-text-color-placeholder);
}

.mc-settings__doclink {
  color: var(--td-brand-color);
  text-decoration: underline;
  white-space: nowrap;
}

.mc-settings__loading {
  padding: var(--mc-sp-3) 0;
}

.mc-settings__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 12px;
}

.mc-settings__test-to {
  width: 260px;
}

.mc-settings__save {
  padding-top: 16px;
}

/* 运维：附件统计与备份列表 */
.mc-ops__stats {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 10px;
  margin-top: 4px;
}

.mc-ops__stat {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 10px 12px;
  border: 1px solid var(--td-component-border);
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
}

.mc-ops__stat span {
  font-size: 12px;
  color: var(--td-text-color-secondary);
}

.mc-ops__stat b {
  font-size: 15px;
  font-weight: 600;
  color: var(--td-text-color-primary);
}

.mc-ops__dir {
  margin: 10px 0 0;
  font-size: 12px;
  word-break: break-all;
}

.mc-ops__backups {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 8px;
}

.mc-ops__backup {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 6px 10px;
  border-radius: var(--mc-radius-sm);
  background: var(--td-bg-color-container);
  font-size: 13px;
}

.mc-ops__backup-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 邮件模板列表 */
.mail-template-list {
  display: grid;
  gap: var(--mc-sp-3);
  margin: var(--mc-sp-3) 0 0;
  padding: 0;
  list-style: none;
}

.mail-template-row {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--mc-sp-3);
  padding-bottom: var(--mc-sp-3);
  border-bottom: 1px solid var(--mc-hairline);
}

.mail-template-row:last-child {
  padding-bottom: 0;
  border-bottom: none;
}

.mail-template-row__info {
  display: flex;
  flex: 1 1 12rem;
  align-items: baseline;
  gap: var(--mc-sp-3);
  min-width: 0;
}

.mail-template-row__title {
  font-size: var(--mc-fs-body);
  color: var(--td-text-color-primary);
}

.mail-template-row__file {
  font-family: var(--mc-font-mono);
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-faint);
}

.mail-template-row__state {
  font-size: var(--mc-fs-caption);
  color: var(--mc-text-faint);
}

.mail-template-row__state.is-ok {
  color: var(--td-success-color);
}

.mail-template-status {
  font-size: var(--mc-fs-caption);
  color: var(--td-text-color-secondary);
}
</style>
