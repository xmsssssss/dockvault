<template>
  <n-layout has-sider style="height: 100vh;">
    <n-layout-sider bordered width="220" :native-scrollbar="false" style="background: #0f172a; color: #fff;">
      <div class="logo-bar">
        <span class="logo-dot">DV</span>
        <span class="logo-title">DockVault</span>
      </div>
      <n-menu
        :value="activeKey"
        :options="menuOptions"
        inverted
        @update:value="handleMenu"
      />
    </n-layout-sider>
    <n-layout>
      <n-layout-header bordered class="top-header">
        <div class="header-left">
          <n-tag type="success" size="small" round>节点: {{ serverId }}</n-tag>
          <span class="page-sub">Docker 容器栈与数据库定时灾备中心</span>
        </div>
        <n-space align="center">
          <n-button size="small" secondary @click="logout">退出登录</n-button>
        </n-space>
      </n-layout-header>
      <n-layout-content content-style="padding: 20px 24px; background: #f4f6f8;">
        <router-view />
      </n-layout-content>
    </n-layout>
  </n-layout>
</template>

<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import type { MenuOption } from 'naive-ui'
import { LayoutDashboard, FolderArchive, RotateCcw, HardDrive, Settings } from 'lucide-vue-next'
import { api, setToken } from '../api/client'

const route = useRoute()
const router = useRouter()
const serverId = ref('...')

const activeKey = computed(() => route.name as string)

const renderIcon = (Icon: any) => () => h(Icon, { size: 17 })

const menuOptions: MenuOption[] = [
  { label: '备份统计看板', key: 'dashboard', icon: renderIcon(LayoutDashboard) },
  { label: '备份项目管理', key: 'projects', icon: renderIcon(FolderArchive) },
  { label: '跨机恢复中心', key: 'restore', icon: renderIcon(RotateCcw) },
  { label: 'OpenList 存储', key: 'storages', icon: renderIcon(HardDrive) },
  { label: '系统与安全设置', key: 'settings', icon: renderIcon(Settings) }
]

onMounted(async () => {
  try {
    const s = await api<{ server_id: string }>('/api/settings')
    serverId.value = s.server_id
  } catch {
    // ignore
  }
})

function handleMenu(key: string) {
  router.push('/' + key)
}

async function logout() {
  try {
    await api('/api/auth/logout', { method: 'POST' })
  } catch {
    // ignore
  }
  setToken('')
  router.push('/login')
}
</script>

<style scoped>
.logo-bar {
  height: 58px;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 20px;
  border-bottom: 1px solid rgba(255, 255, 255, 0.08);
}
.logo-dot {
  width: 28px;
  height: 28px;
  border-radius: 6px;
  background: #14b8a6;
  color: #0f172a;
  font-weight: 800;
  font-size: 13px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
}
.logo-title {
  font-size: 17px;
  font-weight: 700;
  letter-spacing: 0.4px;
}
.top-header {
  height: 58px;
  padding: 0 24px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  background: #fff;
}
.header-left {
  display: flex;
  align-items: center;
  gap: 12px;
}
.page-sub {
  color: #64748b;
  font-size: 13px;
}
</style>
