<template>
  <div class="setup-viewport">
    <div class="setup-shell" style="max-width: 780px">
      <div class="card">
        <h2 class="card-title">
          <span>Chromium Sync SaaS · 平台首次初始化向导</span>
          <span class="tag tag-info">步骤 {{ step }} / 4</span>
        </h2>

        <div class="wizard-steps">
          <div
            v-for="item in steps"
            :key="item.num"
            class="wizard-step"
            :class="{ active: step === item.num, done: step > item.num }"
            @click="goStep(item.num)"
          >
            <span class="wizard-step-num">{{ step > item.num ? '✓' : item.num }}</span>
            <span>{{ item.label }}</span>
          </div>
        </div>

        <!-- Step 1: 数据库与缓存 -->
        <div v-if="step === 1" class="wizard-panel">
          <div class="banner banner-info" style="margin-bottom: 14px">
            选择持久化数据库引擎与可选 Redis 高速缓存。安装完成后，安装向导与所有初始化接口将被彻底移除并跳转控制台。
          </div>

          <div class="grid-2" style="margin-bottom: 14px">
            <label class="engine-card" :class="{ selected: form.db_type === 'sqlite' }" @click="selectDB('sqlite')">
              <div class="engine-title">SQLite WAL（内置推荐）</div>
              <div class="muted" style="font-size: 12px; margin-top: 4px">零外部依赖，开箱即用，适合单机部署</div>
            </label>
            <label class="engine-card" :class="{ selected: form.db_type === 'mysql' }" @click="selectDB('mysql')">
              <div class="engine-title">MySQL 8.0+（生产集群）</div>
              <div class="muted" style="font-size: 12px; margin-top: 4px">外置高并发关系型数据库（utf8mb4）</div>
            </label>
          </div>

          <div v-if="form.db_type === 'mysql'" class="grid-3" style="margin-bottom: 10px">
            <div class="field"><label>MySQL 主机</label><input class="input" v-model="form.mysql_host" placeholder="127.0.0.1" /></div>
            <div class="field"><label>MySQL 端口</label><input class="input mono" type="number" v-model.number="form.mysql_port" /></div>
            <div class="field"><label>数据库名</label><input class="input" v-model="form.mysql_database" placeholder="chromium_sync_saas" /></div>
            <div class="field"><label>MySQL 用户名</label><input class="input" v-model="form.mysql_user" placeholder="root" /></div>
            <div class="field"><label>MySQL 密码</label><input class="input" type="password" v-model="form.mysql_password" placeholder="••••••" /></div>
          </div>

          <div class="row" style="margin-bottom: 16px; gap: 10px">
            <button type="button" class="btn btn-sm" @click="testDb" :disabled="testingDb">
              {{ testingDb ? '探测中...' : '测试数据库连通性' }}
            </button>
            <span v-if="dbMsg" :style="{ color: dbOk ? '#34d399' : '#f87171', fontSize: '12px' }">{{ dbMsg }}</span>
          </div>

          <hr style="border: 0; border-top: 1px solid var(--border); margin: 14px 0" />

          <div class="field">
            <label>Redis 缓存连接串（可选，留空自动使用内置 SQLite Cache）</label>
            <div class="row" style="gap: 8px">
              <input class="input mono" style="flex: 1" v-model="form.redis_url" placeholder="redis://127.0.0.1:6379/0" />
              <button type="button" class="btn btn-sm" v-if="form.redis_url.trim()" @click="testRedis" :disabled="testingRedis">
                {{ testingRedis ? '探测中...' : '测试 Redis' }}
              </button>
            </div>
            <div v-if="redisMsg" style="font-size: 12px; margin-top: 4px" :style="{ color: redisOk ? '#34d399' : '#fbbf24' }">{{ redisMsg }}</div>
          </div>
        </div>

        <!-- Step 2: 管理员与站点 -->
        <div v-else-if="step === 2" class="wizard-panel">
          <div class="grid-2">
            <div class="field">
              <label>超级管理员用户名（至少 2 个字符）</label>
              <input class="input" v-model="form.admin_username" placeholder="admin" />
            </div>
            <div class="field">
              <label>管理员邮箱（选填）</label>
              <input class="input" v-model="form.admin_email" placeholder="admin@example.com" />
            </div>
            <div class="field">
              <label>管理员登录密码（至少 6 位）</label>
              <input class="input" type="password" v-model="form.admin_password" placeholder="至少 6 位安全密码" />
            </div>
            <div class="field">
              <label>确认登录密码</label>
              <input class="input" type="password" v-model="confirmPassword" placeholder="再次输入管理员密码" />
            </div>
          </div>
          <div class="field" style="margin-top: 8px">
            <label>平台对外访问地址（选填，用于反代域名与节点接入命令生成）</label>
            <input class="input mono" v-model="form.hub_public_url" placeholder="https://hub.example.com（留空自动识别）" />
          </div>
        </div>

        <!-- Step 3: 邮件与平台策略 -->
        <div v-else-if="step === 3" class="wizard-panel">
          <div class="grid-2" style="margin-bottom: 12px">
            <div class="field">
              <label>平台默认市场加价抽成 (bps, 2000 = 20%)</label>
              <input class="input mono" type="number" v-model.number="form.saas_platform_fee_bps" min="0" max="10000" />
            </div>
            <div class="field" style="display: flex; flex-direction: column; justify-content: flex-end; gap: 10px">
              <label class="switch switch-sm">
                <input type="checkbox" v-model="form.saas_allow_public_register" />
                <span class="switch-track"></span>
                <span class="switch-state" :class="{ on: form.saas_allow_public_register }">开放首页公开注册</span>
              </label>
              <label class="switch switch-sm">
                <input type="checkbox" v-model="form.saas_require_email_verify" />
                <span class="switch-track"></span>
                <span class="switch-state" :class="{ on: form.saas_require_email_verify }">注册强制邮箱验证码认证</span>
              </label>
            </div>
          </div>

          <hr style="border: 0; border-top: 1px solid var(--border); margin: 14px 0" />

          <h3 style="margin: 0 0 10px; font-size: 14px; color: #f8fafc">
            SMTP 邮件服务器配置
            <span class="muted" style="font-weight: 400; font-size: 12px">（选填，可在后台「通知中心」随时调整）</span>
          </h3>
          <div class="grid-3">
            <div class="field">
              <label>SMTP 服务器地址</label>
              <input class="input" v-model="form.smtp_host" placeholder="smtp.yeah.net / smtp.qq.com" />
            </div>
            <div class="field">
              <label>SMTP 端口</label>
              <input class="input mono" type="number" v-model.number="form.smtp_port" />
            </div>
            <div class="field">
              <label>安全传输协议</label>
              <select class="select" v-model="form.smtp_ssl">
                <option :value="true">SSL / TLS (推荐 465)</option>
                <option :value="false">STARTTLS / 明文 (587/25)</option>
              </select>
            </div>
            <div class="field">
              <label>发信邮箱账号</label>
              <input class="input" v-model="form.smtp_user" placeholder="noreply@example.com" />
            </div>
            <div class="field">
              <label>SMTP 密码 / 授权码</label>
              <input class="input" type="password" v-model="form.smtp_pass" placeholder="邮箱授权码或密码" />
            </div>
            <div class="field">
              <label>发件人展示名称</label>
              <input class="input" v-model="form.smtp_sender_name" placeholder="Wimotek SaaS Hub" />
            </div>
          </div>
          <div class="row" style="margin-top: 8px; gap: 10px">
            <input class="input" style="max-width: 240px" v-model="testSmtpTo" placeholder="测试收件邮箱（默认发信账号）" />
            <button type="button" class="btn btn-sm" @click="testSmtp" :disabled="testingSmtp">
              {{ testingSmtp ? '正在发信...' : '测试 SMTP 发信' }}
            </button>
            <span v-if="smtpMsg" :style="{ color: smtpOk ? '#34d399' : '#f87171', fontSize: '12px' }">{{ smtpMsg }}</span>
          </div>
        </div>

        <!-- Step 4: 核对并完成 -->
        <div v-else class="wizard-panel">
          <div v-if="completed" class="banner" style="background: rgba(16, 185, 129, 0.14); border: 1px solid rgba(16, 185, 129, 0.45); color: #6ee7b7">
            平台初始化已完成，安装路由已下线。正在跳转控制台...
          </div>
          <template v-else>
            <div class="banner banner-info" style="margin-bottom: 14px">
              请确认以下初始化信息。点击「完成初始化」后将创建管理员账户、永久移除安装路由并自动登录控制台。
            </div>
            <div class="summary-box mono">
              <div><span class="muted">数据库引擎：</span><strong>{{ form.db_type.toUpperCase() }}</strong><span v-if="form.db_type === 'mysql'"> ({{ form.mysql_user }}@{{ form.mysql_host }}:{{ form.mysql_port }}/{{ form.mysql_database }})</span></div>
              <div><span class="muted">缓存引擎：</span><strong>{{ form.redis_url.trim() ? 'Redis（断线自动回退 SQLite Cache）' : '内置 SQLite WAL Cache' }}</strong></div>
              <div><span class="muted">超级管理员：</span><strong>{{ form.admin_username }}</strong><span v-if="form.admin_email"> ({{ form.admin_email }})</span></div>
              <div><span class="muted">对外访问地址：</span><strong>{{ form.hub_public_url.trim() || '自动识别请求域名' }}</strong></div>
              <div><span class="muted">平台抽成比例：</span><strong>{{ (Number(form.saas_platform_fee_bps || 0) / 100).toFixed(2) }}%</strong> ({{ form.saas_platform_fee_bps }} bps)</div>
              <div><span class="muted">注册策略：</span><strong>{{ form.saas_allow_public_register ? '开放注册' : '关闭注册' }} · {{ form.saas_require_email_verify ? '需邮箱验证' : '免邮箱验证' }}</strong></div>
              <div><span class="muted">SMTP 发信：</span><strong>{{ form.smtp_host.trim() && form.smtp_user.trim() ? `${form.smtp_host}:${form.smtp_port} (${form.smtp_user})` : '暂未配置（可稍后在后台开启）' }}</strong></div>
            </div>
          </template>
        </div>

        <div v-if="err" class="banner banner-danger" style="margin-top: 12px">{{ err }}</div>

        <div v-if="!completed" class="row" style="justify-content: space-between; margin-top: 18px; padding-top: 14px; border-top: 1px solid var(--border)">
          <button v-if="step > 1" type="button" class="btn" @click="step -= 1; err = ''" :disabled="submitting">上一步</button>
          <span v-else></span>
          <button v-if="step < 4" type="button" class="btn btn-primary" @click="nextStep">下一步</button>
          <button v-else type="button" class="btn btn-primary" @click="submit" :disabled="submitting">
            {{ submitting ? '正在初始化并跳转...' : '完成初始化并进入控制台' }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup>
import { onMounted, reactive, ref } from 'vue'
import { apiFetch } from '../../api'

const emit = defineEmits(['completed'])

const steps = [
  { num: 1, label: '数据库与缓存' },
  { num: 2, label: '管理员与站点' },
  { num: 3, label: '邮件与策略' },
  { num: 4, label: '核对并完成' },
]

const step = ref(1)
const completed = ref(false)
const confirmPassword = ref('')

const form = reactive({
  db_type: 'sqlite',
  mysql_host: '127.0.0.1',
  mysql_port: 3306,
  mysql_user: 'root',
  mysql_password: '',
  mysql_database: 'chromium_sync_saas',
  redis_url: '',
  admin_username: 'admin',
  admin_email: '',
  admin_password: '',
  hub_public_url: '',
  saas_platform_fee_bps: 2000,
  saas_allow_public_register: true,
  saas_require_email_verify: false,
  smtp_host: '',
  smtp_port: 465,
  smtp_ssl: true,
  smtp_sender_name: 'Wimotek SaaS Hub',
  smtp_user: '',
  smtp_pass: '',
})

const testSmtpTo = ref('')
const dbMsg = ref('')
const dbOk = ref(false)
const redisMsg = ref('')
const redisOk = ref(false)
const smtpMsg = ref('')
const smtpOk = ref(false)
const err = ref('')
const testingDb = ref(false)
const testingRedis = ref(false)
const testingSmtp = ref(false)
const submitting = ref(false)

onMounted(async () => {
  try {
    const st = await apiFetch('/api/setup/status')
    if (st && st.setup_required === false) {
      window.location.replace('/')
      return
    }
    const d = st?.defaults || {}
    if (d.db_type) form.db_type = d.db_type
    if (d.mysql_host) form.mysql_host = d.mysql_host
    if (d.mysql_port) form.mysql_port = d.mysql_port
    if (d.mysql_user) form.mysql_user = d.mysql_user
    if (d.mysql_database) form.mysql_database = d.mysql_database
    if (d.redis_url) form.redis_url = d.redis_url
    if (d.hub_public_url) form.hub_public_url = d.hub_public_url
    if (d.saas_platform_fee_bps !== undefined) form.saas_platform_fee_bps = Number(d.saas_platform_fee_bps)
    if (d.saas_allow_public_register !== undefined) form.saas_allow_public_register = Boolean(d.saas_allow_public_register)
    if (d.saas_require_email_verify !== undefined) form.saas_require_email_verify = Boolean(d.saas_require_email_verify)
    if (d.smtp_host) form.smtp_host = d.smtp_host
    if (d.smtp_port) form.smtp_port = d.smtp_port
  } catch (e) {
    // 若安装路由已下线，直接返回首页
    if (/404|不存在/i.test(String(e?.message || ''))) {
      window.location.replace('/')
    }
  }
})

function selectDB(type) {
  form.db_type = type
  dbMsg.value = ''
  dbOk.value = false
}

function goStep(target) {
  if (completed.value || target >= step.value) return
  err.value = ''
  step.value = target
}

async function testDb() {
  testingDb.value = true
  dbMsg.value = ''
  try {
    const res = await apiFetch('/api/setup/test-db', { method: 'POST', body: JSON.stringify(form) })
    dbOk.value = Boolean(res.ok)
    dbMsg.value = res.message || (res.ok ? '连接成功' : '数据库连接失败')
  } catch (e) {
    dbOk.value = false
    dbMsg.value = e.message
  } finally {
    testingDb.value = false
  }
}

async function testRedis() {
  testingRedis.value = true
  redisMsg.value = ''
  try {
    const res = await apiFetch('/api/setup/test-redis', { method: 'POST', body: JSON.stringify({ redis_url: form.redis_url.trim() }) })
    redisOk.value = Boolean(res.ok)
    redisMsg.value = res.message || (res.ok ? 'Redis 连接成功' : 'Redis 连接失败，保存后仍会自动回退至 SQLite Cache')
  } catch (e) {
    redisOk.value = false
    redisMsg.value = e.message
  } finally {
    testingRedis.value = false
  }
}

async function testSmtp() {
  if (!form.smtp_host.trim() || !form.smtp_user.trim()) {
    smtpOk.value = false
    smtpMsg.value = '请先填写 SMTP 服务器地址与发信账号'
    return
  }
  testingSmtp.value = true
  smtpMsg.value = ''
  try {
    const recipient = (testSmtpTo.value || form.admin_email || form.smtp_user).trim()
    const res = await apiFetch('/api/setup/test-smtp', {
      method: 'POST',
      body: JSON.stringify({
        smtp_host: form.smtp_host.trim(),
        smtp_port: Number(form.smtp_port) || 465,
        smtp_ssl: form.smtp_ssl,
        smtp_sender_name: form.smtp_sender_name.trim(),
        smtp_user: form.smtp_user.trim(),
        smtp_pass: form.smtp_pass,
        to_email: recipient,
        test_to: recipient,
      }),
    })
    smtpOk.value = Boolean(res.ok)
    smtpMsg.value = res.message || (res.ok ? 'SMTP 测试邮件发送成功' : 'SMTP 测试失败')
  } catch (e) {
    smtpOk.value = false
    smtpMsg.value = e.message
  } finally {
    testingSmtp.value = false
  }
}

async function nextStep() {
  err.value = ''
  if (step.value === 1) {
    if (form.db_type === 'mysql' && (!form.mysql_host.trim() || !form.mysql_database.trim() || !form.mysql_user.trim())) {
      err.value = '请完整填写 MySQL 主机、库名与用户名'
      return
    }
    if (!dbOk.value) {
      await testDb()
      if (!dbOk.value) {
        err.value = dbMsg.value || '请先确保数据库连通性测试通过'
        return
      }
    }
  } else if (step.value === 2) {
    if (form.admin_username.trim().length < 2) {
      err.value = '管理员用户名至少需要 2 个字符'
      return
    }
    if (form.admin_password.length < 6) {
      err.value = '管理员密码长度不得少于 6 位'
      return
    }
    if (form.admin_password !== confirmPassword.value) {
      err.value = '两次输入的管理员密码不一致'
      return
    }
  }
  if (step.value < 4) step.value += 1
}

async function submit() {
  if (submitting.value || completed.value) return
  submitting.value = true
  err.value = ''
  try {
    const res = await apiFetch('/api/setup/complete', {
      method: 'POST',
      body: JSON.stringify({
        ...form,
        admin_username: form.admin_username.trim(),
        admin_email: form.admin_email.trim(),
        redis_url: form.redis_url.trim(),
        hub_public_url: form.hub_public_url.trim(),
        smtp_host: form.smtp_host.trim(),
        smtp_user: form.smtp_user.trim(),
        smtp_sender_name: form.smtp_sender_name.trim(),
      }),
    })
    if (res.token) {
      localStorage.setItem('saas_token', res.token)
    }
    completed.value = true
    if (typeof window !== 'undefined' && window.history?.replaceState) {
      window.history.replaceState({}, '', '/')
    }
    setTimeout(() => emit('completed', res), 300)
  } catch (e) {
    err.value = e.message
  } finally {
    submitting.value = false
  }
}
</script>

<style scoped>
.wizard-steps {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 8px;
  margin: 14px 0 18px;
}
.wizard-step {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  padding: 8px 6px;
  border-radius: 8px;
  border: 1px solid var(--border);
  background: rgba(15, 23, 42, 0.55);
  color: #94a3b8;
  font-size: 12px;
  cursor: pointer;
}
.wizard-step.active {
  border-color: #38bdf8;
  color: #e0f2fe;
  background: rgba(14, 165, 233, 0.14);
  font-weight: 600;
}
.wizard-step.done {
  border-color: rgba(16, 185, 129, 0.5);
  color: #6ee7b7;
}
.wizard-step-num {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 18px;
  height: 18px;
  border-radius: 999px;
  border: 1px solid currentColor;
  font-size: 11px;
}
.wizard-panel {
  min-height: 220px;
}
.engine-card {
  display: block;
  padding: 14px;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: rgba(15, 23, 42, 0.5);
  cursor: pointer;
}
.engine-card.selected {
  border-color: #38bdf8;
  background: rgba(14, 165, 233, 0.12);
}
.engine-title {
  font-size: 14px;
  font-weight: 600;
  color: #f8fafc;
}
.summary-box {
  padding: 14px 16px;
  border-radius: 10px;
  border: 1px solid var(--border);
  background: rgba(2, 6, 23, 0.6);
  font-size: 12px;
  line-height: 2;
  color: #e2e8f0;
}
</style>
