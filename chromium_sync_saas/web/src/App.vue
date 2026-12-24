<template>
  <div class="layout">
    <SetupWizard v-if="setupRequired" @completed="onSetupDone" />

    <div v-else-if="authBooting" class="auth-wrap">
      <div class="card auth-card" style="text-align: center; padding: 36px 24px; align-items: center; gap: 10px">
        <AppIcon name="loader" :size="26" spin extra-class="async-state-spinner" />
        <h2 style="margin: 0; font-size: 18px">Chromium Sync SaaS</h2>
        <div class="muted" style="font-size: 13px">正在验证登录会话与节点环境，请稍候...</div>
      </div>
    </div>

    <div v-else-if="bootError" class="auth-wrap">
      <div class="card auth-card" style="text-align: center; padding: 36px 24px; align-items: center; gap: 10px">
        <AppIcon name="alert-circle" :size="28" extra-class="async-state-err-icon" />
        <h2 style="margin: 0; font-size: 18px">页面加载暂未完成</h2>
        <div class="muted" style="font-size: 13px; margin-bottom: 8px">{{ bootError }}</div>
        <div class="row" style="justify-content: center; gap: 10px">
          <button class="btn btn-primary" @click="boot">
            <AppIcon name="refresh" :size="14" />
            <span>重试连接</span>
          </button>
          <button class="btn" @click="logout">
            <AppIcon name="logout" :size="14" />
            <span>重新登录</span>
          </button>
        </div>
      </div>
    </div>

    <AuthGate v-else-if="!authed" :status="authStatus" @authenticated="onAuthed" />

    <button
      v-if="!authed || setupRequired"
      type="button"
      class="btn icon-btn theme-fab"
      :title="`主题：${themeLabel}（点击切换）`"
      :aria-label="`切换主题，当前：${themeLabel}`"
      @click="cycleTheme"
    >
      <AppIcon :name="themeIcon" :size="17" />
    </button>

    <template v-else>
      <header class="topbar">
        <div class="brand" @click="selectTab('nodes')" style="cursor: pointer" title="返回我的节点与凭据">
          <span class="brand-mark" aria-hidden="true">
            <AppIcon name="bolt" :size="15" />
          </span>
          <span>Chromium Sync</span>
          <span class="brand-sub">{{ user.role === 'admin' ? 'ADMIN' : 'SaaS' }}</span>
        </div>

        <nav class="nav desktop-nav" aria-label="主导航">
          <button class="nav-btn" :class="{ active: tab === 'nodes' }" @click="selectTab('nodes')">
            <AppIcon name="server" :size="15" />
            <span>节点与凭据</span>
          </button>
          <button class="nav-btn" :class="{ active: tab === 'market' }" @click="selectTab('market')">
            <AppIcon name="store" :size="15" />
            <span>交易市场</span>
          </button>
          <button class="nav-btn" :class="{ active: tab === 'sync' }" @click="selectTab('sync')">
            <AppIcon name="refresh" :size="15" />
            <span>Cookie 同步</span>
          </button>
          <button class="nav-btn" :class="{ active: tab === 'billing' }" @click="selectTab('billing')">
            <AppIcon name="wallet" :size="15" />
            <span>套餐与钱包</span>
            <span class="wallet-pill mono">¥{{ user.balance_yuan || '0.00' }}</span>
          </button>
          <button class="nav-btn" :class="{ active: tab === 'referrals' }" @click="selectTab('referrals')">
            <AppIcon name="gift" :size="15" />
            <span>推广邀请</span>
          </button>
          <button class="nav-btn" :class="{ active: tab === 'audit' }" @click="selectTab('audit')">
            <AppIcon name="shield" :size="15" />
            <span>审计日志</span>
          </button>
          <button v-if="user.role === 'admin'" class="nav-btn" :class="{ active: tab === 'admin' }" @click="selectTab('admin')">
            <AppIcon name="sliders" :size="15" />
            <span>运营管理台</span>
          </button>
        </nav>

        <div class="topbar-right">
          <div class="row topbar-user-meta" style="gap: 6px">
            <span
              v-if="level"
              class="tag tag-with-icon"
              :style="{ color: level.badge_color, borderColor: level.badge_color }"
              :title="`当前等级：${level.name}`"
            >
              <AppIcon name="award" :size="12" />
              <span>{{ level.name }}</span>
            </span>
            <span class="tag tag-info tag-with-icon" :title="`${user.username} · ${plan?.name || 'Starter'}`">
              <AppIcon name="user" :size="12" />
              <span>{{ user.username }}</span>
            </span>
          </div>
          <button
            type="button"
            class="btn icon-btn"
            :title="`主题：${themeLabel}（点击切换：跟随系统 / 亮色 / 暗色）`"
            :aria-label="`切换主题，当前：${themeLabel}`"
            @click="cycleTheme"
          >
            <AppIcon :name="themeIcon" :size="16" />
          </button>
          <button
            type="button"
            class="btn icon-btn mobile-menu-btn"
            :aria-expanded="mobileMenuOpen"
            :title="mobileMenuOpen ? '收起菜单' : '展开导航菜单'"
            :aria-label="mobileMenuOpen ? '收起菜单' : '展开导航菜单'"
            @click="mobileMenuOpen = !mobileMenuOpen"
          >
            <AppIcon :name="mobileMenuOpen ? 'x' : 'menu'" :size="17" />
          </button>
          <button
            type="button"
            class="btn icon-btn icon-btn-danger-hover"
            title="退出登录"
            aria-label="退出登录"
            @click="logout"
          >
            <AppIcon name="logout" :size="16" />
          </button>
        </div>
      </header>

      <div v-if="mobileMenuOpen" class="mobile-nav-drawer">
        <div class="row" style="padding: 4px 2px 8px; border-bottom: 1px solid var(--border); margin-bottom: 4px">
          <span v-if="level" class="tag tag-with-icon" :style="{ color: level.badge_color, borderColor: level.badge_color }">
            <AppIcon name="award" :size="12" />
            <span>{{ level.name }}</span>
          </span>
          <span class="tag tag-info tag-with-icon">
            <AppIcon name="user" :size="12" />
            <span>{{ user.username }} · {{ plan?.name || 'Starter' }}</span>
          </span>
        </div>
        <button class="nav-btn" :class="{ active: tab === 'nodes' }" @click="selectTab('nodes')">
          <AppIcon name="server" :size="15" />
          <span>我的节点与凭据</span>
        </button>
        <button class="nav-btn" :class="{ active: tab === 'market' }" @click="selectTab('market')">
          <AppIcon name="store" :size="15" />
          <span>共享交易市场</span>
        </button>
        <button class="nav-btn" :class="{ active: tab === 'sync' }" @click="selectTab('sync')">
          <AppIcon name="refresh" :size="15" />
          <span>Cookie 同步</span>
        </button>
        <button class="nav-btn" :class="{ active: tab === 'billing' }" @click="selectTab('billing')">
          <AppIcon name="wallet" :size="15" />
          <span>套餐与钱包</span>
          <span class="wallet-pill mono">¥{{ user.balance_yuan || '0.00' }}</span>
        </button>
        <button class="nav-btn" :class="{ active: tab === 'referrals' }" @click="selectTab('referrals')">
          <AppIcon name="gift" :size="15" />
          <span>推广邀请</span>
        </button>
        <button class="nav-btn" :class="{ active: tab === 'audit' }" @click="selectTab('audit')">
          <AppIcon name="shield" :size="15" />
          <span>审计日志</span>
        </button>
        <button v-if="user.role === 'admin'" class="nav-btn" :class="{ active: tab === 'admin' }" @click="selectTab('admin')">
          <AppIcon name="sliders" :size="15" />
          <span>运营管理台</span>
        </button>
      </div>

      <AnnouncementBanner />

      <main class="main">
        <KeepAlive :max="7">
          <MyNodesView
            v-if="tab === 'nodes'"
            :key="'nodes'"
            :user="user"
            :quotas="quotas"
            :platform-fee-bps="authStatus.platform_fee_bps || 2500"
            :channel-fees="channelFees"
            :user-level="level"
            @notify="showToast"
            @refresh-profile="refreshProfile"
            @go-market="selectTab('market')"
          />
          <MarketView
            v-else-if="tab === 'market'"
            :key="'market'"
            :quotas="quotas"
            @notify="showToast"
            @refresh-profile="refreshProfile"
            @go-my-nodes="selectTab('nodes')"
          />
          <SyncPolicyView v-else-if="tab === 'sync'" :key="'sync'" @notify="showToast" />
          <BillingView
            v-else-if="tab === 'billing'"
            :key="'billing'"
            :return-order-no="billingReturnOrderNo"
            @return-order-handled="billingReturnOrderNo = ''"
            @notify="showToast"
            @refresh-profile="refreshProfile"
          />
          <ReferralView v-else-if="tab === 'referrals'" :key="'referrals'" @notify="showToast" />
          <AuditView v-else-if="tab === 'audit'" :key="'audit'" @notify="showToast" />
          <AdminView
            v-else-if="tab === 'admin' && user.role === 'admin'"
            :key="'admin'"
            :current-user-id="user.id"
            @notify="showToast"
          />
        </KeepAlive>
      </main>
    </template>

    <div
      v-if="toastMsg"
      :key="toastKey"
      class="toast"
      :class="`toast-${toastType}`"
      role="status"
      aria-live="polite"
    >
      <span class="toast-icon">
        <AppIcon
          :name="toastType === 'error' ? 'alert-circle' : toastType === 'ok' ? 'check-circle' : 'info'"
          :size="15"
        />
      </span>
      <span>{{ toastMsg }}</span>
      <button type="button" class="toast-close" aria-label="关闭提示" @click="toastMsg = ''">
        <AppIcon name="x" :size="14" />
      </button>
    </div>
  </div>
