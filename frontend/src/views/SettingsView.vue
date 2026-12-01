<template>
  <n-space vertical :size="16">
    <n-card title="节点标识、并发保护与系统自身灾备" size="small">
      <n-form label-placement="left" label-width="160">
        <n-grid :cols="2" :x-gap="16">
          <n-gi>
            <n-form-item label="服务器节点名 (Server ID)">
              <n-input v-model:value="settings.server_id" placeholder="例如: hk-prod-01" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="最大并发备份任务数">
              <n-input-number v-model:value="settings.max_concurrent_backups" :min="1" :max="16" style="width: 100%;" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="磁盘剩余保护阈值 (MB)">
              <n-input-number v-model:value="settings.min_free_disk_mb" :min="64" style="width: 100%;" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="全局上传限速 (KB/s)">
              <n-input-number v-model:value="settings.upload_rate_limit_kb" :min="0" placeholder="0 表示不限速" style="width: 100%;" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="上传失败重试次数">
              <n-input-number v-model:value="settings.upload_retries" :min="1" :max="10" style="width: 100%;" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="开启系统自身定时备份">
              <n-switch v-model:value="settings.self_backup_enabled" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="自身备份存储目标">
              <n-select v-model:value="settings.self_backup_storage_id" :options="storageOptions" clearable />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="自身备份 Cron / 保留数">
              <n-space>
                <n-input v-model:value="settings.self_backup_cron" style="width: 130px;" />
                <n-input-number v-model:value="settings.self_backup_keep" :min="1" style="width: 90px;" />
              </n-space>
            </n-form-item>
          </n-gi>
        </n-grid>

        <n-divider title-placement="left">消息通知渠道</n-divider>
        <n-grid :cols="2" :x-gap="16">
          <n-gi>
            <n-form-item label="企业微信群机器人">
              <n-input
                v-model:value="settings.notify.wecom_webhook"
                type="password"
                show-password-on="click"
                placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=..."
              />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="通用 Webhook URL">
              <n-input v-model:value="settings.notify.webhook_url" type="password" show-password-on="click" placeholder="https://..." />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="钉钉机器人 Webhook">
              <n-input v-model:value="settings.notify.dingtalk_webhook" type="password" show-password-on="click" placeholder="https://oapi.dingtalk.com/robot/send?access_token=..." />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="钉钉加签密钥 (可选)">
              <n-input v-model:value="settings.notify.dingtalk_secret" type="password" show-password-on="click" placeholder="SEC..." />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="飞书机器人 Webhook">
              <n-input v-model:value="settings.notify.feishu_webhook" type="password" show-password-on="click" placeholder="https://open.feishu.cn/open-apis/bot/v2/hook/..." />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="飞书签名校验密钥 (可选)">
              <n-input v-model:value="settings.notify.feishu_secret" type="password" show-password-on="click" placeholder="留空表示不开启签名" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="Bark 推送 URL">
              <n-input v-model:value="settings.notify.bark_url" type="password" show-password-on="click" placeholder="https://api.day.app/your_key" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="Telegram Chat ID">
              <n-input v-model:value="settings.notify.telegram_chat_id" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="Telegram Bot Token">
              <n-input v-model:value="settings.notify.telegram_bot_token" type="password" show-password-on="click" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="SMTP 服务器 / 端口">
              <n-space>
                <n-input v-model:value="settings.notify.smtp_host" placeholder="smtp.example.com" style="width: 160px;" />
                <n-input-number v-model:value="settings.notify.smtp_port" placeholder="587" style="width: 90px;" />
              </n-space>
            </n-form-item>
          </n-gi>
          <n-gi :span="2">
            <n-form-item label="SMTP 账号 / 授权码 / 收件人">
              <n-space>
                <n-input v-model:value="settings.notify.smtp_user" placeholder="发件账号" style="width: 170px;" />
                <n-input v-model:value="settings.notify.smtp_pass" type="password" show-password-on="click" placeholder="授权码" style="width: 150px;" />
                <n-input v-model:value="settings.notify.smtp_to" placeholder="收件邮箱" style="width: 210px;" />
              </n-space>
            </n-form-item>
          </n-gi>
        </n-grid>
      </n-form>
      <template #footer>
        <n-space justify="space-between">
          <n-space>
            <n-button @click="testNotify">测试通知</n-button>
            <n-button @click="triggerSelfBackup" secondary type="info">立即备份当前系统配置</n-button>
            <n-button @click="exportConfig">导出配置 JSON</n-button>
            <n-button @click="triggerImport">导入配置 JSON</n-button>
            <input ref="importInput" type="file" accept=".json" style="display: none;" @change="handleImportFile" />
          </n-space>
          <n-button type="primary" @click="saveSettings" :loading="saving">保存全局设置</n-button>
        </n-space>
      </template>
    </n-card>

    <n-card title="对外 MCP 接入 (AI 控制与统计)" size="small">
      <n-space vertical :size="12">
        <n-alert type="info" size="small">
          支持标准 <strong>MCP Streamable HTTP</strong>（<code>/mcp</code>）与 <strong>HTTP+SSE</strong>（<code>/mcp/sse</code>）双协议接入，可让 Claude / Cursor / Antigravity / Cherry Studio 等 AI 助手读取统计总览、排查失败日志及按权限控制备份任务。
        </n-alert>
        <n-form label-placement="left" label-width="170">
          <n-grid :cols="2" :x-gap="16">
            <n-gi>
              <n-form-item label="启用对外 MCP 服务">
                <n-switch v-model:value="settings.mcp.enabled" />
              </n-form-item>
            </n-gi>
            <n-gi>
              <n-form-item label="允许 AI 执行控制操作">
                <n-space align="center">
                  <n-switch v-model:value="settings.mcp.allow_write" />
                  <n-text depth="3" style="font-size: 12px;">
                    {{ settings.mcp.allow_write ? '读写控制（可触发/终止备份）' : '仅只读（仅统计/查询/预检）' }}
                  </n-text>
                </n-space>
              </n-form-item>
            </n-gi>
            <n-gi :span="2">
              <n-form-item label="MCP 访问密钥 (Token)">
                <n-space style="width: 100%;" align="center">
                  <n-input
                    :value="mcpPlainToken || (settings.mcp.token ? '••••••••••••••••••••••••' : '未生成（保存启用后自动生成）')"
                    readonly
                    style="width: 360px;"
                  />
                  <n-button size="small" @click="revealMcpToken">{{ mcpPlainToken ? '隐藏' : '查看密钥' }}</n-button>
                  <n-button size="small" type="warning" secondary @click="rotateMcpToken">重置 Token</n-button>
                  <n-button size="small" type="primary" secondary @click="copyMcpConfig('http')">复制 Streamable HTTP JSON</n-button>
                  <n-button size="small" secondary @click="copyMcpConfig('sse')">复制 SSE JSON</n-button>
                </n-space>
              </n-form-item>
            </n-gi>
          </n-grid>
        </n-form>
        <n-code v-if="mcpConfigPreview" :code="mcpConfigPreview" language="json" word-wrap />
        <n-text depth="3" style="font-size: 12px;">
          已开放工具：get_overview_stats（全局统计与趋势）、list_projects、list_backup_records、get_task_logs、list_docker_resources、preflight_project；控制工具（需开启允许控制）：trigger_backup、cancel_task、toggle_project、verify_backup_record、run_self_backup。
        </n-text>
      </n-space>
      <template #footer>
        <n-space justify="end">
          <n-button type="primary" size="small" @click="saveSettings" :loading="saving">保存 MCP 开关配置</n-button>
        </n-space>
      </template>
    </n-card>

    <n-grid :cols="2" :x-gap="16">
      <n-gi>
        <n-card title="修改管理员密码" size="small">
          <n-form label-placement="left" label-width="100">
            <n-form-item label="当前密码">
              <n-input v-model:value="pwd.old_password" type="password" />
            </n-form-item>
            <n-form-item label="新密码">
              <n-input v-model:value="pwd.new_password" type="password" />
            </n-form-item>
            <n-button type="primary" size="small" @click="changePassword">更新密码</n-button>
          </n-form>
        </n-card>
      </n-gi>
      <n-gi>
        <n-card title="两步验证 (TOTP 2FA)" size="small">
          <n-space vertical>
            <div>当前状态：<n-tag :type="me.totp_enabled ? 'success' : 'default'" size="small">{{ me.totp_enabled ? '已开启保护' : '未开启' }}</n-tag></div>
            <template v-if="!me.totp_enabled">
              <n-button size="small" @click="setupTotp">生成 2FA 密钥</n-button>
              <div v-if="totp.secret">
                <n-space align="center" style="margin-top: 8px;">
                  <n-qr-code v-if="totp.otpauthUrl" :value="totp.otpauthUrl" :size="136" />
                  <n-space vertical size="small">
                    <n-alert type="info" size="small">
                      扫码或在 Authenticator 中添加密钥：<strong>{{ totp.secret }}</strong>
                    </n-alert>
                    <n-space>
                      <n-input v-model:value="totp.code" placeholder="输入6位验证码" size="small" style="width: 140px;" />
                      <n-button type="primary" size="small" @click="enableTotp">验证并启用</n-button>
                    </n-space>
                  </n-space>
                </n-space>
              </div>
            </template>
            <template v-else>
              <n-space>
                <n-input v-model:value="totp.disablePassword" type="password" placeholder="输入登录密码关闭2FA" size="small" style="width: 180px;" />
                <n-button type="error" size="small" secondary @click="disableTotp">关闭 2FA</n-button>
              </n-space>
            </template>
          </n-space>
        </n-card>
      </n-gi>
    </n-grid>

    <n-card title="安全审计日志" size="small">
      <n-data-table :columns="auditCols" :data="auditLogs" size="small" max-height="260" />
    </n-card>
  </n-space>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import { api, formatTime, getToken } from '../api/client'

