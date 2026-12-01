<template>
  <div class="login-wrap">
    <n-card class="login-card" :bordered="false">
      <div class="brand">
        <div class="brand-badge">DV</div>
        <div>
          <h2>DockVault</h2>
          <p>Docker 持久化与数据库智能备份平台</p>
        </div>
      </div>

      <n-alert v-if="!initialized" type="info" style="margin-bottom: 16px;">
        首次启动检测：请创建管理员账号，并设置当前服务器的唯一来源标识（用于多服务器备份隔离）。
      </n-alert>

      <n-form @submit.prevent="handleSubmit" label-placement="top">
        <n-form-item label="账号">
          <n-input v-model:value="form.username" placeholder="admin" autofocus />
        </n-form-item>
        <n-form-item label="密码">
          <n-input v-model:value="form.password" type="password" show-password-on="click" placeholder="请输入密码（至少6位）" />
        </n-form-item>
        <n-form-item v-if="!initialized" label="服务器节点标识 (Server ID)">
          <n-input v-model:value="form.server_id" placeholder="例如: hk-prod-01" />
        </n-form-item>
        <n-form-item v-if="initialized && needTotp" label="两步验证码 (TOTP)">
          <n-input v-model:value="form.totp_code" placeholder="请输入 6 位动态验证码" maxlength="6" />
        </n-form-item>
        <n-button type="primary" block size="large" attr-type="submit" :loading="loading">
          {{ initialized ? '登 录' : '完成初始化并进入系统' }}
        </n-button>
      </n-form>
    </n-card>
  </div>
</template>

<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useMessage } from 'naive-ui'
import { api, setToken } from '../api/client'

const router = useRouter()
const msg = useMessage()

const initialized = ref(true)
const needTotp = ref(false)
const loading = ref(false)

const form = reactive({
  username: 'admin',
  password: '',
  server_id: '',
  totp_code: ''
})

onMounted(async () => {
  try {
    const status = await api<{ initialized: boolean; server_id: string }>('/api/auth/status')
    initialized.value = status.initialized
    form.server_id = status.server_id || 'server-01'
  } catch (e: any) {
    msg.error(e.message)
  }
})

async function handleSubmit() {
  loading.value = true
  try {
    if (!initialized.value) {
      const res = await api<{ token: string }>('/api/auth/setup', {
        method: 'POST',
        body: JSON.stringify(form)
      })
      setToken(res.token)
      msg.success('初始化成功')
      router.push('/dashboard')
    } else {
      const res = await api<{ token: string }>('/api/auth/login', {
        method: 'POST',
        body: JSON.stringify({
          username: form.username,
          password: form.password,
          totp_code: form.totp_code
        })
      })
      setToken(res.token)
      msg.success('登录成功')
      router.push('/dashboard')
    }
  } catch (e: any) {
    if (e.message === 'totp_required') {
      needTotp.value = true
      msg.info('该账号已开启两步验证，请输入 6 位动态码')
    } else {
      msg.error(e.message)
    }
  } finally {
    loading.value = false
  }
}
</script>

<style scoped>
.login-wrap {
  min-height: 100vh;
  display: flex;
  align-items: center;
  justify-content: center;
  background: radial-gradient(circle at top left, #0f766e 0%, #0f172a 60%);
  padding: 20px;
}
.login-card {
  width: 420px;
  max-width: 100%;
  box-shadow: 0 20px 50px rgba(0, 0, 0, 0.35);
}
.brand {
  display: flex;
  align-items: center;
  gap: 14px;
  margin-bottom: 22px;
}
.brand-badge {
  width: 44px;
  height: 44px;
  border-radius: 10px;
  background: #0f766e;
  color: #fff;
  font-weight: 700;
  font-size: 18px;
  display: flex;
  align-items: center;
  justify-content: center;
}
.brand h2 {
  margin: 0;
  font-size: 20px;
}
.brand p {
  margin: 2px 0 0;
  color: #64748b;
  font-size: 13px;
}
</style>