</template>

<script setup>
import { computed, defineAsyncComponent, h, onMounted, onUnmounted, ref } from 'vue'
import { apiFetch } from './api'
import AppIcon from './components/AppIcon.vue'
import AsyncViewState from './components/AsyncViewState.vue'
import AnnouncementBanner from './modules/announcements/AnnouncementBanner.vue'
import MyNodesView from './modules/nodes/MyNodesView.vue'
import AuthGate from './modules/users/AuthGate.vue'
import SetupWizard from './modules/system/SetupWizard.vue'

const loadMarketView = () => import('./modules/market/MarketView.vue')
const loadSyncPolicyView = () => import('./modules/sync/SyncPolicyView.vue')
const loadBillingView = () => import('./modules/billing/BillingView.vue')
const loadReferralView = () => import('./modules/users/ReferralView.vue')
const loadAuditView = () => import('./modules/audit/AuditView.vue')
const loadAdminView = () => import('./modules/system/AdminView.vue')

const AsyncLoadingView = {
  render: () => h(AsyncViewState, { mode: 'loading' }),
}

function createAsyncView(loader) {
  return defineAsyncComponent({
    loader,
    loadingComponent: AsyncLoadingView,
    errorComponent: {
      emits: [],
      render() {
        return h(AsyncViewState, {
          mode: 'error',
          onRetry: () => {
            if (typeof window !== 'undefined') window.location.reload()
          },
        })
      },
    },
    delay: 60,
    timeout: 15000,
    onError(error, retry, fail, attempts) {
      if (attempts <= 1 && !String(error?.message || '').includes('dynamically imported module')) {
        retry()
      } else {
        fail()
      }
    },
  })
}

