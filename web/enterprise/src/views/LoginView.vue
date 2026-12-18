<template>
  <div class="auth-page">
    <!-- 装饰背景 -->
    <div class="auth-bg">
      <div class="bg-blob blob-1"></div>
      <div class="bg-blob blob-2"></div>
    </div>

    <!-- 登录卡片 -->
    <div class="auth-card">
      <!-- 品牌 -->
      <div class="brand">
        <div class="logo">
          <Icon name="brand" :size="22" />
        </div>
        <h1>{{ $t('app.title') }}</h1>
        <p class="sub">{{ $t('login.subtitle') }}</p>
      </div>

      <!-- 表单 -->
      <form class="auth-form" data-testid="login-form" @submit.prevent="onSubmit">
        <!-- 2FA（B1）：TOTP 挑战态只渲染验证码输入，隐藏账号密码表单 -->
        <template v-if="needTotp">
          <div class="field">
            <label>{{ $t('login.totp_code') }}</label>
            <input
              v-model.trim="authStore.totpCode"
              type="text"
              inputmode="numeric"
              autocomplete="one-time-code"
              :placeholder="$t('login.totp_placeholder')"
              :disabled="loading"
              data-testid="login-totp-code"
            />
          </div>
        </template>
        <template v-else>
          <div class="field">
            <label>{{ $t('login.username') }}</label>
            <input
              v-model.trim="username"
              type="text"
              autocomplete="username"
              :placeholder="$t('login.username')"
              :disabled="loading"
              data-testid="login-username"
            />
          </div>
          <div class="field">
            <label>{{ $t('login.password') }}</label>
            <input
              v-model.trim="password"
              type="password"
              autocomplete="current-password"
              :placeholder="$t('login.password')"
              :disabled="loading"
              data-testid="login-password"
            />
          </div>
        </template>

        <!-- 登录态失效（含分批切流导致的会话易主）跳回来时的原因提示：非错误、不阻断填写 -->
        <div v-if="notice" class="notice-msg" data-testid="login-notice">
          <Icon name="clock" :size="14" />
          <span>{{ notice }}</span>
        </div>

        <div v-if="error" class="err-msg" data-testid="login-error">
          <Icon name="warning" :size="14" />
          <span>{{ error }}</span>
        </div>

        <Button variant="primary" size="md" native-type="submit" :class="['submit-btn']" :disabled="loading" data-testid="login-submit">
          <Icon v-if="loading" name="refresh" :size="16" class="spin" />
          <Icon v-else name="login" :size="16" />
          <span>{{ loading ? $t('login.loading') : $t('login.submit') }}</span>
        </Button>
      </form>

      <!-- 顶栏小工具：主题 + 语言 -->
      <div class="auth-tools">
        <Button variant="primary" size="md" :class="['tool-btn']" @click="themeStore.toggle()" :title="themeStore.isDark ? $t('topbar.theme_light') : $t('topbar.theme_dark')">
          <Icon :name="themeStore.isDark ? 'theme-light' : 'theme-dark'" :size="16" />
        </Button>
        <Button variant="primary" size="md" :class="['tool-btn']" @click="toggleLang" :title="$t('topbar.lang')">
          <Icon name="lang" :size="16" />
          <span>{{ currentLang === 'zh' ? '中' : 'EN' }}</span>
        </Button>
      </div>
    </div>
  </div>
</template>

<script setup>
// 登录页 — 全屏居中卡片，调用后端 /auth/login
import { computed, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useThemeStore } from '@/stores/theme'
import { currentLang, setLang, t } from '@/i18n'
import Icon from '@/components/Icon.vue'
import { LOGIN_REASON_SESSION_EXPIRED } from '@/api/request'
import Button from "@/components/ui/Button.vue"

const router = useRouter()
const route = useRoute()
const authStore = useAuthStore()
const themeStore = useThemeStore()

const username = ref('')
const password = ref('')
const error = ref('')
const loading = ref(false)

// 2FA（B1）：登录响应 2faRequired=true 后，challenge token 存于 authStore.totpChallenge。
const needTotp = computed(() => !!authStore.totpChallenge)