const msg = useMessage()
const saving = ref(false)
const storages = ref<any[]>([])
const auditLogs = ref<any[]>([])
const importInput = ref<HTMLInputElement | null>(null)
const me = reactive<any>({ username: '', totp_enabled: false })

const settings = reactive<any>({
  server_id: '',
  self_backup_enabled: false,
  self_backup_storage_id: null,
  self_backup_cron: '30 3 * * *',
  self_backup_keep: 7,
  max_concurrent_backups: 2,
  min_free_disk_mb: 512,
  upload_rate_limit_kb: 0,
  upload_retries: 3,
  notify: {
    wecom_webhook: '',
    webhook_url: '',
    telegram_bot_token: '',
    telegram_chat_id: '',
    dingtalk_webhook: '',
    dingtalk_secret: '',
    feishu_webhook: '',
    feishu_secret: '',
    bark_url: '',
    smtp_host: '',
    smtp_port: 587,
    smtp_user: '',
    smtp_pass: '',
    smtp_to: ''
  },
  mcp: {
    enabled: false,
    allow_write: true,
    token: ''
  }
})

const mcpPlainToken = ref('')
const mcpConfigMode = ref<'http' | 'sse'>('http')
const mcpConfigPreview = computed(() => {
  const tok = mcpPlainToken.value || '<你的MCP_TOKEN>'
  const base = window.location.origin
  if (mcpConfigMode.value === 'sse') {
    return JSON.stringify(
      {
        mcpServers: {
          dockvault: {
            url: `${base}/mcp/sse?token=${tok}`
          }
        }
      },
      null,
      2
    )
  }
  return JSON.stringify(
    {
      mcpServers: {
        dockvault: {
          url: `${base}/mcp`,
          headers: {
            Authorization: `Bearer ${tok}`
          }
        }
      }
    },
    null,
    2
  )
})