const MarketView = createAsyncView(loadMarketView)
const SyncPolicyView = createAsyncView(loadSyncPolicyView)
const BillingView = createAsyncView(loadBillingView)
const ReferralView = createAsyncView(loadReferralView)
const AuditView = createAsyncView(loadAuditView)
const AdminView = createAsyncView(loadAdminView)

let chunksPrefetched = false
let prefetchTimer = null

function prefetchRouteChunks() {
  if (chunksPrefetched || typeof window === 'undefined') return
  chunksPrefetched = true
  const loaders = [loadMarketView, loadSyncPolicyView, loadBillingView, loadReferralView, loadAuditView]
  if (user.value?.role === 'admin') {
    loaders.push(loadAdminView)
  }
  const runNext = (idx) => {
    if (idx >= loaders.length) return
    loaders[idx]().catch(() => {})
    prefetchTimer = setTimeout(() => runNext(idx + 1), 180)
  }
  if (typeof window.requestIdleCallback === 'function') {
    window.requestIdleCallback(() => runNext(0), { timeout: 1500 })
  } else {
    prefetchTimer = setTimeout(() => runNext(0), 600)
  }
}

function handleVitePreloadError(event) {
  if (typeof window === 'undefined') return
  try {
    const key = 'saas_chunk_reload_at'
    const last = Number(sessionStorage.getItem(key) || 0)
    const now = Date.now()
    if (!last || now - last > 15000) {
      sessionStorage.setItem(key, String(now))
      event?.preventDefault?.()
      window.location.reload()
    }
  } catch {
    // ignore storage errors
  }
}