// ?reason=session_expired ⇒ 说明"为什么让你重登"。路由对象在单测里被 mock 成 {} 或最小对象，
// 故整链可选访问，缺失时静默不显示。
const notice = computed(() => (route?.query?.reason === LOGIN_REASON_SESSION_EXPIRED ? t('login.session_expired') : ''))

async function onSubmit() {
  error.value = ''
  // 2FA 挑战态：验证码提交走 verifyTotp（响应与登录成功同形状）。
  if (needTotp.value) {
    if (!authStore.totpCode) { error.value = t('login.totp_required'); return }
    loading.value = true
    try {
      const result = await authStore.verifyTotp(authStore.totpChallenge, authStore.totpCode)
      authStore.cancelTotp()
      if (result.mustChangePassword) {
        router.push('/change-password')
      } else {
        router.push('/overview')
      }
    } catch (e) {
      // 错码/挑战过期：清挑战回账号密码表单（单次有效语义——须重走登录拿新挑战）。
      authStore.cancelTotp()
      error.value = e.j?.error || (e.s === 429 ? t('error.tooManyRequests') : t('login.totp_invalid'))
    } finally {
      loading.value = false
    }
    return
  }
  if (!username.value) { error.value = t('login.need_username'); return }
  if (!password.value) { error.value = t('login.need_password'); return }
  loading.value = true
  try {
    const result = await authStore.login(username.value, password.value)
    if (result.mustChangePassword) {
      router.push('/change-password')
    } else if (!authStore.totpChallenge) {
      router.push('/overview')
    }
    // 2faRequired 分支：authStore 已置 totpChallenge，渲染层切到输码框，不跳转。
  } catch (e) {
    // 429（登录限流）时优先给出准确提示，其余场景透传后端 error 文案，最后才回退通用文案。
    if (!authStore.totpChallenge) {
      error.value = e.j?.error || (e.s === 429 ? t('error.tooManyRequests') : t('login.invalid_credentials'))
    }
  } finally {
    loading.value = false
  }
}

function toggleLang() {
  setLang(currentLang.value === 'zh' ? 'en' : 'zh')
}
</script>

<style scoped>

/* 装饰背景：两个柔光圆斑 */
.auth-bg { position: absolute; inset: 0; z-index: 0; pointer-events: none; }

.blob-1 {
  width: 420px; height: 420px;
  background: var(--indigo);
  top: -120px; left: -120px;
}
.blob-2 {
  width: 380px; height: 380px;
  background: var(--sky);
  bottom: -100px; right: -100px;
}

.auth-card {
  position: relative; z-index: 1;
  width: 420px; max-width: 92vw;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  box-shadow: var(--shadow);
  padding: 32px 28px 24px;
}

.brand { text-align: center; margin-bottom: 24px; }
.brand .logo {
  width: 52px; height: 52px; border-radius: 14px;
  background: linear-gradient(135deg, var(--indigo), var(--sky));
  display: inline-flex; align-items: center; justify-content: center;
  color: #fff;
  box-shadow: 0 6px 20px rgba(99,102,241,.4);
  margin-bottom: 12px;
}
.brand h1 { font-size: 18px; color: var(--text); }
.brand .sub { font-size: 12.5px; color: var(--text-3); margin: 4px 0 0; }

.field input { width: 100%; }

/* 原因提示：中性色，与错误提示（红）区分——会话失效不是用户操作错误 */
.notice-msg {
  display: flex; align-items: center; gap: 6px;
  font-size: 12.5px; color: var(--text-2);
  background: var(--bg-2); border: 1px solid var(--border);
  padding: 7px 10px; border-radius: var(--radius-sm);
}

.submit-btn {
  display: flex; align-items: center; justify-content: center; gap: 8px;
  width: 100%; height: 40px; font-size: 14px; font-weight: 600;
  margin-top: 4px;
}

@keyframes spin { to { transform: rotate(360deg); } }

.auth-switch {
  text-align: center; margin-top: 18px;
  font-size: 12.5px; color: var(--text-3);
}
.auth-switch a { color: var(--accent); }

</style>