const pwd = reactive({ old_password: '', new_password: '' })
const totp = reactive({ secret: '', otpauthUrl: '', code: '', disablePassword: '' })

const storageOptions = computed(() => storages.value.map((s) => ({ label: s.name, value: s.id })))

const auditCols: DataTableColumns<any> = [
  { title: '时间', key: 'created_at', width: 170, render: (r) => formatTime(r.created_at) },
  { title: '用户', key: 'username', width: 100 },
  { title: '操作', key: 'action', width: 140 },
  { title: '目标', key: 'target', width: 180 },
  { title: '详情', key: 'detail' },
  { title: 'IP', key: 'ip', width: 130 }
]

async function loadAll() {
  const [s, stList, userInfo, logs] = await Promise.all([
    api<any>('/api/settings'),
    api<any[]>('/api/storages'),
    api<any>('/api/auth/me'),
    api<any[]>('/api/audit-logs')
  ])
  Object.assign(settings, s)
  if (!settings.notify) settings.notify = {}
  if (!settings.mcp) settings.mcp = { enabled: false, allow_write: true, token: '' }
  storages.value = stList
  Object.assign(me, userInfo)
  auditLogs.value = logs
}

async function saveSettings() {
  saving.value = true
  try {
    await api('/api/settings', { method: 'PUT', body: JSON.stringify(settings) })
    msg.success('全局设置已保存')
    await loadAll()
  } catch (e: any) {
    msg.error(e.message)
  } finally {
    saving.value = false
  }
}

