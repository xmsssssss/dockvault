<template>
  <n-space vertical :size="18">
    <n-grid :cols="4" :x-gap="14" :y-gap="14" responsive="screen" item-responsive>
      <n-gi span="4 m:2 l:1">
        <n-card size="small">
          <n-statistic label="备份项目数" :value="summary.project_count">
            <template #suffix><span class="sub-stat">/ {{ summary.enabled_project_count }} 启用</span></template>
          </n-statistic>
        </n-card>
      </n-gi>
      <n-gi span="4 m:2 l:1">
        <n-card size="small">
          <n-statistic label="近 24 小时执行" :value="summary.success_24h">
            <template #suffix>
              <span class="sub-stat">成功 / <span :style="{ color: summary.failed_24h > 0 ? '#dc2626' : '#64748b' }">{{ summary.failed_24h }} 失败</span></span>
            </template>
          </n-statistic>
        </n-card>
      </n-gi>
      <n-gi span="4 m:2 l:1">
        <n-card size="small">
          <n-statistic label="当前远程有效占用" :value="formatBytes(summary.active_remote_bytes)">
            <template #suffix><span class="sub-stat">原始 {{ formatBytes(summary.total_original_bytes) }}</span></template>
          </n-statistic>
        </n-card>
      </n-gi>
      <n-gi span="4 m:2 l:1">
        <n-card size="small">
          <div class="health-box">
            <div class="health-label">引擎运行状态</div>
            <n-space align="center" style="margin-top: 8px;">
              <n-tag :type="summary.docker_ok ? 'success' : 'warning'" size="small">
                Docker: {{ summary.docker_ok ? '已连接' : '未连接' }}
              </n-tag>
              <n-tag type="info" size="small">
                临时可用: {{ summary.free_disk_mb >= 0 ? (summary.free_disk_mb / 1024).toFixed(1) + ' GiB' : '-' }}
              </n-tag>
            </n-space>
          </div>
        </n-card>
      </n-gi>
    </n-grid>

    <n-card title="各项目备份统计" size="small">
      <template #header-extra>
        <n-button size="small" @click="loadData">刷新数据</n-button>
      </template>
      <n-data-table :columns="statColumns" :data="projectStats" :bordered="false" size="small" />
    </n-card>

    <n-card title="近 30 天备份趋势 (体积 & 次数)" size="small">
      <template #header-extra>
        <n-select
          v-model:value="trendProjectId"
          :options="projectFilterOptions"
          style="width: 200px;"
          size="small"
          @update:value="loadData"
        />
      </template>
      <div ref="chartRef" style="width: 100%; height: 280px;"></div>
    </n-card>

    <n-card title="最近备份记录" size="small">
      <n-data-table :columns="recordColumns" :data="recentRecords" :bordered="false" size="small" />
    </n-card>

    <LogTerminalModal
      v-model:show="logModal.show"
      :task-key="logModal.taskKey"
      :title="logModal.title"
      :initial-text="logModal.initialText"
    />
  </n-space>
</template>