const setupRequired = ref(false)
const authBooting = ref(true)
const bootError = ref('')
const authed = ref(false)
let bootRefreshTimer = null
const authStatus = ref({})
const user = ref({})
const plan = ref(null)
const level = ref(null)
const channelFees = ref({ reverse: 2500, public_wss: 1000 })
const quotas = ref({})
const VALID_TABS = new Set(['nodes', 'market', 'sync', 'billing', 'referrals', 'audit', 'admin'])

function resolveInitialNavigation() {
  if (typeof window === 'undefined') {
    return { initialTab: 'nodes', returnOrderNo: '', cleanUrl: false }
  }
  const params = new URLSearchParams(window.location.search || '')
  const reqTab = String(params.get('tab') || '').trim().toLowerCase()
  const outTradeNo = String(params.get('out_trade_no') || '').trim()
  const method = String(params.get('method') || '').trim().toLowerCase()
  const hasAlipayReturn = Boolean(
    outTradeNo || params.get('trade_no') || method.includes('alipay.trade.page.pay.return'),
  )
  let initialTab = VALID_TABS.has(reqTab) ? reqTab : 'nodes'
  if (hasAlipayReturn) {
    initialTab = 'billing'
  }
  return {
    initialTab,
    returnOrderNo: outTradeNo,
    cleanUrl: hasAlipayReturn,
  }
}

const _initNav = resolveInitialNavigation()
const tab = ref(_initNav.initialTab)
const billingReturnOrderNo = ref(_initNav.returnOrderNo)
const mobileMenuOpen = ref(false)
const themeMode = ref('system')
let systemThemeMQ = null
const themeLabel = computed(() => {
  if (themeMode.value === 'light') return '亮色'
  if (themeMode.value === 'dark') return '暗色'
  return '跟随系统'
})
const themeIcon = computed(() => {
  if (themeMode.value === 'light') return 'sun'
  if (themeMode.value === 'dark') return 'moon'
  return 'monitor'
})

function applyTheme(mode) {
  if (typeof document === 'undefined') return
  const valid = mode === 'light' || mode === 'dark' || mode === 'system' ? mode : 'system'
  themeMode.value = valid
  const prefersDark =
    typeof window !== 'undefined' &&
    window.matchMedia &&
    window.matchMedia('(prefers-color-scheme: dark)').matches
  const resolved = valid === 'system' ? (prefersDark ? 'dark' : 'light') : valid
  document.documentElement.dataset.theme = resolved
}

function cycleTheme() {
  const next = themeMode.value === 'system' ? 'light' : themeMode.value === 'light' ? 'dark' : 'system'
  try {
    localStorage.setItem('saas_theme', next)
  } catch {
    // ignore
  }
  applyTheme(next)
}

function handleSystemThemeChange() {
  if (themeMode.value === 'system') applyTheme('system')
}

const toastMsg = ref('')
const toastType = ref('ok')
const toastKey = ref(0)
let toastTimer = null

function syncTabToUrl(nextTab) {
  if (typeof window === 'undefined' || !window.history?.replaceState) return
  try {
    const url = new URL(window.location.href)
    if (nextTab === 'nodes') {
      url.searchParams.delete('tab')
    } else {
      url.searchParams.set('tab', nextTab)
    }
    window.history.replaceState({}, '', `${url.pathname}${url.search}${url.hash}`)
  } catch {
    // ignore
  }
}

