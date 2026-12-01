<template>
  <n-space vertical :size="16">
    <n-card title="备份项目管理" size="small">
      <template #header-extra>
        <n-button type="primary" size="small" @click="openEditor()">新建备份项目</n-button>
      </template>
      <n-data-table :columns="columns" :data="projects" :bordered="false" size="small" />
    </n-card>

    <!-- Project Editor Modal -->
    <n-modal v-model:show="showEditor" preset="card" :title="form.id ? '编辑备份项目' : '新建备份项目'" style="width: 920px; max-width: 96vw;">
      <n-tabs type="line" animated>
        <n-tab-pane name="basic" tab="基础与保留策略">
          <n-form label-placement="left" label-width="145">
            <n-grid :cols="2" :x-gap="16">
              <n-gi>
                <n-form-item label="项目名称">
                  <n-input v-model:value="form.name" placeholder="例如: wordpress-prod" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="启用定时任务">
                  <n-switch v-model:value="form.enabled" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="Cron 定时表达式">
                  <n-input-group>
                    <n-input v-model:value="form.cron_expr" placeholder="0 3 * * *" />
                    <n-dropdown :options="cronPresets" @select="(k: string) => (form.cron_expr = k)">
                      <n-button>常用模板</n-button>
                    </n-dropdown>
                  </n-input-group>
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="OpenList 存储目标">
                  <n-select v-model:value="form.storage_id" :options="storageOptions" placeholder="请选择存储目标" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="压缩格式">
                  <n-select v-model:value="form.compression" :options="compressionOptions" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="多容器协同模式">
                  <n-select v-model:value="form.orchestration_mode" :options="orchestrationOptions" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="远程保留份数 (轮替)">
                  <n-input-number v-model:value="form.retention_count" :min="0" style="width: 100%;" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="本地热缓存保留份数">
                  <n-input-number v-model:value="form.local_keep_count" :min="0" style="width: 100%;" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="AES-256 归档加密">
                  <n-switch v-model:value="form.encryption_enabled" />
                </n-form-item>
              </n-gi>
              <n-gi v-if="form.encryption_enabled">
                <n-form-item label="归档加密密码">
                  <n-input
                    v-model:value="form.encryption_pass"
                    type="password"
                    show-password-on="click"
                    :placeholder="form.has_encryption_pass ? '留空保持原密码' : '请牢记解密密码'"
                  />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="无变化跳过备份">
                  <n-switch v-model:value="form.skip_if_unchanged" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="上传限速 (KB/s)">
                  <n-input-number v-model:value="form.upload_rate_limit_kb" :min="0" placeholder="0 表示继承全局" style="width: 100%;" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="告警策略">
                  <n-select v-model:value="form.notify_policy" :options="notifyPolicyOptions" />
                </n-form-item>
              </n-gi>
              <n-gi>
                <n-form-item label="项目备注">
                  <n-input v-model:value="form.description" placeholder="可选说明" />
                </n-form-item>
              </n-gi>
            </n-grid>
            <n-form-item label="前置钩子 (Pre-Hook)">
              <n-input v-model:value="form.pre_hook_cmd" placeholder="可选，在 DockVault 容器内执行的 sh 命令" />
            </n-form-item>
            <n-form-item label="后置钩子 (Post-Hook)">
              <n-input v-model:value="form.post_hook_cmd" placeholder="可选，打包完成后在 DockVault 容器内执行的 sh 命令" />
            </n-form-item>
          </n-form>
        </n-tab-pane>

        <n-tab-pane name="units" :tab="`备份单元编排 (${form.units.length})`">
          <n-space style="margin-bottom: 12px;">
            <n-button type="primary" size="small" secondary @click="openDiscoverModal">从 Docker 自动发现添加</n-button>
            <n-button size="small" @click="addEmptyUnit('host_path')">+ 自定义文件夹</n-button>
            <n-button size="small" @click="addEmptyUnit('db_mysql')">+ 数据库热备</n-button>
          </n-space>

          <n-empty v-if="form.units.length === 0" description="请添加至少一个文件夹、Docker 卷或数据库单元" />

          <n-space vertical :size="10">
            <n-card v-for="(u, idx) in form.units" :key="idx" size="small" embedded>
              <template #header>
                <span>#{{ idx + 1 }} {{ u.name || '未命名单元' }}</span>
              </template>
              <template #header-extra>
                <n-button size="tiny" type="error" text @click="form.units.splice(idx, 1)">移除</n-button>
              </template>
              <n-grid :cols="3" :x-gap="10" :y-gap="8">
                <n-gi>
                  <n-input v-model:value="u.name" size="small" placeholder="单元名称 (如 app_uploads)" />
                </n-gi>
                <n-gi>
                  <n-select v-model:value="u.unit_type" size="small" :options="unitTypeOptions" />
                </n-gi>
                <n-gi>
                  <n-input-number v-model:value="u.stop_order" size="small" :min="0" placeholder="冷备停机顺序" style="width: 100%;">
                    <template #prefix>停机序:</template>
                  </n-input-number>
                </n-gi>
                <n-gi v-if="u.unit_type !== 'host_path' && u.unit_type !== 'docker_volume'">
                  <n-input v-model:value="u.container_name" size="small" placeholder="目标容器名 (如 mysql-db)" />
                </n-gi>
                <n-gi v-if="u.unit_type === 'host_path' || u.unit_type === 'docker_volume' || u.unit_type === 'db_sqlite'" :span="2">
                  <n-input-group>
                    <n-input
                      v-model:value="u.source_path"
                      size="small"
                      :placeholder="u.unit_type === 'docker_volume' ? 'Docker Volume 名称' : '路径 (如 /host/opt/app/data)'"
                    />
                    <n-button v-if="u.unit_type === 'host_path'" size="small" @click="openFsBrowser(idx)">浏览目录</n-button>
                  </n-input-group>
                </n-gi>
                <n-gi v-if="isDBUnit(u.unit_type)">
                  <n-input v-model:value="u.db_name" size="small" placeholder="库名 (留空或 * 导出全部)" />
                </n-gi>
                <n-gi v-if="isDBUnit(u.unit_type) && u.unit_type !== 'db_sqlite'">
                  <n-input v-model:value="u.db_user" size="small" placeholder="数据库用户名 (如 root/postgres)" />
                </n-gi>
                <n-gi v-if="isDBUnit(u.unit_type) && u.unit_type !== 'db_sqlite'">
                  <n-input v-model:value="u.db_pass" size="small" type="password" show-password-on="click" :placeholder="u.has_db_pass ? '留空保持原密码' : '数据库密码'" />
                </n-gi>
                <n-gi v-if="isDBUnit(u.unit_type) && u.unit_type !== 'db_sqlite'">
                  <n-input v-model:value="u.db_host" size="small" placeholder="数据库 Host (默认容器内 localhost)" />
                </n-gi>
                <n-gi v-if="isDBUnit(u.unit_type) && u.unit_type !== 'db_sqlite'">
                  <n-input-number v-model:value="u.db_port" size="small" :min="0" placeholder="端口 (0=默认)" style="width: 100%;" />
                </n-gi>
                <n-gi v-if="isDBUnit(u.unit_type) && u.unit_type !== 'db_sqlite'">
                  <n-input v-model:value="u.db_extra_args" size="small" placeholder="额外参数 (如 --single-transaction)" />
                </n-gi>
                <n-gi :span="3" v-if="!isDBUnit(u.unit_type)">
                  <n-input
                    v-model:value="u.exclude_patterns"
                    type="textarea"
                    :autosize="{ minRows: 1, maxRows: 3 }"
                    size="small"
                    placeholder="排除规则 (每行一条，支持通配符，例如: *.log / node_modules/ / cache/)"
                  />
                </n-gi>
              </n-grid>
            </n-card>
          </n-space>
        </n-tab-pane>
      </n-tabs>

      <template #footer>
        <n-space justify="end">
          <n-button @click="showEditor = false">取消</n-button>
          <n-button type="primary" @click="saveProject" :loading="saving">保存项目</n-button>
        </n-space>
      </template>
    </n-modal>

    <!-- Docker Discovery Modal -->
    <n-modal v-model:show="discover.show" preset="card" title="从宿主机 Docker 自动发现容器与持久化卷" style="width: 840px; max-width: 95vw;">
      <n-alert v-if="!discover.dockerOk" type="warning" style="margin-bottom: 12px;">
        未能连接到 Docker Daemon ({{ discover.error || '请检查是否挂载 /var/run/docker.sock' }})
      </n-alert>
      <div v-if="composeStacks.length > 0" style="margin-bottom: 12px;">
        <n-space align="center" wrap>
          <span style="font-size: 12px; color: #64748b;">Compose 栈一键整组导入：</span>
          <n-button v-for="stack in composeStacks" :key="stack.name" size="tiny" type="primary" dashed @click="importComposeStack(stack.name)">
            + {{ stack.name }} ({{ stack.count }} 个容器)
          </n-button>
        </n-space>
      </div>
      <n-tabs type="segment" size="small">
        <n-tab-pane name="containers" :tab="`容器列表 (${discover.containers.length})`">
          <n-data-table :columns="discoverContainerCols" :data="discover.containers" size="small" max-height="360" />
        </n-tab-pane>
        <n-tab-pane name="volumes" :tab="`Docker 命名卷 (${discover.volumes.length})`">
          <n-data-table :columns="discoverVolumeCols" :data="discover.volumes" size="small" max-height="360" />
        </n-tab-pane>
      </n-tabs>
    </n-modal>

    <!-- Host/Container Directory Browser Modal -->
    <n-modal v-model:show="fsBrowser.show" preset="card" :title="`选择目录 - ${fsBrowser.path}`" style="width: 640px; max-width: 95vw;">
      <n-space style="margin-bottom: 10px;" wrap>
        <n-button size="tiny" @click="loadFsPath(fsBrowser.parent)">返回上级</n-button>
        <n-button v-for="root in fsBrowser.quickRoots" :key="root" size="tiny" secondary @click="loadFsPath(root)">{{ root }}</n-button>
        <n-button size="tiny" type="primary" @click="pickCurrentFsPath">选用当前目录</n-button>
      </n-space>
      <n-list bordered size="small" style="max-height: 320px; overflow-y: auto;">
        <n-list-item v-for="entry in fsBrowser.entries" :key="entry.path">
          <n-space justify="space-between" align="center" style="width: 100%;">
            <n-button v-if="entry.is_dir" text type="primary" @click="loadFsPath(entry.path)">📁 {{ entry.name }}</n-button>
            <span v-else style="color: #64748b;">📄 {{ entry.name }}</span>
            <n-button v-if="entry.is_dir" size="tiny" secondary @click="pickFsPath(entry.path)">选择</n-button>
          </n-space>
        </n-list-item>
      </n-list>
    </n-modal>

    <!-- Project Backup History Modal -->
    <n-modal v-model:show="historyModal.show" preset="card" :title="`备份历史记录 - ${historyModal.projectName}`" style="width: 880px; max-width: 96vw;">
      <n-data-table :columns="historyCols" :data="historyModal.records" size="small" max-height="400" />
    </n-modal>

    <!-- Preflight Result Modal -->
    <n-modal v-model:show="preflight.show" preset="card" title="备份前健康预检结果" style="width: 560px; max-width: 95vw;">
      <n-alert :type="preflight.ok ? 'success' : 'error'" :title="preflight.ok ? '全部检查项通过' : '发现潜在问题，建议修复后再定时运行'" style="margin-bottom: 12px;" />
      <n-list bordered size="small">
        <n-list-item v-for="(c, i) in preflight.checks" :key="'ok-' + i">✅ {{ c }}</n-list-item>
        <n-list-item v-for="(e, i) in preflight.errors" :key="'err-' + i">❌ {{ e }}</n-list-item>
      </n-list>
    </n-modal>

    <LogTerminalModal v-model:show="logModal.show" :task-key="logModal.taskKey" :title="logModal.title" :initial-text="logModal.initialText" />
  </n-space>
