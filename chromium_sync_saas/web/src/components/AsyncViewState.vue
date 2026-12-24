<template>
  <div class="card async-state-card" :class="mode === 'error' ? 'async-state-error' : ''">
    <template v-if="mode === 'loading'">
      <AppIcon name="loader" :size="24" spin extra-class="async-state-spinner" />
      <div class="async-state-title">正在加载页面模块...</div>
      <div class="muted async-state-desc">首次加载或网络较慢时请稍候片刻</div>
      <div class="async-skeleton-grid" aria-hidden="true">
        <div class="async-skeleton-bar"></div>
        <div class="async-skeleton-bar"></div>
        <div class="async-skeleton-bar short"></div>
      </div>
    </template>
    <template v-else>
      <AppIcon name="alert-circle" :size="28" extra-class="async-state-err-icon" />
      <div class="async-state-title">页面模块加载失败</div>
      <div class="muted async-state-desc">
        可能是网络波动或站点刚完成更新导致旧缓存资源失效，请尝试重新加载。
      </div>
      <div class="row" style="justify-content: center; gap: 10px; margin-top: 14px">
        <button type="button" class="btn btn-primary btn-sm" @click="$emit('retry')">
          <AppIcon name="refresh" :size="14" />
          <span>重试加载</span>
        </button>
        <button type="button" class="btn btn-sm" @click="reloadPage">
          <AppIcon name="rotate-ccw" :size="14" />
          <span>刷新整页</span>
        </button>
      </div>
    </template>
  </div>
</template>

<script setup>
import AppIcon from './AppIcon.vue'

defineProps({
  mode: { type: String, default: 'loading' },
})
defineEmits(['retry'])

function reloadPage() {
  if (typeof window !== 'undefined') {
    window.location.reload()
  }
}
</script>