function selectTab(nextTab) {
  if (nextTab === 'admin' && user.value?.role !== 'admin') return
  tab.value = nextTab
  mobileMenuOpen.value = false
  syncTabToUrl(nextTab)
}

function inferToastType(text) {
  const s = String(text || '')
  if (/(失败|错误|异常|超时|无权|不能|不可|不存在|未配置|不足|拦截|拒绝|无效|HTTP\s*[45]\d\d|422|500|502|403|404)/i.test(s)) {
    return 'error'
  }
  if (/(已保存|已更新|成功|完成|已复制|已启用|已停用|已创建|已删除|已移除|已取消|已清空|已刷新|已到账|已入账|已生效|已重置|已切换|已加载|已读取|已导出)/.test(s)) {
    return 'ok'
  }
  return 'info'
}

function showToast(payload, explicitType = '') {
  const msg = typeof payload === 'object' && payload !== null ? String(payload.message || '') : String(payload || '')
  if (!msg) return
  toastMsg.value = msg
  toastType.value = explicitType || (typeof payload === 'object' && payload?.type) || inferToastType(msg)
  toastKey.value += 1
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => {
    toastMsg.value = ''
  }, toastType.value === 'error' ? 5200 : 3800)
}

async function refreshProfile(updatedPayload = null) {
  if (updatedPayload && typeof updatedPayload === 'object') {
    if (updatedPayload.skipFetch) {
      if (updatedPayload.user) user.value = { ...user.value, ...updatedPayload.user }
      if (updatedPayload.plan !== undefined) plan.value = updatedPayload.plan
      if (updatedPayload.level !== undefined) level.value = updatedPayload.level
      if (updatedPayload.channel_fees) channelFees.value = updatedPayload.channel_fees
      if (updatedPayload.quotas) quotas.value = updatedPayload.quotas
      return
    }
    user.value = { ...user.value, ...updatedPayload }
  }
  try {
    const res = await apiFetch('/api/billing/overview')
    user.value = res.user || {}
    plan.value = res.plan || null
    level.value = res.level || null
    if (res.channel_fees) channelFees.value = res.channel_fees
    quotas.value = res.quotas || {}
  } catch {
    // ignore
  }
}

function clearBootRefreshTimer() {
  if (bootRefreshTimer) {
    clearTimeout(bootRefreshTimer)
    bootRefreshTimer = null
  }
}

async function retryOnce(fn, delayMs = 350) {
  try {
    return await fn()
  } catch (err) {
    if (err?.status === 401 || err?.status === 403) {
      throw err
    }
    await new Promise((resolve) => setTimeout(resolve, delayMs))
    return fn()
  }
}

async function boot() {
  clearBootRefreshTimer()
  authBooting.value = true
  bootError.value = ''
  try {
    const hasToken = Boolean(localStorage.getItem('saas_token'))
    const [stResult, profResult] = await Promise.allSettled([
      retryOnce(() => apiFetch('/api/auth/status')),
      hasToken ? retryOnce(() => apiFetch('/api/profile')) : Promise.resolve(null),
    ])

    if (stResult.status === 'fulfilled' && stResult.value) {
      const st = stResult.value
      authStatus.value = st
      if (st.channel_fees) channelFees.value = st.channel_fees
      setupRequired.value = Boolean(st.setup_required)
      if (setupRequired.value) return
      if (typeof window !== 'undefined' && /^\/(setup|install)\/?$/i.test(window.location.pathname) && window.history?.replaceState) {
        window.history.replaceState({}, '', '/')
      }
    }

    if (!hasToken) {
      authed.value = false
      return
    }

    if (profResult.status === 'fulfilled' && profResult.value?.user) {
      const prof = profResult.value
      user.value = prof.user || {}
      plan.value = prof.plan || null
      level.value = prof.level || null
      if (tab.value === 'admin' && user.value.role !== 'admin') {
        tab.value = 'nodes'
      }
      authed.value = true
      prefetchRouteChunks()
      if (tab.value !== 'billing') {
        bootRefreshTimer = setTimeout(() => {
          bootRefreshTimer = null
          if (authed.value) refreshProfile()
        }, 150)
      }
    } else if (profResult.status === 'rejected' && profResult.reason?.status === 401) {
      authed.value = false
    } else {
      authed.value = false
      bootError.value =
        (profResult.status === 'rejected' && profResult.reason?.message) ||
        '无法连接到后端服务，请检查网络或稍后重试'
    }
  } catch (err) {
    if (err?.status === 401 || !localStorage.getItem('saas_token')) {
      authed.value = false
    } else {
      authed.value = false
      bootError.value = err?.message || '页面初始化失败，请重试'
    }
  } finally {
    authBooting.value = false
  }
}

