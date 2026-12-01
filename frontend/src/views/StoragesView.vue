<template>
  <n-space vertical :size="16">
    <n-card title="OpenList / 存储目标管理" size="small">
      <template #header-extra>
        <n-button type="primary" size="small" @click="openModal()">新增存储目标</n-button>
      </template>
      <n-data-table :columns="columns" :data="storages" :bordered="false" size="small" />
    </n-card>

    <n-modal v-model:show="showModal" preset="card" :title="editing.id ? '编辑存储目标' : '新增存储目标'" style="width: 560px; max-width: 95vw;">
      <n-form label-placement="left" label-width="115">
        <n-form-item label="名称">
          <n-input v-model:value="editing.name" placeholder="例如: 主 OpenList 网盘" />
        </n-form-item>
        <n-form-item label="协议类型">
          <n-select v-model:value="editing.type" :options="typeOptions" />
        </n-form-item>
        <n-form-item :label="editing.type === 'local' ? '本地根路径' : '服务地址'">
          <n-input
            v-model:value="editing.endpoint"
            :placeholder="editing.type === 'webdav' ? 'https://pan.example.com/dav' : editing.type === 'local' ? '/app/data/local_backups' : 'https://pan.example.com'"
          />
        </n-form-item>
        <n-form-item v-if="editing.type !== 'local'" label="用户名">
          <n-input v-model:value="editing.username" placeholder="OpenList 账号 (如 admin)" />
        </n-form-item>
        <n-form-item v-if="editing.type !== 'local'" label="密码">
          <n-input v-model:value="editing.password" type="password" show-password-on="click" :placeholder="editing.id ? '留空表示保持原密码不变' : '请输入密码'" />
        </n-form-item>
        <n-form-item label="远程基础目录">
          <n-input v-model:value="editing.base_path" placeholder="/backups" />
        </n-form-item>
        <n-form-item v-if="editing.type !== 'local'" label="跳过 TLS 校验">
          <n-switch v-model:value="editing.skip_tls_verify" />
        </n-form-item>
        <n-form-item label="设为默认存储">
          <n-switch v-model:value="editing.is_default" />
        </n-form-item>
      </n-form>
      <template #footer>
        <n-space justify="space-between">
          <n-button @click="testConnection" :loading="testing">测试连接</n-button>
          <n-space>
            <n-button @click="showModal = false">取消</n-button>
            <n-button type="primary" @click="saveStorage" :loading="saving">保存</n-button>
          </n-space>
        </n-space>
      </template>
    </n-modal>

    <n-modal v-model:show="browseModal.show" preset="card" :title="`浏览远程目录 - ${browseModal.path}`" style="width: 720px; max-width: 95vw;">
      <n-space style="margin-bottom: 10px;">
        <n-button size="small" @click="browseUp">返回上级</n-button>
        <n-button size="small" @click="browsePath(browseModal.storageId, browseModal.path)">刷新</n-button>
      </n-space>
      <n-data-table :columns="browseColumns" :data="browseModal.entries" :bordered="false" size="small" max-height="360" />
    </n-modal>
  </n-space>
</template>

<script setup lang="ts">
import { h, onMounted, reactive, ref } from 'vue'
import { NButton, NSpace, NTag, useMessage } from 'naive-ui'
import type { DataTableColumns } from 'naive-ui'
import { api, formatBytes, formatTime } from '../api/client'

const msg = useMessage()
const storages = ref<any[]>([])
const showModal = ref(false)
const testing = ref(false)
const saving = ref(false)

const typeOptions = [
  { label: 'OpenList Native API (推荐)', value: 'openlist_api' },
  { label: 'WebDAV (/dav/)', value: 'webdav' },
  { label: '本地文件系统目录', value: 'local' }
]

const editing = reactive<any>({
  id: 0,
  name: '',
  type: 'openlist_api',
  endpoint: '',
  username: '',
  password: '',
  base_path: '/backups',
  skip_tls_verify: false,
  is_default: false
})

