<template>
  <n-space vertical :size="16">
    <n-card title="1. 从 OpenList 发现可恢复备份（支持跨服务器来源浏览）" size="small">
      <n-space align="center" style="margin-bottom: 12px;">
        <n-select v-model:value="selectedStorageId" :options="storageOptions" placeholder="选择存储目标" style="width: 240px;" />
        <n-select v-model:value="filterServer" :options="serverFilterOptions" placeholder="来源服务器" style="width: 180px;" clearable />
        <n-button type="primary" @click="discoverRemote" :loading="discovering">扫描远程备份</n-button>
      </n-space>
      <n-data-table :columns="remoteColumns" :data="filteredRemoteBackups" :bordered="false" size="small" max-height="260" />
    </n-card>

    <n-card v-if="selectedBackup" :title="`2. 备份档案详情: ${selectedBackup.server_id} / ${selectedBackup.project_name} / ${selectedBackup.filename}`" size="small">
      <n-tabs type="line">
        <n-tab-pane name="mapping" tab="选择新容器并映射恢复">
          <n-alert type="info" style="margin-bottom: 12px;">
            在新服务器部署好容器后，下方可选择本机容器与目标挂载点（或数据库热导入）。系统会在写入挂载卷前自动停止容器并在恢复后拉起。
          </n-alert>

          <n-space vertical :size="10">
            <n-card v-for="(mp, idx) in mappings" :key="idx" size="small" embedded>
              <n-grid :cols="4" :x-gap="10" :y-gap="8" align="center">
                <n-gi>
                  <div class="label-sm">备份源单元</div>
                  <strong>{{ mp.unit_name }}</strong>
                  <div class="sub-txt">{{ mp.unit_type }} ({{ mp.unit_archive_prefix }})</div>
                </n-gi>
                <n-gi>
                  <div class="label-sm">恢复方式</div>
                  <n-select v-model:value="mp.target_mode" size="small" :options="targetModeOptions" />
                </n-gi>
                <n-gi v-if="mp.target_mode !== 'host_path'">
                  <div class="label-sm">选择本机目标容器</div>
                  <n-select
                    v-model:value="mp.target_container"
                    size="small"
                    :options="localContainerOptions"
                    placeholder="选择新部署的容器"
                    filterable
                    @update:value="(val: string) => onPickContainer(mp, val)"
                  />
                </n-gi>
                <n-gi v-if="mp.target_mode === 'container_mount'">
                  <div class="label-sm">容器内目标挂载点</div>
                  <n-select
                    v-model:value="mp.target_mount_dest"
                    size="small"
                    :options="getMountOptions(mp.target_container)"
                    placeholder="选择持久化挂载路径"
                  />
                </n-gi>
                <n-gi v-if="mp.target_mode === 'host_path'" :span="2">
                  <div class="label-sm">宿主机目标目录</div>
                  <n-input v-model:value="mp.target_host_path" size="small" placeholder="/opt/restored_data" />
                </n-gi>
                <n-gi v-if="mp.target_mode === 'container_db'">
                  <div class="label-sm">导入账号 / 密码 / 库名</div>
                  <n-space size="small">
                    <n-input v-model:value="mp.db_user" size="small" placeholder="User" style="width: 90px;" />
                    <n-input v-model:value="mp.db_pass" size="small" type="password" placeholder="Pass" style="width: 100px;" />
                    <n-input v-model:value="mp.db_name" size="small" placeholder="DB" style="width: 90px;" />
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
            <n-button type="error" @click="executeRestore" :loading="restoring">执行恢复到目标容器</n-button>
          </n-space>
        </n-tab-pane>

        <n-tab-pane name="compose" tab="来源环境快照 & Compose 参考">
          <n-space vertical :size="12">
            <n-alert type="info">
              以下为备份时自动抓取的源服务器容器运行参数（敏感环境变量已自动脱敏），可用于在新服务器快速重建相同容器：
            </n-alert>
            <pre class="code-block">{{ manifest?.compose_yaml || '该备份未包含容器快照' }}</pre>
          </n-space>
        </n-tab-pane>

        <n-tab-pane name="files" :tab="`归档文件浏览 (${manifest?.index?.length || 0})`">
          <n-input v-model:value="fileSearch" placeholder="搜索文件名或路径 (可单独提取下载单个配置文件)" size="small" style="margin-bottom: 10px;" />
          <n-data-table :columns="fileColumns" :data="filteredFiles" size="small" max-height="320" />
        </n-tab-pane>
      </n-tabs>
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

const selectedBackup = ref<any>(null)
const manifest = ref<any>(null)
const localContainers = ref<any[]>([])
const mappings = ref<any[]>([])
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
        ? h(
            NButton,
            {
              size: 'tiny',
              onClick: () => downloadSingleFile(r.path)
            },
            () => '下载'
          )
        : null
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

async function selectBackup(row: any) {
  selectedBackup.value = row
  if (!row.manifest_path) {
    msg.warning('该备份缺少 manifest.json 元数据')
    return
  }
  try {
    const man = await api<any>(
      `/api/restore/manifest?storage_id=${selectedStorageId.value}&path=${encodeURIComponent(row.manifest_path)}`
    )
    manifest.value = man
    mappings.value = (man.units || []).map((u: any) => {
      const isDB = u.unit_type.startsWith('db_') && u.unit_type !== 'db_sqlite'
      const autoCtr = localContainers.value.find((c) => c.name === u.container_name)
      let autoDest = ''
      if (autoCtr?.mounts?.length > 0) {
        autoDest = autoCtr.mounts[0].Destination
      }
      return {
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
  } catch (e: any) {
    msg.error('读取元数据失败: ' + e.message)
  }
}

function downloadSingleFile(internalPath: string) {
  const url = `/api/restore/download-file?storage_id=${selectedStorageId.value}&remote_path=${encodeURIComponent(
    selectedBackup.value.remote_path
  )}&internal_path=${encodeURIComponent(internalPath)}&passphrase=${encodeURIComponent(
    restoreOpts.passphrase
  )}&token=${encodeURIComponent(getToken())}`
  window.open(url, '_blank')
}

function executeRestore() {
  dialog.warning({
    title: '确认执行数据恢复？',
    content: '将把备份数据写入选中的目标容器或目录（若勾选清空目标目录则原有数据将被替换）。建议确认映射关系无误后继续。',
    positiveText: '确认恢复',
    negativeText: '取消',
    onPositiveClick: async () => {
      restoring.value = true
      try {
        const res = await api<{ task_key: string }>('/api/restore/execute', {
          method: 'POST',
          body: JSON.stringify({
            storage_id: selectedStorageId.value,
            remote_path: selectedBackup.value.remote_path,
            passphrase: restoreOpts.passphrase,
            auto_stop_start: restoreOpts.auto_stop_start,
            clean_target: restoreOpts.clean_target,
            rollback_snapshot: restoreOpts.rollback_snapshot,
            totp_code: restoreOpts.totp_code,
            mappings: mappings.value
          })
        })
        logModal.taskKey = res.task_key
        logModal.title = `实时恢复日志 - ${selectedBackup.value.filename}`
        logModal.show = true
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

onMounted(async () => {
  storages.value = await api('/api/storages')
  const def = storages.value.find((s) => s.is_default) || storages.value[0]
  if (def) {
    selectedStorageId.value = def.id
    discoverRemote()
  }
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