function onUnauthorized() {
  clearBootRefreshTimer()
  bootError.value = ''
  authed.value = false
  mobileMenuOpen.value = false
  user.value = {}
}

async function onSetupDone(res) {
  clearBootRefreshTimer()
  bootError.value = ''
  if (typeof window !== 'undefined' && window.history?.replaceState) {
    window.history.replaceState({}, '', '/')
  }
  setupRequired.value = false
  tab.value = 'nodes'
  authBooting.value = false
  try {
    const st = await apiFetch('/api/auth/status')
    authStatus.value = st
    if (st.channel_fees) channelFees.value = st.channel_fees
  } catch {
    // ignore
  }
  if (res?.token) {
    localStorage.setItem('saas_token', res.token)
    user.value = res.user || {}
    plan.value = res.plan || null
    level.value = res.level || null
    authed.value = true
    prefetchRouteChunks()
    await refreshProfile()
    showToast('SaaS 平台初始化完成，欢迎进入控制台')
  } else {
    authed.value = false
    showToast('SaaS 平台初始化完成，请使用管理员账号登录')
  }
}

async function onAuthed(res) {
  clearBootRefreshTimer()
  bootError.value = ''
  user.value = res.user || {}
  plan.value = res.plan || null
  level.value = res.level || null
  authBooting.value = false
  authed.value = true
  prefetchRouteChunks()
  await refreshProfile()
}

async function logout() {
  clearBootRefreshTimer()
  bootError.value = ''
  localStorage.removeItem('saas_token')
  authed.value = false
  mobileMenuOpen.value = false
  user.value = {}
  try {
    const resp = await fetch('/logout', { method: 'POST', credentials: 'same-origin' })
    if (resp.ok) {
      const data = await resp.json().catch(() => null)
      const url = data && typeof data.logout_url === 'string' ? data.logout_url : ''
      if (url && url !== '/' && typeof window !== 'undefined') {
        window.location.href = url
      }
    }
  } catch {
    // ignore
  }
}

onMounted(() => {
  try {
    const saved = localStorage.getItem('saas_theme') || 'system'
    applyTheme(saved)
  } catch {
    applyTheme('system')
  }
  if (typeof window !== 'undefined' && window.matchMedia) {
    systemThemeMQ = window.matchMedia('(prefers-color-scheme: dark)')
    if (systemThemeMQ.addEventListener) {
      systemThemeMQ.addEventListener('change', handleSystemThemeChange)
    } else if (systemThemeMQ.addListener) {
      systemThemeMQ.addListener(handleSystemThemeChange)
    }
  }
  if (_initNav.cleanUrl && typeof window !== 'undefined' && window.history?.replaceState) {
    try {
      window.history.replaceState({}, '', `${window.location.pathname}?tab=billing`)
    } catch {
      // ignore
    }
  }
  window.addEventListener('saas:unauthorized', onUnauthorized)
  window.addEventListener('vite:preloadError', handleVitePreloadError)
  boot()
})

onUnmounted(() => {
  clearBootRefreshTimer()
  if (prefetchTimer) {
    clearTimeout(prefetchTimer)
    prefetchTimer = null
  }
  if (systemThemeMQ) {
    if (systemThemeMQ.removeEventListener) {
      systemThemeMQ.removeEventListener('change', handleSystemThemeChange)
    } else if (systemThemeMQ.removeListener) {
      systemThemeMQ.removeListener(handleSystemThemeChange)
    }
  }
  window.removeEventListener('saas:unauthorized', onUnauthorized)
  window.removeEventListener('vite:preloadError', handleVitePreloadError)
})
</script>
