const TOKEN_KEY = 'dockvault_token'

export function getToken(): string {
  return localStorage.getItem(TOKEN_KEY) || ''
}

export function setToken(token: string) {
  if (token) {
    localStorage.setItem(TOKEN_KEY, token)
  } else {
    localStorage.removeItem(TOKEN_KEY)
  }
}

export async function api<T = any>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers || {})
  if (!headers.has('Content-Type') && init.body && typeof init.body === 'string') {
    headers.set('Content-Type', 'application/json')
  }
  const tok = getToken()
  if (tok) {
    headers.set('Authorization', `Bearer ${tok}`)
  }
  const res = await fetch(path, { ...init, headers, credentials: 'include' })
  if (res.status === 401 && !path.startsWith('/api/auth/')) {
    setToken('')
    if (window.location.pathname !== '/login') {
      window.location.href = '/login'
    }
    throw new Error('登录已过期，请重新登录')
  }
  const text = await res.text()
  let data: any = null
  try {
    data = text ? JSON.parse(text) : {}
  } catch {
    data = { raw: text }
  }
  if (!res.ok) {
    throw new Error(data?.error || data?.message || `请求失败 (${res.status})`)
  }
  return data as T
}

export function subscribeTaskLogs(taskKey: string, onLine: (line: string) => void): () => void {
  const tok = encodeURIComponent(getToken())
  const es = new EventSource(`/api/tasks/${encodeURIComponent(taskKey)}/logs?token=${tok}`)
  es.addEventListener('log', (ev: MessageEvent) => {
    onLine(ev.data)
  })
  return () => es.close()
}

export function formatBytes(bytes?: number): string {
  if (!bytes || bytes <= 0) return '0 B'
  const k = 1024
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), units.length - 1)
  return `${(bytes / Math.pow(k, i)).toFixed(i === 0 ? 0 : 2)} ${units[i]}`
}

export function formatDuration(ms?: number): string {
  if (!ms || ms <= 0) return '-'
  if (ms < 1000) return `${ms} ms`
  const s = ms / 1000
  if (s < 60) return `${s.toFixed(1)} s`
  const m = Math.floor(s / 60)
  const rem = Math.round(s % 60)
  return `${m}m ${rem}s`
}

export function formatTime(val?: string | null): string {
  if (!val) return '-'
  const d = new Date(val)
  if (Number.isNaN(d.getTime())) return '-'
  return d.toLocaleString('zh-CN', { hour12: false })
}
