<template>
  <n-space vertical :size="16">
    <n-card title="1. 选择恢复来源（远程 OpenList 或本地上传归档）" size="small">
      <n-tabs type="segment" size="small">
        <n-tab-pane name="remote" tab="从 OpenList / 远程存储浏览">
          <n-space align="center" style="margin: 10px 0 12px;">
            <n-select v-model:value="selectedStorageId" :options="storageOptions" placeholder="选择存储目标" style="width: 240px;" />
            <n-select v-model:value="filterServer" :options="serverFilterOptions" placeholder="来源服务器" style="width: 180px;" clearable />
            <n-button type="primary" @click="discoverRemote" :loading="discovering">扫描远程备份</n-button>
            <n-button secondary @click="refreshLocalContainers">刷新本机容器</n-button>
          </n-space>
          <n-data-table :columns="remoteColumns" :data="filteredRemoteBackups" :bordered="false" size="small" max-height="260" />
        </n-tab-pane>

        <n-tab-pane name="upload" tab="本地上传归档恢复 (.tar.zst / .tar.gz / .enc)">
          <n-space align="center" style="margin-top: 10px;" wrap>
            <input ref="uploadInput" type="file" accept=".zst,.gz,.tgz,.enc,.tar" @change="handleUploadArchive" />
            <n-input v-model:value="uploadPassphrase" type="password" size="small" placeholder="若归档已加密，可先填写密码" style="width: 220px;" />
            <n-button v-if="pendingEncryptedPath" size="small" type="primary" @click="retryInspectLocal" :loading="uploading">解密并解析清单</n-button>
            <n-button secondary size="small" @click="refreshLocalContainers">刷新本机容器</n-button>
          </n-space>
        </n-tab-pane>
      </n-tabs>
    </n-card>

    <n-card v-if="selectedBackup" :title="`2. 备份档案详情: ${selectedBackup.server_id} / ${selectedBackup.project_name} / ${selectedBackup.filename}`" size="small">
      <n-tabs type="line">
        <n-tab-pane name="mapping" tab="选择新容器并映射恢复">
          <n-alert type="info" style="margin-bottom: 12px;">
            在新服务器部署好容器后，下方可勾选需要恢复的单元并选择本机容器与挂载点（或数据库热导入）。系统会在写入挂载卷前自动停止容器并在恢复后拉起。
          </n-alert>

          <n-space vertical :size="10">
            <n-card v-for="(mp, idx) in mappings" :key="idx" size="small" embedded :style="{ opacity: mp.enabled ? 1 : 0.55 }">
              <n-grid :cols="5" :x-gap="10" :y-gap="8" align="center">
                <n-gi>
                  <n-checkbox v-model:checked="mp.enabled">
                    <strong>{{ mp.unit_name }}</strong>
                  </n-checkbox>
                  <div class="sub-txt">{{ mp.unit_type }} ({{ mp.unit_archive_prefix }})</div>
                </n-gi>
                <n-gi>
                  <div class="label-sm">恢复方式</div>
                  <n-select v-model:value="mp.target_mode" size="small" :options="targetModeOptions" :disabled="!mp.enabled" />
                </n-gi>
                <n-gi v-if="mp.target_mode !== 'host_path'">
                  <div class="label-sm">选择本机目标容器</div>
                  <n-select
                    v-model:value="mp.target_container"
                    size="small"
                    :options="localContainerOptions"
                    placeholder="选择新部署的容器"
                    filterable
                    :disabled="!mp.enabled"
                    @update:value="(val: string) => onPickContainer(mp, val)"
                  />
                </n-gi>
                <n-gi v-if="mp.target_mode === 'container_mount'" :span="2">
                  <div class="label-sm">容器内目标挂载点</div>
                  <n-select
                    v-model:value="mp.target_mount_dest"
                    size="small"
                    :options="getMountOptions(mp.target_container)"
                    placeholder="选择持久化挂载路径"
                    :disabled="!mp.enabled"
                  />
                </n-gi>
                <n-gi v-if="mp.target_mode === 'host_path'" :span="3">
                  <div class="label-sm">宿主机目标目录</div>
                  <n-input v-model:value="mp.target_host_path" size="small" placeholder="/opt/restored_data" :disabled="!mp.enabled" />
                </n-gi>
                <n-gi v-if="mp.target_mode === 'container_db'" :span="2">
                  <div class="label-sm">导入账号 / 密码 / 库名</div>
                  <n-space size="small">
                    <n-input v-model:value="mp.db_user" size="small" placeholder="User" style="width: 90px;" :disabled="!mp.enabled" />
                    <n-input v-model:value="mp.db_pass" size="small" type="password" placeholder="Pass" style="width: 100px;" :disabled="!mp.enabled" />
                    <n-input v-model:value="mp.db_name" size="small" placeholder="DB" style="width: 90px;" :disabled="!mp.enabled" />
                  </n-space>
                </n-gi>
              </n-grid>
            </n-card>
          </n-space>

          <n-divider />

          <n-space align="center" justify="space-between" wrap>
            <n-space align="center" wrap>
              <n-checkbox v-model:checked="restoreOpts.auto_stop_start">自动停启目标容器</n-checkbox>
              <n-checkbox v-model:checked="restoreOpts.clean_target">清空目标目录后还原</n-checkbox>
              <n-checkbox v-model:checked="restoreOpts.rollback_snapshot">覆盖前保存回滚快照</n-checkbox>
              <n-input v-if="manifest?.encrypted" v-model:value="restoreOpts.passphrase" type="password" size="small" placeholder="归档解密密码" style="width: 160px;" />
              <n-input v-model:value="restoreOpts.totp_code" size="small" placeholder="2FA验证码(若已启用)" style="width: 150px;" />
            </n-space>
            <n-button type="error" @click="executeRestore" :loading="restoring">
              执行恢复 ({{ enabledMappings.length }} 个单元)
            </n-button>
          </n-space>
        </n-tab-pane>

        <n-tab-pane name="compose" tab="来源环境快照 & Compose 参考">
          <n-space vertical :size="12">
            <n-space justify="space-between" align="center">
              <n-alert type="info" style="flex: 1;">
                以下为备份时自动抓取的源服务器容器运行参数（敏感环境变量已自动脱敏），可用于在新服务器快速重建相同容器：
              </n-alert>
              <n-space v-if="manifest?.compose_yaml">
                <n-button size="small" @click="copyCompose">一键复制 YAML</n-button>
                <n-button size="small" secondary @click="downloadCompose">下载 Compose</n-button>
              </n-space>
            </n-space>
            <pre class="code-block">{{ manifest?.compose_yaml || '该备份未包含容器快照' }}</pre>
          </n-space>
        </n-tab-pane>

        <n-tab-pane name="files" :tab="`归档文件浏览 (${manifest?.index?.length || 0})`">
          <n-input v-model:value="fileSearch" placeholder="搜索文件名或路径 (可单独提取下载单个配置文件)" size="small" style="margin-bottom: 10px;" />
          <n-data-table :columns="fileColumns" :data="filteredFiles" size="small" max-height="320" />
        </n-tab-pane>
      </n-tabs>
    </n-card>

    <n-card title="3. 本地覆盖前自动回滚快照" size="small">
      <template #header-extra>
        <n-button size="tiny" @click="loadRollbacks">刷新</n-button>
      </template>
      <n-data-table :columns="rollbackCols" :data="rollbacks" :bordered="false" size="small" max-height="200" />
    </n-card>

    <LogTerminalModal v-model:show="logModal.show" :task-key="logModal.taskKey" :title="logModal.title" />
  </n-space>