</template>

<script setup lang="ts">
import { computed, h, onMounted, reactive, ref } from 'vue'
import { NButton, NSpace, NTag, NTooltip, useDialog, useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import { api, formatBytes, formatDuration, formatTime, getToken } from '../api/client'
import LogTerminalModal from '../components/LogTerminalModal.vue'

const msg = useMessage()
const dialog = useDialog()
const projects = ref<any[]>([])
const storages = ref<any[]>([])
const showEditor = ref(false)
const saving = ref(false)

const logModal = reactive({ show: false, taskKey: '', title: '', initialText: '' })
const preflight = reactive({ show: false, ok: true, checks: [] as string[], errors: [] as string[] })
const discover = reactive({ show: false, dockerOk: true, error: '', containers: [] as any[], volumes: [] as any[] })
const fsBrowser = reactive({
  show: false,
  targetUnitIdx: -1,
  path: '/host',
  parent: '/',
  quickRoots: [] as string[],
  entries: [] as any[]
})
const historyModal = reactive({ show: false, projectId: 0, projectName: '', records: [] as any[] })

const cronPresets = [
  { label: '每天凌晨 03:00 (0 3 * * *)', key: '0 3 * * *' },
  { label: '每 6 小时 (0 */6 * * *)', key: '0 */6 * * *' },
  { label: '每小时整点 (0 * * * *)', key: '0 * * * *' },
  { label: '每周日凌晨 02:00 (0 2 * * 0)', key: '0 2 * * 0' }
]
const compressionOptions = [
  { label: 'Zstandard (.tar.zst) 推荐', value: 'zstd' },
  { label: 'Gzip (.tar.gz) 通用', value: 'gzip' }
]
const orchestrationOptions = [
  { label: '热备模式 (不停机 + DB逻辑导出)', value: 'hot' },
  { label: '协同冷备 (按序停容器 -> 打包 -> 逆序启动)', value: 'cold_stop' },
  { label: '暂停冻结 (docker pause -> 打包 -> unpause)', value: 'pause' }
]
const notifyPolicyOptions = [
  { label: '仅失败告警 (推荐)', value: 'fail_only' },
  { label: '每次都通知', value: 'always' },
  { label: '不通知', value: 'none' }
]
const unitTypeOptions = [
  { label: '宿主机自定义目录', value: 'host_path' },
  { label: 'Docker 命名卷 (Volume)', value: 'docker_volume' },
  { label: '容器全部持久化挂载', value: 'container_mounts' },
  { label: 'MySQL / MariaDB 热备', value: 'db_mysql' },
  { label: 'PostgreSQL 热备', value: 'db_postgres' },
  { label: 'Redis / Valkey 热备', value: 'db_redis' },
  { label: 'MongoDB 热备', value: 'db_mongo' },
  { label: 'SQLite 在线快照', value: 'db_sqlite' }
]

const storageOptions = computed(() => storages.value.map((s) => ({ label: `${s.name} (${s.type})`, value: s.id })))
const composeStacks = computed(() => {
  const counts: Record<string, number> = {}
  for (const c of discover.containers) {
    if (c.compose_project) counts[c.compose_project] = (counts[c.compose_project] || 0) + 1
  }
  return Object.entries(counts).map(([name, count]) => ({ name, count }))
})

const form = reactive<any>({
  id: 0,
  name: '',
  description: '',
  enabled: true,
  cron_expr: '0 3 * * *',
  storage_id: null,
  compression: 'zstd',
  encryption_enabled: false,
  encryption_pass: '',
  has_encryption_pass: false,
  orchestration_mode: 'hot',
  retention_count: 10,
  local_keep_count: 0,
  skip_if_unchanged: false,
  upload_rate_limit_kb: 0,
  pre_hook_cmd: '',
  post_hook_cmd: '',
  notify_policy: 'fail_only',
  units: [] as any[]
})

const isDBUnit = (t: string) => t.startsWith('db_')

const columns: DataTableColumns<any> = [
  {
    title: '项目名称',
    key: 'name',
    render: (r) => h(NSpace, { size: 6 }, () => [r.name, h(NTag, { size: 'tiny', type: r.enabled ? 'success' : 'default' }, () => (r.enabled ? '启用' : '停用'))])
  },
  { title: 'Cron', key: 'cron_expr', width: 110 },
  { title: '存储目标', key: 'storage_name', width: 130 },
  { title: '保留策略', key: 'retention_count', width: 105, render: (r) => (r.retention_count > 0 ? `最新 ${r.retention_count} 份` : '永久保留') },
  {
    title: '最近状态',
    key: 'last_status',
    width: 95,
    render: (r) => {
      if (!r.last_status) return '-'
      const t = r.last_status === 'success' ? 'success' : r.last_status === 'failed' ? 'error' : 'info'
      return h(NTag, { type: t, size: 'small' }, () => r.last_status)
    }
  },
  { title: '下次运行', key: 'next_run_at', render: (r) => formatTime(r.next_run_at) },
  {
    title: '操作',
    key: 'actions',
    width: 330,
    render: (r) =>
      h(NSpace, { size: 5 }, () => [
        h(NButton, { size: 'tiny', type: 'primary', onClick: () => runNow(r) }, () => '立即备份'),
        h(NButton, { size: 'tiny', secondary: true, onClick: () => runPreflight(r.id) }, () => '预检'),
        h(NButton, { size: 'tiny', secondary: true, onClick: () => openHistory(r) }, () => '历史'),
        h(NButton, { size: 'tiny', onClick: () => openEditor(r) }, () => '编辑'),
        h(NButton, { size: 'tiny', type: 'error', secondary: true, onClick: () => deleteProject(r.id) }, () => '删除')
      ])
  }
]

const historyCols: DataTableColumns<any> = [
  { title: 'ID', key: 'id', width: 60 },
  {
    title: '状态',
    key: 'status',
    width: 85,
    render: (r) => {
      const m: Record<string, any> = { success: 'success', failed: 'error', running: 'warning', skipped: 'default' }
      return h(NTag, { type: m[r.status] || 'default', size: 'tiny' }, () => (r.pruned ? `${r.status}(已轮替)` : r.status))
    }
  },
  { title: '原始 / 归档', key: 'archive_size', render: (r) => `${formatBytes(r.original_size)} / ${formatBytes(r.archive_size)}` },
  { title: '耗时', key: 'duration_ms', width: 80, render: (r) => formatDuration(r.duration_ms) },
  { title: '开始时间', key: 'started_at', width: 165, render: (r) => formatTime(r.started_at) },
  {
    title: '操作',
    key: 'act',
    width: 220,
    render: (r) =>
      h(NSpace, { size: 4 }, () => [
        h(
          NButton,
          {
            size: 'tiny',
            onClick: () => {
              logModal.taskKey = r.status === 'running' ? `backup-${r.id}` : ''
              logModal.title = `日志 - ${historyModal.projectName} (#${r.id})`
              logModal.initialText = r.log_summary || r.error_message || ''
              logModal.show = true
            }
          },
          () => '日志'
        ),
        r.status === 'success' && !r.pruned
          ? h(
              NButton,
              {
                size: 'tiny',
                type: 'primary',
                secondary: true,
                onClick: () => window.open(`/api/records/${r.id}/download?token=${encodeURIComponent(getToken())}`, '_blank')
              },
              () => '下载'
            )
          : null,
        r.status === 'success' && !r.pruned
          ? h(
              NButton,
              {
                size: 'tiny',
                type: r.verified ? 'success' : 'default',
                onClick: () => verifyHistoryRecord(r.id)
              },
              () => (r.verified ? '已校验' : '校验')
            )
          : null,
        h(NButton, { size: 'tiny', type: 'error', text: true, onClick: () => deleteHistoryRecord(r) }, () => '删除')
      ])
  }
]

const discoverContainerCols: DataTableColumns<any> = [
  {
    title: '容器名',
    key: 'name',
    render: (r) => {
      if (!r.unmapped_mounts || r.unmapped_mounts.length === 0) return r.name
      return h(NSpace, { size: 4, align: 'center' }, () => [
        r.name,
        h(
          NTooltip,
          {},
          {
            trigger: () => h(NTag, { type: 'warning', size: 'tiny' }, () => '未映射挂载'),
            default: () => `以下宿主机路径未映射进 DockVault 容器：${r.unmapped_mounts.join(', ')}`
          }
        )
      ])
    }
  },
  { title: 'Compose 栈', key: 'compose_project', render: (r) => r.compose_project || '-' },
  { title: '镜像', key: 'image', ellipsis: { tooltip: true } },
  { title: '识别类型', key: 'detected_db_type', width: 105, render: (r) => (r.detected_db_type ? h(NTag, { type: 'info', size: 'tiny' }, () => r.detected_db_type) : '应用容器') },
  {
    title: '导入',
    key: 'add',
    width: 170,
    render: (r) =>
      h(NSpace, { size: 4 }, () => [
        h(
          NButton,
          { size: 'tiny', type: 'primary', secondary: true, onClick: () => importContainer(r, false) },
          () => '导入挂载'
        ),
        r.detected_db_type
          ? h(NButton, { size: 'tiny', type: 'info', onClick: () => importContainer(r, true) }, () => '导入DB热备')
          : null
      ])
  }
]

const discoverVolumeCols: DataTableColumns<any> = [
  { title: '卷名称', key: 'Name' },
  { title: '宿主机路径', key: 'Mountpoint', ellipsis: { tooltip: true } },
  {
    title: '操作',
    key: 'add',
    width: 100,
    render: (r) =>
      h(
        NButton,
        {
          size: 'tiny',
          type: 'primary',
          secondary: true,
          onClick: () => {
            form.units.push({
              name: r.Name,
              unit_type: 'docker_volume',
              source_path: r.Name,
              stop_order: form.units.length + 1
            })
            msg.success(`已添加 Docker 卷 ${r.Name}`)
          }
        },
        () => '添加到项目'
      )
  }
]

function importContainer(ctr: any, asDB: boolean) {
  if (asDB && ctr.detected_db_type) {
    form.units.push({
      name: `${ctr.name}-db`,
      unit_type: ctr.detected_db_type,
      container_name: ctr.name,
      container_id: ctr.id,
      db_user: ctr.detected_db_type === 'db_postgres' ? 'postgres' : 'root',
      db_port: 0,
      stop_order: form.units.length + 1
    })
    msg.success(`已添加数据库热备单元: ${ctr.name}`)
  } else {
    form.units.push({
      name: `${ctr.name}-mounts`,
      unit_type: 'container_mounts',
      container_name: ctr.name,
      container_id: ctr.id,
      db_port: 0,
      stop_order: form.units.length + 1
    })
    msg.success(`已添加容器挂载单元: ${ctr.name}`)
  }
}

function importComposeStack(stackName: string) {
  const members = discover.containers.filter((c) => c.compose_project === stackName)
  // Add app containers first (lower stop_order stops apps before DBs), DB hot dumps alongside
  const apps = members.filter((c) => !c.detected_db_type)
  const dbs = members.filter((c) => c.detected_db_type)
  for (const a of apps) importContainer(a, false)
  for (const d of dbs) importContainer(d, true)
  if (!form.name) form.name = stackName
  msg.success(`已整组导入 Compose 栈 ${stackName} (${members.length} 个容器)`)
}

async function openDiscoverModal() {
  discover.show = true
  try {
    const res = await api<any>('/api/docker/resources')
    discover.dockerOk = res.docker_ok
    discover.error = res.error || ''
    discover.containers = res.containers || []
    discover.volumes = res.volumes || []
  } catch (e: any) {
    discover.dockerOk = false
    discover.error = e.message
  }
}

async function openFsBrowser(unitIdx: number) {
  fsBrowser.targetUnitIdx = unitIdx
  const initial = form.units[unitIdx]?.source_path || ''
  fsBrowser.show = true
  await loadFsPath(initial)
}

async function loadFsPath(target: string) {
  try {
    const res = await api<any>(`/api/docker/fs?path=${encodeURIComponent(target || '')}`)
    fsBrowser.path = res.path
    fsBrowser.parent = res.parent
    fsBrowser.quickRoots = res.quick_roots || []
    fsBrowser.entries = res.entries || []
  } catch (e: any) {
    if (target) {
      await loadFsPath('')
    } else {
      msg.error(e.message)
    }
  }
}

function pickFsPath(p: string) {
  if (fsBrowser.targetUnitIdx >= 0 && form.units[fsBrowser.targetUnitIdx]) {
    form.units[fsBrowser.targetUnitIdx].source_path = p
  }
  fsBrowser.show = false
}

function pickCurrentFsPath() {
  pickFsPath(fsBrowser.path)
}

async function openHistory(p: any) {
  historyModal.projectId = p.id
  historyModal.projectName = p.name
  historyModal.records = await api<any[]>(`/api/projects/${p.id}/records`)
  historyModal.show = true
}

async function verifyHistoryRecord(id: number) {
  try {
    msg.loading('正在校验完整性...')
    const res = await api<any>(`/api/records/${id}/verify`, { method: 'POST', body: JSON.stringify({}) })
    msg.success(`校验通过 (${res.entry_count} 条目)`)
    historyModal.records = await api<any[]>(`/api/projects/${historyModal.projectId}/records`)
  } catch (e: any) {
    msg.error(e.message)
  }
}

function deleteHistoryRecord(r: any) {
  dialog.warning({
    title: '删除备份',
    content: `确认删除 #${r.id} 及其远程归档文件吗？`,
    positiveText: '确认删除',
    negativeText: '取消',
    onPositiveClick: async () => {
      await api(`/api/records/${r.id}?delete_remote=1`, { method: 'DELETE' })
      msg.success('已删除')
      historyModal.records = await api<any[]>(`/api/projects/${historyModal.projectId}/records`)
    }
  })
}

function addEmptyUnit(type: string) {
  form.units.push({
    name: '',
    unit_type: type,
    source_path: '',
    container_name: '',
    exclude_patterns: '',
    db_name: '',
    db_user: type === 'db_postgres' ? 'postgres' : 'root',
    db_pass: '',
    db_host: '',
    db_port: 0,
    db_extra_args: '',
    stop_order: form.units.length + 1
  })
}

function openEditor(item?: any) {
  if (item) {
    Object.assign(form, {
      ...item,
      encryption_pass: '',
      units: (item.units || []).map((u: any) => ({ ...u, db_pass: '' }))
    })
  } else {
    const defStorage = storages.value.find((s) => s.is_default) || storages.value[0]
    Object.assign(form, {
      id: 0,
      name: '',
      description: '',
      enabled: true,
      cron_expr: '0 3 * * *',
      storage_id: defStorage?.id || null,
      compression: 'zstd',
      encryption_enabled: false,
      encryption_pass: '',
      has_encryption_pass: false,
      orchestration_mode: 'hot',
      retention_count: 10,
      local_keep_count: 0,
      skip_if_unchanged: false,
      upload_rate_limit_kb: 0,
      pre_hook_cmd: '',
      post_hook_cmd: '',
      notify_policy: 'fail_only',
      units: []
    })
  }
  showEditor.value = true
}

async function saveProject() {
  if (!form.storage_id) {
    msg.warning('请先配置并选择一个存储目标')
    return
  }
  saving.value = true
  try {
    if (form.id) {
      await api(`/api/projects/${form.id}`, { method: 'PUT', body: JSON.stringify(form) })
    } else {
      await api('/api/projects', { method: 'POST', body: JSON.stringify(form) })
    }
    msg.success('项目保存成功')
    showEditor.value = false
    loadAll()
  } catch (e: any) {
    msg.error(e.message)
  } finally {
    saving.value = false
  }
}

async function runNow(p: any) {
  try {
    const res = await api<{ task_key: string }>(`/api/projects/${p.id}/run`, { method: 'POST' })
    logModal.initialText = ''
    logModal.taskKey = res.task_key
    logModal.title = `实时备份日志 - ${p.name}`
    logModal.show = true
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function runPreflight(id: number) {
  try {
    const res = await api<any>(`/api/projects/${id}/preflight`, { method: 'POST' })
    preflight.ok = res.ok
    preflight.checks = res.checks || []
    preflight.errors = res.errors || []
    preflight.show = true
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function deleteProject(id: number) {
  try {
    await api(`/api/projects/${id}`, { method: 'DELETE' })
    msg.success('已删除项目')
    loadAll()
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function loadAll() {
  const [pList, sList] = await Promise.all([api<any[]>('/api/projects'), api<any[]>('/api/storages')])
  projects.value = pList
  storages.value = sList
}

onMounted(loadAll)
</script>
