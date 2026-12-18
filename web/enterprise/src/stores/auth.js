// 认证 store — 双 HttpOnly Cookie（at+rt）会话，前端不持有令牌。
// 登录/注册成功后由服务端下发 Cookie；token 续期由 request.js 静默刷新完成。
// isLoggedIn 以当前 user 是否存在为准（首次加载经 fetchMe 从 Cookie 恢复会话）。
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import { authApi } from '@/api/auth'
import { LOGIN_REASON_SESSION_EXPIRED, redirectToLogin, setUnauthorizedHandler } from '@/api/request'
import { t } from '@/i18n'

export const useAuthStore = defineStore('auth', () => {
  // 当前用户对象 {id, username, email, status, roleIDs, permissions, ...}（后端驼峰 JSON）
  const user = ref(null)
  // 加载/错误状态
  const loading = ref(false)
  const error = ref('')
  // 首登强制改密令牌（mustChangePassword=true 时由登录响应带回，5min 一次性）
  const changePasswordToken = ref('')
  // 2FA 登录挑战（B1）：登录响应 2faRequired=true 时的 challengeToken（120s 一次性）。
  // 非空 ⇒ 登录页渲染 TOTP 输码框；verifyTotp 成功或 cancelTotp 后清空。
  const totpChallenge = ref('')
  const totpCode = ref('')

  // 是否已登录：以 user 是否存在为准（会话由 Cookie 维持，前端不存令牌）。
  const isLoggedIn = computed(() => !!user.value)

  // 会话初始化就绪标志：fetchMe() 完成后 resolve。
  // 路由守卫需 await ready 后再判断 isLoggedIn，避免冷启动时序竞争
  // （user 初始为 null → 守卫误判未登录 → 已登录用户被重定向到 /login）。
  let _readyResolve
  const ready = new Promise((resolve) => { _readyResolve = resolve })
  // 是否已完成首次会话恢复（同步可读，便于守卫与 App.vue 快速判断）
  const initialized = ref(false)

  // 当前用户有效权限集合（来自 /auth/me 的 permissions 字段，由后端按角色展开）。
  const permissions = computed(() => user.value?.permissions || [])

  // 是否拥有某权限：required 为空表示无权限门槛（始终可见）；
  // 若权限集合为空（如未下发权限/匿名会话）则一律拒绝——避免前端权限门控形同虚设。
  // 与后端 requireProd 闸同源，侧栏/操作按当前用户权限严格过滤（UI 权限门控）。
  function hasPerm(required) {
    if (!required) return true
    const ps = permissions.value
    if (ps.length === 0) return false
    // 复合权限串用 '/' 分隔表示「任一满足」（OR）——多个后端权限点对应同一个前端操作
    // （如设备下发任务 = provision:execute 或 device:delete）。
    // 单一权限串保持原 includes 语义，对现有调用零影响。
    if (required.includes('/')) {
      return required.split('/').some((p) => ps.includes(p))
    }
    return ps.includes(required)
  }

  // 登录
  async function login(username, password) {
    loading.value = true
    error.value = ''
    changePasswordToken.value = ''
    try {
      const { j } = await authApi.login(username, password)
      user.value = j.user || null
      // 后端 authResponse 为驼峰 JSON tag（mustChangePassword/changePasswordToken）。
      // 此处只做一次映射，token 存入 ref 供 ChangePasswordView 提交时使用。
      if (j.mustChangePassword) {
        changePasswordToken.value = j.changePasswordToken || ''
      }
      return j
    } catch (e) {
      // 2FA（B1）：TOTP 启用用户的登录被 403 挑战拦下（口令已过、第二因子待验）。
      // 不当错误展示：把挑战 token 交给登录页分支渲染输码框，用户凭码走 verifyTotp。
      if (e.j?.['2faRequired'] && e.j?.challengeToken) {
        totpChallenge.value = e.j.challengeToken
        error.value = ''
        return e.j
      }
      error.value = e.j?.error || t('error.loginFailed')
      throw e
    } finally {
      loading.value = false
    }
  }

  // 2FA 验证（TOTP）：凭登录挑战 token + 认证器当前码换会话（响应形状与登录成功一致）。
  async function verifyTotp(challengeToken, code) {
    loading.value = true
    error.value = ''
    try {
      const { j } = await authApi.verify2fa(challengeToken, code)
      user.value = j.user || null
      if (j.mustChangePassword) {
        changePasswordToken.value = j.changePasswordToken || ''
      }
      return j
    } catch (e) {
      error.value = e.j?.error || t('error.loginFailed')
      throw e
    } finally {
      loading.value = false
    }
  }

  // 放弃本次 2FA 挑战（返回账号密码表单重登）。
  function cancelTotp() {
    totpChallenge.value = ''
    totpCode.value = ''
  }

  // 强制改密（首次登录）
  async function changePassword(oldPassword, newPassword) {
    loading.value = true
    error.value = ''
    try {
      const { j } = await authApi.changePassword(
      oldPassword,
      newPassword,
      changePasswordToken.value || undefined
    )
      changePasswordToken.value = ''
      return j
    } catch (e) {
      error.value = e.j?.error || t('error.changePasswordFailed')
      throw e
    } finally {
      loading.value = false
    }
  }

  // 注册（仅当后端开放公开注册时可用；企业版默认关闭，入口已隐藏）
  async function register(username, password, email) {
    loading.value = true
    error.value = ''
    try {
      const { j } = await authApi.register(username, password, email)
      user.value = j.user || null
      return j
    } catch (e) {
      error.value = e.j?.error || t('error.registerFailed')
      throw e
    } finally {
      loading.value = false
    }
  }

  // 拉取当前用户信息（从 Cookie 恢复会话；at 过期时由 request.js 静默刷新后重试）。
  // 仅当 at/rt 均不存在（确无会话）时跳过，避免冷启动对匿名用户发起无意义 401。
  // 完成后 resolve ready Promise，路由守卫据此解除阻塞。
  async function fetchMe() {
    try {
      const me = await authApi.me()
      user.value = me
      return me
    } catch (e) {
      if (e.s === 401) user.value = null
      return null
    } finally {
      initialized.value = true
      _readyResolve()
    }
  }

  // 清空会话状态（刷新失败/手动登出时调用）
  function clearSession() {
    user.value = null
  }

  // 退出登录（清 Cookie + 吊销 rt 由后端完成）
  async function logout() {
    try {
      await authApi.logout()
    } catch { /* 忽略网络错误，前端仍清状态 */ }
    user.value = null
  }

  // 注册未授权回调：刷新失败 → 清会话并跳登录。
  // 跳转逻辑复用 request.js 的 redirectToLogin：这里此前手抄了第二份"防死循环"正则，
  // 两份一旦漂移就会出现"在登录页还往登录页跳"的死循环——复用即可根除。
  //
  // **只有确实持有过会话才带 reason**（登录态失效），否则裸跳 /login：
  //   · 匿名访客访问受保护路由（从没登录过）——说"登录状态已失效"是假话；
  //   · 用户刚主动登出后再访问——他刚登出，再提示"失效"同样莫名其妙。
  // 两个场景都由 mock E2E 钉住（e2e/auth.spec.js 断言 URL 收尾为 /login）。
  function onUnauthorized() {
    const hadSession = user.value !== null
    user.value = null
    redirectToLogin(hadSession ? LOGIN_REASON_SESSION_EXPIRED : undefined)
  }
  setUnauthorizedHandler(onUnauthorized)

  return { user, loading, error, isLoggedIn, changePasswordToken, totpChallenge, totpCode, permissions, hasPerm, login, verifyTotp, cancelTotp, register, changePassword, fetchMe, logout, clearSession, ready, initialized }
})