</template>

<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue'
import { NButton, NSpace, NTag, useDialog, useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import { api, formatBytes, formatTime, getToken } from '../api/client'
import LogTerminalModal from '../components/LogTerminalModal.vue'

const msg = useMessage()
const dialog = useDialog()

const storages = ref<any[]>([])
const selectedStorageId = ref<number | null>(null)
const remoteBackups = ref<any[]>([])
const filterServer = ref<string | null>(null)
const discovering = ref(false)

const uploadInput = ref<HTMLInputElement | null>(null)
const uploadPassphrase = ref('')
const uploading = ref(false)
const pendingEncryptedPath = ref('')

const selectedBackup = ref<any>(null)
const manifest = ref<any>(null)
const localContainers = ref<any[]>([])
const mappings = ref<any[]>([])
const rollbacks = ref<any[]>([])
const fileSearch = ref('')
const restoring = ref(false)

const restoreOpts = reactive({
  auto_stop_start: true,
  clean_target: false,
  rollback_snapshot: true,
  passphrase: '',
  totp_code: ''
})

const logModal = reactive({ show: false, taskKey: '', title: '' })

const storageOptions = computed(() => storages.value.map((s) => ({ label: s.name, value: s.id })))
const serverFilterOptions = computed(() => {
  const set = Array.from(new Set(remoteBackups.value.map((b) => b.server_id)))
  return set.map((s) => ({ label: s, value: s }))
})
const filteredRemoteBackups = computed(() =>
  filterServer.value ? remoteBackups.value.filter((b) => b.server_id === filterServer.value) : remoteBackups.value
)

const localContainerOptions = computed(() =>
  localContainers.value.map((c) => ({ label: `${c.name} (${c.image})`, value: c.name }))
)
const enabledMappings = computed(() => mappings.value.filter((m) => m.enabled))

const targetModeOptions = [
  { label: '写入容器持久化挂载', value: 'container_mount' },
  { label: '数据库热导入 (exec)', value: 'container_db' },
  { label: '恢复到宿主机路径', value: 'host_path' }
]

const filteredFiles = computed(() => {
  const idx = manifest.value?.index || []
  const q = fileSearch.value.trim().toLowerCase()
  const list = q ? idx.filter((f: any) => f.path.toLowerCase().includes(q)) : idx
  return list.slice(0, 300)
})

const remoteColumns: DataTableColumns<any> = [
  { title: '来源服务器', key: 'server_id', width: 130, render: (r) => h(NTag, { size: 'small', type: 'info' }, () => r.server_id) },
  { title: '项目', key: 'project_name', width: 150 },
  { title: '归档文件名', key: 'filename' },
  { title: '大小', key: 'size', width: 100, render: (r) => formatBytes(r.size) },
  { title: '时间', key: 'modified', width: 170, render: (r) => formatTime(r.modified) },
  {
    title: '操作',
    key: 'act',
    width: 160,
    render: (r) =>
      r.is_self_backup
        ? h(NButton, { size: 'tiny', type: 'warning', onClick: () => importSelfBackup(r) }, () => '恢复为本系统配置')
        : h(NButton, { size: 'tiny', type: 'primary', onClick: () => selectBackup(r) }, () => '选择并映射恢复')
  }
]

const fileColumns: DataTableColumns<any> = [
  { title: '内部路径', key: 'path' },
  { title: '大小', key: 'size', width: 100, render: (r) => (r.is_dir ? '目录' : formatBytes(r.size)) },
  {
    title: '提取',
    key: 'dl',
    width: 90,
    render: (r) =>
      !r.is_dir
        ? h(NButton, { size: 'tiny', onClick: () => downloadSingleFile(r.path) }, () => '下载')
        : null
  }
]

const rollbackCols: DataTableColumns<any> = [
  { title: '快照目录', key: 'name' },
  { title: '大小', key: 'size', width: 120, render: (r) => formatBytes(r.size) },
  { title: '创建时间', key: 'created_at', width: 180, render: (r) => formatTime(r.created_at) },
  {
    title: '操作',
    key: 'act',
    width: 100,
    render: (r) =>
      h(
        NButton,
        {
          size: 'tiny',
          type: 'error',
          secondary: true,
          onClick: async () => {
            await api(`/api/restore/rollbacks/${encodeURIComponent(r.name)}`, { method: 'DELETE' })
            msg.success('已清理回滚快照')
            loadRollbacks()
          }
        },
        () => '清理'
      )
  }
]

function getMountOptions(containerName: string) {
  const c = localContainers.value.find((item) => item.name === containerName)
  if (!c || !c.mounts) return []
  return c.mounts.map((m: any) => ({
    label: `${m.Destination} (${m.Type})`,
    value: m.Destination
  }))
}

function onPickContainer(mp: any, containerName: string) {
  const opts = getMountOptions(containerName)
  if (opts.length > 0 && !mp.target_mount_dest) {
    mp.target_mount_dest = opts[0].value
  }
}

async function refreshLocalContainers() {
  try {
    const dockerRes = await api<any>('/api/docker/resources')
    localContainers.value = dockerRes.containers || []
    msg.success(`已刷新本机容器 (${localContainers.value.length} 个)`)
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function discoverRemote() {
  if (!selectedStorageId.value) return
  discovering.value = true
  try {
    const [items, dockerRes] = await Promise.all([
      api<any[]>(`/api/restore/discover?storage_id=${selectedStorageId.value}`),
      api<any>('/api/docker/resources')
    ])
    remoteBackups.value = items
    localContainers.value = dockerRes.containers || []
  } catch (e: any) {
    msg.error(e.message)
  } finally {
    discovering.value = false
  }
}

function applyManifest(backupRow: any, man: any) {
  manifest.value = man
  selectedBackup.value = backupRow
  mappings.value = (man.units || []).map((u: any) => {
    const isDB = u.unit_type.startsWith('db_') && u.unit_type !== 'db_sqlite'
    const autoCtr = localContainers.value.find((c) => c.name === u.container_name)
    const wantDest = u.mounted_dests?.[0]
    let autoDest = ''
    if (autoCtr?.mounts?.length > 0) {
      const matched = wantDest ? autoCtr.mounts.find((m: any) => m.Destination === wantDest) : null
      autoDest = matched ? matched.Destination : autoCtr.mounts[0].Destination
    }
    return {
      enabled: true,
      unit_name: u.name,
      unit_type: u.unit_type,
      unit_archive_prefix: u.archive_prefix,
      target_mode: isDB ? 'container_db' : autoCtr ? 'container_mount' : 'host_path',
      target_container: autoCtr ? autoCtr.name : '',
      target_mount_dest: autoDest,
      target_host_path: u.source_path || '',
      db_name: u.db_name || '',
      db_user: u.db_user || '',
      db_pass: '',
      dump_filename: u.dump_filename || ''
    }
  })
}

async function selectBackup(row: any) {
  if (!row.manifest_path) {
    msg.warning('该备份缺少 manifest.json 元数据')
    return
  }
  try {
    const man = await api<any>(
      `/api/restore/manifest?storage_id=${selectedStorageId.value}&path=${encodeURIComponent(row.manifest_path)}`
    )
    applyManifest(row, man)
  } catch (e: any) {
    msg.error('读取元数据失败: ' + e.message)
  }
}

async function handleUploadArchive(ev: Event) {
  const file = (ev.target as HTMLInputElement).files?.[0]
  if (!file) return
  uploading.value = true
  pendingEncryptedPath.value = ''
  try {
    const fd = new FormData()
    fd.append('file', file)
    if (uploadPassphrase.value) fd.append('passphrase', uploadPassphrase.value)
    const res = await api<any>('/api/restore/upload', { method: 'POST', body: fd })
    if (res.needs_passphrase) {
      pendingEncryptedPath.value = res.local_archive_path
      msg.warning('该归档已加密，请在上方输入密码后点击“解密并解析清单”')
      return
    }
    restoreOpts.passphrase = uploadPassphrase.value
    applyManifest(
      {
        server_id: 'local-upload',
        project_name: res.manifest?.project_name || file.name,
        filename: res.filename,
        local_archive_path: res.local_archive_path
      },
      res.manifest
    )
    msg.success('本地归档解析完成')
  } catch (e: any) {
    msg.error('上传解析失败: ' + e.message)
  } finally {
    uploading.value = false
  }
}

async function retryInspectLocal() {
  if (!pendingEncryptedPath.value) return
  uploading.value = true
  try {
    const man = await api<any>('/api/restore/inspect-local', {
      method: 'POST',
      body: JSON.stringify({
        local_archive_path: pendingEncryptedPath.value,
        passphrase: uploadPassphrase.value
      })
    })
    restoreOpts.passphrase = uploadPassphrase.value
    applyManifest(
      {
        server_id: 'local-upload',
        project_name: man.project_name,
        filename: man.project_name,
        local_archive_path: pendingEncryptedPath.value
      },
      man
    )
    pendingEncryptedPath.value = ''
    msg.success('解密解析完成')
  } catch (e: any) {
    msg.error(e.message)
  } finally {
    uploading.value = false
  }
}

function downloadSingleFile(internalPath: string) {
  const qs = new URLSearchParams({
    internal_path: internalPath,
    passphrase: restoreOpts.passphrase || '',
    token: getToken()
  })
  if (selectedBackup.value?.local_archive_path) {
    qs.set('local_archive_path', selectedBackup.value.local_archive_path)
  } else {
    qs.set('storage_id', String(selectedStorageId.value || 0))
    qs.set('remote_path', selectedBackup.value.remote_path)
  }
  window.open(`/api/restore/download-file?${qs.toString()}`, '_blank')
}

async function copyCompose() {
  if (!manifest.value?.compose_yaml) return
  try {
    await navigator.clipboard.writeText(manifest.value.compose_yaml)
    msg.success('已复制 Compose YAML 到剪贴板')
  } catch {
    msg.warning('浏览器限制自动复制，请手动全选下方代码块')
  }
}

function downloadCompose() {
  if (!manifest.value?.compose_yaml) return
  const blob = new Blob([manifest.value.compose_yaml], { type: 'text/yaml;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = `${selectedBackup.value?.project_name || 'stack'}-docker-compose.yml`
  a.click()
  URL.revokeObjectURL(url)
}

function executeRestore() {
  if (enabledMappings.value.length === 0) {
    msg.warning('请至少勾选一个需要恢复的单元')
    return
  }
  dialog.warning({
    title: '确认执行数据恢复？',
    content: `将恢复选中的 ${enabledMappings.value.length} 个单元到目标容器或目录（若勾选清空目标目录则原有数据将被替换）。`,
    positiveText: '确认恢复',
    negativeText: '取消',
    onPositiveClick: async () => {
      restoring.value = true
      try {
        const res = await api<{ task_key: string }>('/api/restore/execute', {
          method: 'POST',
          body: JSON.stringify({
            storage_id: selectedBackup.value?.local_archive_path ? 0 : selectedStorageId.value,
            remote_path: selectedBackup.value?.remote_path || '',
            local_archive_path: selectedBackup.value?.local_archive_path || '',
            passphrase: restoreOpts.passphrase,
            auto_stop_start: restoreOpts.auto_stop_start,
            clean_target: restoreOpts.clean_target,
            rollback_snapshot: restoreOpts.rollback_snapshot,
            totp_code: restoreOpts.totp_code,
            mappings: enabledMappings.value
          })
        })
        logModal.taskKey = res.task_key
        logModal.title = `实时恢复日志 - ${selectedBackup.value.filename}`
        logModal.show = true
        setTimeout(loadRollbacks, 1500)
      } catch (e: any) {
        msg.error(e.message)
      } finally {
        restoring.value = false
      }
    }
  })
}

function importSelfBackup(row: any) {
  dialog.warning({
    title: '确认导入系统自身配置库？',
    content: `将从 ${row.remote_path} 恢复 DockVault 的项目配置、存储设置与统计数据库，覆盖当前配置！`,
    positiveText: '确认导入',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        const res = await api<{ message: string }>('/api/restore/self-import', {
          method: 'POST',
          body: JSON.stringify({ storage_id: selectedStorageId.value, remote_path: row.remote_path })
        })
        msg.success(res.message)
      } catch (e: any) {
        msg.error(e.message)
      }
    }
  })
}

async function loadRollbacks() {
  try {
    rollbacks.value = await api<any[]>('/api/restore/rollbacks')
  } catch {
    // ignore
  }
}

onMounted(async () => {
  const [stList, dockerRes] = await Promise.all([api<any[]>('/api/storages'), api<any>('/api/docker/resources')])
  storages.value = stList
  localContainers.value = dockerRes.containers || []
  const def = storages.value.find((s) => s.is_default) || storages.value[0]
  if (def) {
    selectedStorageId.value = def.id
    discoverRemote()
  }
  loadRollbacks()
})
</script>

<style scoped>
.label-sm {
  font-size: 11px;
  color: #64748b;
  margin-bottom: 4px;
}
.sub-txt {
  font-size: 12px;
  color: #64748b;
}
.code-block {
  background: #0f172a;
  color: #e2e8f0;
  padding: 14px;
  border-radius: 8px;
  font-size: 12px;
  overflow-x: auto;
  max-height: 360px;
}
</style>
