<template>
  <n-modal :show="show" @update:show="$emit('update:show', $event)" preset="card" :title="title || '实时任务日志'" style="width: 780px; max-width: 95vw;">
    <div class="log-box" ref="boxRef">
      <div v-if="lines.length === 0" class="log-empty">等待日志输出...</div>
      <div v-for="(line, idx) in lines" :key="idx" class="log-line">{{ line }}</div>
    </div>
    <template #footer>
      <n-space justify="end">
        <n-button @click="$emit('update:show', false)">关闭</n-button>
      </n-space>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { nextTick, ref, watch, onUnmounted } from 'vue'
import { api, subscribeTaskLogs } from '../api/client'

const props = defineProps<{
  show: boolean
  taskKey: string
  title?: string
  initialText?: string
}>()

defineEmits<{
  (e: 'update:show', val: boolean): void
}>()

const lines = ref<string[]>([])
const boxRef = ref<HTMLElement | null>(null)
let unsub: (() => void) | null = null

function cleanup() {
  if (unsub) {
    unsub()
    unsub = null
  }
}

watch(
  () => [props.show, props.taskKey, props.initialText] as const,
  async ([visible, key, initialText]) => {
    cleanup()
    if (!visible) return
    lines.value = initialText ? initialText.split('\n').filter(Boolean) : []
    if (key) {
      try {
        const hist = await api<{ lines: string[] }>(`/api/tasks/${encodeURIComponent(key)}/logs?history=1`)
        if (hist.lines && hist.lines.length > 0) {
          lines.value = hist.lines
        }
      } catch {
        // ignore if only static initialText
      }
      unsub = subscribeTaskLogs(key, async (line) => {
        lines.value.push(line)
        await nextTick()
        if (boxRef.value) {
          boxRef.value.scrollTop = boxRef.value.scrollHeight
        }
      })
    }
  },
  { immediate: true }
)

onUnmounted(cleanup)
</script>

<style scoped>
.log-box {
  background: #0f172a;
  color: #e2e8f0;
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12.5px;
  line-height: 1.6;
  padding: 14px;
  border-radius: 8px;
  height: 380px;
  overflow-y: auto;
  white-space: pre-wrap;
  word-break: break-all;
}
.log-empty {
  color: #94a3b8;
}
</style>
