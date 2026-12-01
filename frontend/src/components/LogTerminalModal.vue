<template>
  <n-modal :show="show" @update:show="$emit('update:show', $event)" preset="card" :title="title || '实时任务日志'" style="width: 780px; max-width: 95vw;">
    <div class="log-box" ref="boxRef">
      <div v-if="lines.length === 0" class="log-empty">等待日志输出...</div>
      <div v-for="(line, idx) in lines" :key="idx" class="log-line">{{ line }}</div>
    </div>
    <template #footer>
      <n-space justify="space-between" align="center">
        <n-space align="center" :size="8">
          <n-tag
            v-if="taskKey || lines.length > 0"
            size="small"
            :type="terminalState === 'failed' ? 'error' : terminalState === 'success' ? 'success' : 'info'"
          >
            {{ terminalState === 'failed' ? '已失败' : terminalState === 'success' ? '已完成' : '执行中...' }}
          </n-tag>
          <n-button v-if="canCancel" type="error" secondary size="small" :loading="cancelling" @click="cancelTask">
            终止运行中任务
          </n-button>
        </n-space>
        <n-button @click="$emit('update:show', false)">关闭</n-button>
      </n-space>
    </template>
  </n-modal>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch, onUnmounted } from 'vue'
import { useMessage } from 'naive-ui'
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

const msg = useMessage()
const lines = ref<string[]>([])
const boxRef = ref<HTMLElement | null>(null)
const cancelling = ref(false)
let unsub: (() => void) | null = null

const terminalState = computed<'running' | 'success' | 'failed'>(() => {
  if (lines.value.some((l) => l.includes('ERROR:') || l.includes('FAILED:') || l.includes('任务已被操作员终止'))) {
    return 'failed'
  }
  if (
    lines.value.some(
      (l) =>
        l.includes('DONE') ||
        l.includes('备份全流程成功完成') ||
        l.includes('已按策略跳过') ||
        l.includes('全部恢复步骤执行完毕')
    )
  ) {
    return 'success'
  }
  return 'running'
})

const isFinished = computed(() => lines.value.length > 0 && terminalState.value !== 'running')

const canCancel = computed(() => Boolean(props.taskKey) && !isFinished.value)

function cleanup() {
  if (unsub) {
    unsub()
    unsub = null
  }
}

async function cancelTask() {
  if (!props.taskKey) return
  cancelling.value = true
  try {
    await api(`/api/tasks/${encodeURIComponent(props.taskKey)}/cancel`, { method: 'POST' })
    msg.warning('已发送安全终止指令，正在停止任务并恢复容器...')
  } catch (e: any) {
    msg.info(e.message || '任务可能已结束')
  } finally {
    cancelling.value = false
  }
}

watch(
  () => [props.show, props.taskKey, props.initialText] as const,
  async ([visible, key, initialText]) => {
    cleanup()
    if (!visible) return
    lines.value = initialText ? initialText.split('\n').filter(Boolean) : []
    if (key) {
      let replacedInitial = false
      unsub = subscribeTaskLogs(key, async (line) => {
        if (!replacedInitial && initialText) {
          lines.value = []
          replacedInitial = true
        }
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
