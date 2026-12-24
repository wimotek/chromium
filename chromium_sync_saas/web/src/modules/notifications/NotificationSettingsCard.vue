<template>
  <div class="card">
    <div class="card-title">
      <div>
        <span>通知中心（notify Push Key · SMTP 邮件 · 通用 Webhook）</span>
        <div class="muted" style="font-size: 12px; font-weight: 400; margin-top: 2px">
          集成 wimotek/notify 统一推送网关（8 秒非阻塞超时，服务端按路由规则自动分发），已移除 Server酱。
        </div>
      </div>
      <div class="row" style="gap: 8px">
        <button class="btn btn-sm" :disabled="loading" @click="load(true)">
          {{ loading ? '刷新中...' : '刷新状态与日志' }}
        </button>
      </div>
    </div>

    <div class="grid-3" style="margin-bottom: 14px">
      <button
        v-for="ch in channels"
        :key="ch.channel_id || ch.id"
        type="button"
        class="subcard"
        style="text-align: left; cursor: pointer; transition: border-color 0.15s ease"
        :style="{
          borderColor: activeId === (ch.channel_id || ch.id) ? 'var(--primary)' : 'var(--border)',
          background: activeId === (ch.channel_id || ch.id) ? 'var(--surface-2)' : 'var(--surface-subtle)',
        }"
        @click="activeId = ch.channel_id || ch.id"
      >
        <div class="row" style="justify-content: space-between; margin-bottom: 6px">
          <strong style="font-size: 13.5px; color: var(--text-strong)">{{ ch.display_name || ch.name }}</strong>
          <span class="tag" :class="ch.enabled ? 'tag-ok' : 'tag-warn'">
            {{ ch.enabled ? '已启用' : '未启用' }}
          </span>
        </div>
        <div class="muted" style="font-size: 11.5px; line-height: 1.45; min-height: 32px">
          {{ ch.description }}
        </div>
        <div class="row" style="justify-content: space-between; margin-top: 8px; gap: 6px">
          <span v-if="ch.env_fallback" class="tag tag-info">已检测环境变量</span>
          <span v-else-if="ch.last_test_at" class="tag" :class="ch.last_test_ok ? 'tag-ok' : 'tag-danger'">
            {{ ch.last_test_ok ? '测试通过' : '测试失败' }}
          </span>
          <span v-else class="muted" style="font-size: 11px">未执行测试</span>
          <span v-if="ch.last_test_at" class="muted mono" style="font-size: 11px">{{ ch.last_test_at }}</span>
        </div>
      </button>
    </div>

    <div v-if="activeChannel && drafts[activeChannelId]" class="subcard" style="margin-bottom: 16px">
      <div class="row" style="justify-content: space-between; margin-bottom: 14px; gap: 12px">
        <div>
          <div class="row" style="gap: 8px">
            <strong style="font-size: 15px; color: var(--text-strong)">{{ activeChannel.display_name || activeChannel.name }}</strong>
            <span v-if="activeChannelId === 'wimotek_notify'" class="tag tag-info">POST /send/${NOTIFY_SENDKEY}</span>
          </div>
          <div class="muted" style="font-size: 12px; margin-top: 2px">{{ activeChannel.description }}</div>
        </div>
        <div class="row" style="gap: 10px">
          <label class="switch">
            <input type="checkbox" v-model="drafts[activeChannelId].enabled" />
            <span class="switch-track"></span>
            <span class="switch-state" :class="{ on: drafts[activeChannelId].enabled }">
              {{ drafts[activeChannelId].enabled ? '已启用渠道' : '未启用渠道' }}
            </span>
          </label>
          <button
            class="btn btn-sm"
            :class="activeChannel.enabled ? 'btn-warn' : 'btn-emerald'"
            :disabled="savingChannel === activeChannelId"
            @click="quickToggleChannel(activeChannel)"
          >
            {{ savingChannel === activeChannelId ? '切换中...' : activeChannel.enabled ? '一键停用' : '一键启用' }}
          </button>
        </div>
      </div>

      <div v-if="activeChannelId === 'wimotek_notify'" class="banner banner-info" style="font-size: 12px; margin-bottom: 14px">
        <strong>环境变量说明：</strong>支持在部署环境配置 <code class="mono">NOTIFY_BASE_URL</code>（默认 <code class="mono">https://ntfy.wimotek.com</code>）和 <code class="mono">NOTIFY_SENDKEY</code>。页面留空时会优先读取环境变量，无需在代码中硬编码密钥。
        <span v-if="drafts[activeChannelId].env_sendkey_configured" class="tag tag-ok" style="margin-left: 6px">环境变量已生效</span>
      </div>

      <div class="grid-3">
        <div v-for="f in activeChannel.fields" :key="f.key" class="field">
          <div class="row" style="justify-content: space-between; margin-bottom: 5px; gap: 6px">
            <label style="margin: 0">{{ f.label }}</label>
            <div v-if="f.type === 'password'" class="row" style="gap: 6px">
              <span v-if="drafts[activeChannelId][`${f.key}_configured`]" class="tag tag-ok">已保存</span>
              <label
                v-if="drafts[activeChannelId][`${f.key}_configured`]"
                style="margin: 0; font-size: 11px; color: var(--amber); cursor: pointer; display: inline-flex; align-items: center; gap: 3px"
              >
                <input type="checkbox" v-model="drafts[activeChannelId][`clear_${f.key}`]" /> 清空
              </label>
            </div>
          </div>

          <label
            v-if="f.type === 'boolean'"
            class="switch-row"
            :class="{ active: Boolean(drafts[activeChannelId][f.key]) }"
          >
            <span class="switch-row-title" style="font-size: 12.5px">
              {{ drafts[activeChannelId][f.key] ? '已开启' : '已关闭' }}
            </span>
            <span class="switch switch-sm">
              <input type="checkbox" v-model="drafts[activeChannelId][f.key]" />
              <span class="switch-track"></span>
            </span>
          </label>

          <select
            v-else-if="f.type === 'select'"
            class="select"
            v-model="drafts[activeChannelId][f.key]"
          >
            <option v-for="opt in f.options || []" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>

          <input
            v-else-if="f.type === 'number'"
            class="input mono"
            type="number"
            v-model.number="drafts[activeChannelId][f.key]"
            :placeholder="f.placeholder || ''"
          />

          <input
            v-else-if="f.type === 'password'"
            class="input mono"
            type="password"
            autocomplete="new-password"
            :disabled="Boolean(drafts[activeChannelId][`clear_${f.key}`])"
            v-model="drafts[activeChannelId][f.key]"
            :placeholder="drafts[activeChannelId][`${f.key}_configured`] ? '已保存密钥（留空保持不变）' : f.placeholder || ''"
          />

          <input
            v-else
            class="input"
            v-model="drafts[activeChannelId][f.key]"
            :placeholder="f.placeholder || ''"
          />
        </div>
      </div>

      <div
        v-if="activeChannel.last_test_at"
        class="banner mono"
        :class="activeChannel.last_test_ok ? 'banner-success' : 'banner-danger'"
        style="font-size: 12px; margin: 4px 0 12px"
      >
        最近测试（{{ activeChannel.last_test_at }}）：{{ activeChannel.last_test_ok ? '成功' : '失败' }} · {{ activeChannel.last_test_msg }}
      </div>

      <div class="row" style="justify-content: space-between; margin-top: 10px; gap: 10px">
        <div class="row" style="gap: 8px">
          <input
            v-if="activeChannelId === 'email'"
            class="input"
            style="width: 220px"
            v-model.trim="testTargets.email"
            placeholder="测试收件箱（默认管理员邮箱）"
          />
          <input
            v-else-if="activeChannelId === 'wimotek_notify'"
            class="input mono"
            style="width: 230px"
            type="password"
            autocomplete="off"
            v-model.trim="testTargets.wimotek_notify"
            placeholder="临时测试 SendKey（留空用已保存/ENV）"
          />
          <button
            v-if="activeChannel.supports_test !== false"
            class="btn btn-sm"
            :disabled="testingChannel === activeChannelId"
            @click="testChannel(activeChannelId)"
          >
            {{ testingChannel === activeChannelId ? '推送中...' : '发送测试通知' }}
          </button>
        </div>

        <div class="row" style="gap: 8px">
          <span
            v-if="saveFeedback[activeChannelId]"
            class="save-status"
            :class="saveFeedback[activeChannelId].ok ? 'save-status-ok' : 'save-status-error'"
          >
            {{ saveFeedback[activeChannelId].ok ? '✓' : '✕' }} {{ saveFeedback[activeChannelId].text }}
          </span>
          <button
            class="btn btn-primary"
            :disabled="savingChannel === activeChannelId"
            @click="saveChannel(activeChannelId)"
          >
            {{ savingChannel === activeChannelId ? '正在保存...' : `保存 [${activeChannel.display_name || activeChannel.name}]` }}
          </button>
        </div>
      </div>
    </div>

    <!-- 事件路由规则 -->
    <div class="subcard" style="margin-bottom: 16px">
      <div class="card-title" style="font-size: 14px; margin-bottom: 10px">
        <span>事件通知路由规则</span>
        <div class="row" style="gap: 8px">
          <span
            v-if="routingFeedback"
            class="save-status"
            :class="routingFeedback.ok ? 'save-status-ok' : 'save-status-error'"
          >
            {{ routingFeedback.ok ? '✓' : '✕' }} {{ routingFeedback.text }}
          </span>
          <button class="btn btn-sm btn-primary" :disabled="savingRouting" @click="saveRouting">
            {{ savingRouting ? '保存中...' : '保存路由规则' }}
          </button>
        </div>
      </div>
      <div class="grid-2" style="gap: 10px; margin-bottom: 12px">
        <label class="switch-row" :class="{ active: routing.node_offline }">
          <span>
            <span class="switch-row-title">节点离线告警</span>
            <span class="switch-row-desc">边缘节点隧道异常断开时推送告警</span>
          </span>
          <span class="switch switch-sm">
            <input type="checkbox" v-model="routing.node_offline" />
            <span class="switch-track"></span>
          </span>
        </label>
        <label class="switch-row" :class="{ active: routing.recharge_paid }">
          <span>
            <span class="switch-row-title">充值到账通知</span>
            <span class="switch-row-desc">租户充值订单支付确认入账后通知</span>
          </span>
          <span class="switch switch-sm">
            <input type="checkbox" v-model="routing.recharge_paid" />
            <span class="switch-track"></span>
          </span>
        </label>
        <label class="switch-row" :class="{ active: routing.security_alert }">
          <span>
            <span class="switch-row-title">安全异常告警</span>
            <span class="switch-row-desc">高频爆破拦截、异常登录等事件推送</span>
          </span>
          <span class="switch switch-sm">
            <input type="checkbox" v-model="routing.security_alert" />
            <span class="switch-track"></span>
          </span>
        </label>
        <label class="switch-row" :class="{ active: routing.backup_failed }">
          <span>
            <span class="switch-row-title">数据库备份失败告警</span>
            <span class="switch-row-desc">SQLite / MySQL 备份异常时即时通知</span>
          </span>
          <span class="switch switch-sm">
            <input type="checkbox" v-model="routing.backup_failed" />
            <span class="switch-track"></span>
          </span>
        </label>
      </div>
      <div class="row" style="gap: 10px; align-items: flex-end">
        <div class="field" style="margin-bottom: 0; max-width: 320px; width: 100%">
          <label>默认来源名称（source 字段）</label>
          <input class="input" v-model.trim="routing.default_source" placeholder="Chromium Sync SaaS" />
        </div>
        <span class="muted" style="font-size: 11.5px; padding-bottom: 8px">
          启用的事件会异步推送到全部已开启的通知渠道，失败仅记日志不阻塞主业务。
        </span>
      </div>
    </div>

    <!-- 最近投递记录 -->
    <div class="subcard">
      <div class="card-title" style="font-size: 14px; margin-bottom: 10px">
        <span>最近投递记录（最多保留 50 条）</span>
        <span class="muted mono" style="font-size: 11px">共 {{ logs.length }} 条</span>
      </div>
      <div v-if="logs.length === 0" class="muted" style="font-size: 12.5px; padding: 8px 0">
        暂无投递记录，可先在上方点击「发送测试通知」验证链路。
      </div>
      <div v-else class="table-wrap">
        <table>
          <thead>
            <tr>
              <th>时间</th>
              <th>渠道</th>
              <th>事件</th>
              <th>优先级</th>
              <th>标题</th>
              <th>状态</th>
              <th>说明</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(item, idx) in logs" :key="`${item.time}-${idx}`">
              <td class="mono muted" style="white-space: nowrap">{{ item.time }}</td>
              <td class="mono">{{ item.channel }}</td>
              <td class="mono">{{ item.event }}</td>
              <td>
                <span class="tag" :class="priorityTagClass(item.priority)">
                  {{ item.priority || 'normal' }}
                </span>
              </td>
              <td>{{ item.title }}</td>
              <td>
                <span class="tag" :class="item.ok ? 'tag-ok' : 'tag-danger'">
                  {{ item.ok ? '成功' : '失败' }}
                </span>
              </td>
              <td class="muted" style="font-size: 12px; max-width: 280px; word-break: break-all">{{ item.message }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { apiFetch } from '../../api'

const emit = defineEmits(['notify'])
const channels = ref([])
const logs = ref([])
const activeId = ref('wimotek_notify')
const drafts = reactive({})
const testTargets = reactive({
  email: '',
  wimotek_notify: '',
})
const routing = reactive({
  node_offline: true,
  recharge_paid: true,
  security_alert: true,
  backup_failed: true,
  default_source: 'Chromium Sync SaaS',
})

const loading = ref(false)
const savingChannel = ref('')
const testingChannel = ref('')
const savingRouting = ref(false)
const saveFeedback = reactive({})
const routingFeedback = ref(null)

const activeChannel = computed(
  () => channels.value.find((c) => (c.channel_id || c.id) === activeId.value) || channels.value[0] || null,
)
const activeChannelId = computed(() => activeChannel.value?.channel_id || activeChannel.value?.id || '')

function nowTimeStr() {
  const d = new Date()
  const pad = (n) => String(n).padStart(2, '0')
  return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

function priorityTagClass(p) {
  if (p === 'critical') return 'tag-danger'
  if (p === 'high') return 'tag-warn'
  if (p === 'low') return ''
  return 'tag-info'
}

function applyChannels(list) {
  channels.value = Array.isArray(list) ? list : []
  for (const ch of channels.value) {
    const cid = ch.channel_id || ch.id
    drafts[cid] = {
      ...(ch.config || {}),
      enabled: Boolean(ch.enabled),
      clear_smtp_pass: false,
      clear_send_key: false,
      clear_secret: false,
    }
  }
  if (channels.value.length > 0 && !channels.value.find((c) => (c.channel_id || c.id) === activeId.value)) {
    activeId.value = channels.value[0].channel_id || channels.value[0].id
  }
}

function applyRouting(r) {
  if (!r || typeof r !== 'object') return
  routing.node_offline = r.node_offline !== false
  routing.recharge_paid = r.recharge_paid !== false
  routing.security_alert = r.security_alert !== false
  routing.backup_failed = r.backup_failed !== false
  routing.default_source = r.default_source || 'Chromium Sync SaaS'
}

async function load(showFeedback = false) {
  if (loading.value) return
  loading.value = true
  try {
    const res = await apiFetch('/api/notifications/channels')
    applyChannels(res.channels || [])
    if (res.routing) applyRouting(res.routing)
    if (Array.isArray(res.logs)) logs.value = res.logs
    if (showFeedback) {
      emit('notify', { message: '通知渠道与投递日志已刷新', type: 'info' })
    }
  } catch (e) {
    emit('notify', { message: e.message || '加载通知中心失败', type: 'error' })
  } finally {
    loading.value = false
  }
}

async function saveChannel(channelId) {
  if (savingChannel.value) return
  savingChannel.value = channelId
  try {
    const draft = drafts[channelId] || {}
    const res = await apiFetch(`/api/notifications/channels/${channelId}`, {
      method: 'POST',
      body: JSON.stringify(draft),
    })
    saveFeedback[channelId] = { ok: true, text: `已保存 ${nowTimeStr()}` }
    emit('notify', { message: res.message || '通知渠道配置已保存', type: 'ok' })
    if (Array.isArray(res.channels)) {
      applyChannels(res.channels)
    } else {
      await load(false)
    }
  } catch (e) {
    saveFeedback[channelId] = { ok: false, text: '保存失败' }
    emit('notify', { message: e.message || '保存失败', type: 'error' })
  } finally {
    savingChannel.value = ''
  }
}

async function quickToggleChannel(ch) {
  const cid = ch.channel_id || ch.id
  if (!drafts[cid] || savingChannel.value) return
  drafts[cid].enabled = !ch.enabled
  await saveChannel(cid)
}

async function testChannel(channelId) {
  if (testingChannel.value) return
  testingChannel.value = channelId
  try {
    const target = testTargets[channelId] ? String(testTargets[channelId]).trim() : ''
    const payload = target ? { target } : {}
    const res = await apiFetch(`/api/notifications/channels/${channelId}/test`, {
      method: 'POST',
      body: JSON.stringify(payload),
    })
    if (Array.isArray(res.channels)) applyChannels(res.channels)
    if (Array.isArray(res.logs)) logs.value = res.logs
    emit('notify', { message: res.message || '测试推送已发送', type: 'ok' })
  } catch (e) {
    emit('notify', { message: e.message || '测试推送失败', type: 'error' })
    await load(false)
  } finally {
    testingChannel.value = ''
  }
}

async function saveRouting() {
  if (savingRouting.value) return
  savingRouting.value = true
  try {
    const res = await apiFetch('/api/notifications/routing', {
      method: 'POST',
      body: JSON.stringify({ ...routing }),
    })
    if (res.routing) applyRouting(res.routing)
    routingFeedback.value = { ok: true, text: `已保存 ${nowTimeStr()}` }
    emit('notify', { message: res.message || '路由规则已保存', type: 'ok' })
  } catch (e) {
    routingFeedback.value = { ok: false, text: '保存失败' }
    emit('notify', { message: e.message || '保存路由规则失败', type: 'error' })
  } finally {
    savingRouting.value = false
  }
}

onMounted(() => load(false))
</script>