async function revealMcpToken() {
  if (mcpPlainToken.value) {
    mcpPlainToken.value = ''
    return
  }
  try {
    const res = await api<{ token: string }>('/api/settings/mcp/token')
    if (!res.token) {
      msg.warning('尚未生成 MCP Token，可先启用 MCP 并保存，或点击重置 Token')
      return
    }
    mcpPlainToken.value = res.token
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function rotateMcpToken() {
  try {
    const res = await api<{ token: string }>('/api/settings/mcp/rotate-token', { method: 'POST' })
    mcpPlainToken.value = res.token
    settings.mcp.token = '__KEEP_EXISTING__'
    msg.success('已重置 MCP 访问 Token')
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function copyMcpConfig(mode: 'http' | 'sse') {
  mcpConfigMode.value = mode
  if (!mcpPlainToken.value) {
    await revealMcpToken()
  }
  try {
    await navigator.clipboard.writeText(mcpConfigPreview.value)
    msg.success(`已复制 MCP (${mode === 'http' ? 'Streamable HTTP' : 'SSE'}) 配置 JSON`)
  } catch {
    msg.info('已更新下方预览配置，请手动复制')
  }
}

async function testNotify() {
  const res = await api<{ ok: boolean; error?: string }>('/api/settings/test-notify', {
    method: 'POST',
    body: JSON.stringify(settings.notify)
  })
  if (res.ok) msg.success('测试通知发送成功')
  else msg.error('发送失败: ' + res.error)
}

async function triggerSelfBackup() {
  try {
    await api('/api/settings/self-backup', { method: 'POST' })
    msg.success('系统自身配置备份成功上传至 OpenList')
  } catch (e: any) {
    msg.error(e.message)
  }
}

function exportConfig() {
  window.open(`/api/settings/export?token=${encodeURIComponent(getToken())}`, '_blank')
}

function triggerImport() {
  importInput.value?.click()
}

async function handleImportFile(ev: Event) {
  const file = (ev.target as HTMLInputElement).files?.[0]
  if (!file) return
  try {
    const text = await file.text()
    await api('/api/settings/import', { method: 'POST', body: text })
    msg.success('配置导入成功')
    loadAll()
  } catch (e: any) {
    msg.error('导入失败: ' + e.message)
  }
}

async function changePassword() {
  try {
    await api('/api/auth/password', { method: 'POST', body: JSON.stringify(pwd) })
    msg.success('密码修改成功')
    pwd.old_password = ''
    pwd.new_password = ''
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function setupTotp() {
  const res = await api<{ secret: string; otpauth_url: string }>('/api/auth/totp/setup', { method: 'POST' })
  totp.secret = res.secret
  totp.otpauthUrl = res.otpauth_url
}

async function enableTotp() {
  try {
    await api('/api/auth/totp/enable', { method: 'POST', body: JSON.stringify({ code: totp.code }) })
    msg.success('两步验证已开启')
    totp.secret = ''
    totp.otpauthUrl = ''
    totp.code = ''
    loadAll()
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function disableTotp() {
  try {
    await api('/api/auth/totp/disable', { method: 'POST', body: JSON.stringify({ password: totp.disablePassword }) })
    msg.success('两步验证已关闭')
    totp.disablePassword = ''
    loadAll()
  } catch (e: any) {
    msg.error(e.message)
  }
}

onMounted(loadAll)
</script>