const browseModal = reactive<any>({
  show: false,
  storageId: 0,
  path: '/backups',
  entries: []
})

const columns: DataTableColumns<any> = [
  {
    title: '名称',
    key: 'name',
    render: (r) => h(NSpace, { size: 6 }, () => [r.name, r.is_default ? h(NTag, { type: 'success', size: 'tiny' }, () => '默认') : null])
  },
  { title: '类型', key: 'type', width: 130 },
  { title: '地址 / 路径', key: 'endpoint' },
  { title: '基础目录', key: 'base_path', width: 120 },
  {
    title: '操作',
    key: 'actions',
    width: 220,
    render: (r) =>
      h(NSpace, { size: 6 }, () => [
        h(NButton, { size: 'tiny', onClick: () => browsePath(r.id, r.base_path) }, () => '浏览'),
        h(NButton, { size: 'tiny', onClick: () => openModal(r) }, () => '编辑'),
        h(NButton, { size: 'tiny', type: 'error', secondary: true, onClick: () => removeStorage(r.id) }, () => '删除')
      ])
  }
]

const browseColumns: DataTableColumns<any> = [
  {
    title: '名称',
    key: 'name',
    render: (r) =>
      r.is_dir
        ? h(NButton, { text: true, type: 'primary', onClick: () => browsePath(browseModal.storageId, r.path) }, () => `📁 ${r.name}`)
        : `📄 ${r.name}`
  },
  { title: '大小', key: 'size', width: 110, render: (r) => (r.is_dir ? '-' : formatBytes(r.size)) },
  { title: '修改时间', key: 'modified', width: 180, render: (r) => formatTime(r.modified) }
]

async function loadStorages() {
  storages.value = await api('/api/storages')
}

function openModal(item?: any) {
  if (item) {
    Object.assign(editing, { ...item, password: '' })
  } else {
    Object.assign(editing, {
      id: 0,
      name: '',
      type: 'openlist_api',
      endpoint: '',
      username: '',
      password: '',
      base_path: '/backups',
      skip_tls_verify: false,
      is_default: storages.value.length === 0
    })
  }
  showModal.value = true
}

async function testConnection() {
  testing.value = true
  try {
    const res = await api<{ ok: boolean; error?: string }>('/api/storages/test', {
      method: 'POST',
      body: JSON.stringify(editing)
    })
    if (res.ok) msg.success('连接并校验目录权限成功!')
    else msg.error('连接失败: ' + res.error)
  } catch (e: any) {
    msg.error(e.message)
  } finally {
    testing.value = false
  }
}

async function saveStorage() {
  saving.value = true
  try {
    if (editing.id) {
      await api(`/api/storages/${editing.id}`, { method: 'PUT', body: JSON.stringify(editing) })
    } else {
      await api('/api/storages', { method: 'POST', body: JSON.stringify(editing) })
    }
    msg.success('保存成功')
    showModal.value = false
    loadStorages()
  } catch (e: any) {
    msg.error(e.message)
  } finally {
    saving.value = false
  }
}

async function removeStorage(id: number) {
  try {
    await api(`/api/storages/${id}`, { method: 'DELETE' })
    msg.success('已删除')
    loadStorages()
  } catch (e: any) {
    msg.error(e.message)
  }
}

async function browsePath(id: number, targetPath: string) {
  try {
    const res = await api<any>(`/api/storages/${id}/browse?path=${encodeURIComponent(targetPath || '/')}`)
    browseModal.storageId = id
    browseModal.path = res.path
    browseModal.entries = res.entries || []
    browseModal.show = true
  } catch (e: any) {
    msg.error(e.message)
  }
}

function browseUp() {
  const parts = browseModal.path.split('/').filter(Boolean)
  parts.pop()
  browsePath(browseModal.storageId, '/' + parts.join('/'))
}

onMounted(loadStorages)
</script>