<script setup lang="ts">
import { computed, h, nextTick, onMounted, onUnmounted, reactive, ref } from 'vue'
import { NButton, NSpace, NTag, useDialog, useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import * as echarts from 'echarts'
import { api, formatBytes, formatDuration, formatTime, getToken } from '../api/client'
import LogTerminalModal from '../components/LogTerminalModal.vue'

const msg = useMessage()
const dialog = useDialog()
const chartRef = ref<HTMLElement | null>(null)
let chartInst: echarts.ECharts | null = null

const trendProjectId = ref<number>(0)
const summary = reactive<any>({
  server_id: '',
  docker_ok: false,
  free_disk_mb: -1,
  project_count: 0,
  enabled_project_count: 0,
  total_backups: 0,
  success_24h: 0,
  failed_24h: 0,
  active_remote_bytes: 0,
  total_original_bytes: 0,
  total_archive_bytes: 0
})
const projectStats = ref<any[]>([])
const trends = ref<any[]>([])
const recentRecords = ref<any[]>([])

const logModal = reactive({
  show: false,
  taskKey: '',
  title: '',
  initialText: ''
})

const projectFilterOptions = computed(() => [
  { label: '全部项目汇总', value: 0 },
  ...projectStats.value.map((p) => ({ label: p.project_name, value: p.project_id }))
])

const statColumns: DataTableColumns<any> = [
  { title: '项目名称', key: 'project_name' },
  {
    title: '协同模式',
    key: 'orchestration_mode',
    render: (r) => {
      const labels: Record<string, string> = { hot: '热备', cold_stop: '停机冷备', pause: '暂停冻结' }
      return h(NTag, { size: 'small', bordered: false }, () => labels[r.orchestration_mode] || r.orchestration_mode)
    }
  },
  { title: '执行次数 (成/败/跳)', key: 'total_runs', render: (r) => `${r.total_runs} (${r.success_count}/${r.failed_count}/${r.skipped_count})` },
  { title: '成功率', key: 'success_rate', render: (r) => `${(r.success_rate || 0).toFixed(1)}%` },
  { title: '平均耗时', key: 'avg_duration_ms', render: (r) => formatDuration(r.avg_duration_ms) },
  { title: '压缩节省', key: 'compression_saving_pct', render: (r) => `${(r.compression_saving_pct || 0).toFixed(1)}%` },
  { title: '有效远程占用 (保留数)', key: 'active_remote_bytes', render: (r) => `${formatBytes(r.active_remote_bytes)} (${r.active_backup_count}/${r.retention_count || '∞'})` },
  {
    title: '最近状态',
    key: 'last_status',
    render: (r) => {
      if (!r.last_status) return '-'
      const t = r.last_status === 'success' ? 'success' : r.last_status === 'failed' ? 'error' : 'info'
      return h(NTag, { type: t, size: 'small' }, () => r.last_status)
    }
  },
  { title: '下次执行', key: 'next_run_at', render: (r) => formatTime(r.next_run_at) }
]

const recordColumns: DataTableColumns<any> = [
  { title: '项目', key: 'project_name' },
  { title: '触发', key: 'trigger_type', width: 70 },
  {
    title: '状态',
    key: 'status',
    width: 90,
    render: (r) => {
      const map: Record<string, any> = { success: 'success', failed: 'error', running: 'warning', skipped: 'default' }
      return h(NTag, { type: map[r.status] || 'default', size: 'small' }, () => r.status)
    }
  },
  { title: '原始 / 归档', key: 'archive_size', render: (r) => `${formatBytes(r.original_size)} / ${formatBytes(r.archive_size)}` },
  { title: '耗时', key: 'duration_ms', width: 90, render: (r) => formatDuration(r.duration_ms) },
  { title: '开始时间', key: 'started_at', render: (r) => formatTime(r.started_at) },
  {
    title: '操作',
    key: 'actions',
    width: 260,
    render: (r) =>
      h(NSpace, { size: 4 }, () => [
        h(
          NButton,
          {
            size: 'tiny',
            onClick: () => {
              logModal.taskKey = r.status === 'running' ? `backup-${r.id}` : ''
              logModal.title = `日志 - ${r.project_name} (#${r.id})`
              logModal.initialText = r.log_summary || r.error_message || ''
              logModal.show = true
            }
          },
          () => '日志'
        ),
        r.status === 'success' && r.remote_path && !r.pruned
          ? h(
              NButton,
              {
                size: 'tiny',
                type: r.verified ? 'success' : 'primary',
                secondary: true,
                onClick: () => verifyRecord(r.id)
              },
              () => (r.verified ? '已校验 ✓' : '校验')
            )
          : null,
        r.status === 'success' && (r.remote_path || r.local_path) && !r.pruned
          ? h(
              NButton,
              {
                size: 'tiny',
                secondary: true,
                onClick: () => downloadRecord(r.id)
              },
              () => '下载'
            )
          : null,
        h(
          NButton,
          {
            size: 'tiny',
            type: 'error',
            text: true,
            onClick: () => removeRecord(r)
          },
          () => '删除'
        )
      ])
  }
]

function downloadRecord(id: number) {
  window.open(`/api/records/${id}/download?token=${encodeURIComponent(getToken())}`, '_blank')
}

function removeRecord(r: any) {
  dialog.warning({
    title: '删除备份记录',
    content: `确定删除 #${r.id} (${r.project_name}) 记录及远程归档吗？`,
    positiveText: '删除记录及远程文件',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await api(`/api/records/${r.id}?delete_remote=1`, { method: 'DELETE' })
        msg.success('已删除')
        loadData()
      } catch (e: any) {
        msg.error(e.message)
      }
    }
  })
}

async function verifyRecord(id: number) {
  try {
    msg.loading('正在校验归档 SHA-256 与压缩流完整性...')
    const res = await api<any>(`/api/records/${id}/verify`, { method: 'POST', body: JSON.stringify({}) })
    msg.success(`校验通过！共包含 ${res.entry_count} 个条目，原始大小 ${formatBytes(res.total_bytes)}`)
    loadData()
  } catch (e: any) {
    msg.error('校验失败: ' + e.message)
  }
}

async function loadData() {
  try {
    const data = await api<any>(`/api/dashboard/overview?project_id=${trendProjectId.value}`)
    Object.assign(summary, data.summary || {})
    projectStats.value = data.project_stats || []
    trends.value = data.trends || []
    recentRecords.value = data.recent_records || []
    await nextTick()
    renderChart()
  } catch (e: any) {
    msg.error(e.message)
  }
}

function renderChart() {
  if (!chartRef.value) return
  if (!chartInst) {
    chartInst = echarts.init(chartRef.value)
  }
  const dates = trends.value.map((t) => t.date.slice(5))
  const archMB = trends.value.map((t) => +(t.archive_bytes / 1024 / 1024).toFixed(2))
  const origMB = trends.value.map((t) => +(t.original_bytes / 1024 / 1024).toFixed(2))
  const succ = trends.value.map((t) => t.success_count)

  chartInst.setOption({
    tooltip: { trigger: 'axis' },
    legend: { data: ['归档体积 (MiB)', '原始体积 (MiB)', '成功次数'] },
    grid: { left: 48, right: 48, top: 36, bottom: 26 },
    xAxis: { type: 'category', data: dates },
    yAxis: [
      { type: 'value', name: 'MiB' },
      { type: 'value', name: '次数', minInterval: 1 }
    ],
    series: [
      { name: '归档体积 (MiB)', type: 'bar', data: archMB, itemStyle: { color: '#0f766e' } },
      { name: '原始体积 (MiB)', type: 'line', smooth: true, data: origMB, itemStyle: { color: '#94a3b8' } },
      { name: '成功次数', type: 'line', yAxisIndex: 1, smooth: true, data: succ, itemStyle: { color: '#0284c7' } }
    ]
  })
}

const onResize = () => chartInst?.resize()

onMounted(() => {
  loadData()
  window.addEventListener('resize', onResize)
})

onUnmounted(() => {
  window.removeEventListener('resize', onResize)
  chartInst?.dispose()
})
</script>

<style scoped>
.sub-stat {
  font-size: 12px;
  color: #64748b;
  margin-left: 4px;
}
.health-label {
  font-size: 13px;
  color: #64748b;
}
</style>
