<template>
  <PageShell :title="$t('alerts.title')" :desc="$t('alerts.subtitle')" testid="alerts" :error="store.error">
    <div v-if="!canWrite" class="muted" data-testid="write-denied-hint">{{ $t('common.write_denied') }}</div>
    <div class="stats">
      <div class="stat rose">
        <div class="stat-v">{{ store.critical.length }}</div>
        <div class="stat-l">{{ $t('alerts.stat_critical') }}</div>
      </div>
      <div class="stat amber">
        <div class="stat-v">{{ store.warning.length }}</div>
        <div class="stat-l">{{ $t('alerts.stat_warning') }}</div>
      </div>
      <div class="stat indigo">
        <div class="stat-v">{{ store.list.length }}</div>
        <div class="stat-l">{{ $t('alerts.stat_active') }}</div>
      </div>
      <div class="stat teal">
        <div class="stat-v">{{ ackedCount }}</div>
        <div class="stat-l">{{ $t('alerts.stat_handled') }}</div>
      </div>
    </div>

    <div class="flowbar">
      <Button variant="primary" size="md" @click="store.fetchAlerts()" data-testid="alerts-refresh-btn">↻ {{ $t('common.refresh') }}</Button>
    </div>

    <div v-if="store.loading && !store.list.length" class="muted" data-testid="alerts-loading">{{ $t('common.loading') }}</div>
    <div v-else-if="!store.list.length" class="muted" data-testid="alerts-empty"><Icon name="success" :size="14" /> {{ $t('alerts.empty') }}</div>

    <div
      v-for="a in store.list"
      :key="a.alertID"
      class="alert"
      :class="{ warn: a.severity !== 'critical' }"
    >
      <div class="alert-head">
        <b>[{{ a.severity }}]</b>
        <StatusBadge :status="alertStatus(a)" :text="alertStatusText(a)" />
      </div>
      {{ $t('alerts.device_label') }} {{ a.deviceID }} ｜ {{ $t('alerts.agent_label') }} {{ a.agentID }}
      <small v-if="a.comment" class="muted"><br />{{ $t('alerts.comment_label') }}{{ a.comment }}</small>
      <br />{{ a.message }}
      <br /><small class="muted">{{ fmtTime(a.createdAt) }}</small>
      <!-- AIOps 根因分析（SSE 推送后缓存到 store） -->
      <div v-if="getRootCause(a)" class="root-cause">
        <span class="rc-label">{{ $t('alerts.root_cause') }}:</span>
        <span class="rc-desc">{{ getRootCause(a).description }}</span>
        <span class="rc-conf">{{ $t('alerts.confidence') }} {{ (getRootCause(a).confidence * 100).toFixed(0) }}%</span>
      </div>
      <!-- 链路追踪（SSE 推送 traceID 后缓存到 store） -->
      <div v-if="store.traceIDs[a.alertID]" class="root-cause rc-trace">
        <span class="rc-label">{{ $t('alerts.trace_id') }}:</span>
        <Button variant="ghost" size="sm" @click="goToTrace(a)" data-testid="alert-trace-link">{{ store.traceIDs[a.alertID] }}</Button>
      </div>
      <div class="alert-actions">
        <Button
          variant="ghost"
          size="sm"
          @click="openResolution(a)"
          data-testid="alert-resolution-btn"
        >{{ $t('alerts.resolution_view') }}</Button>
        <Button
          variant="ghost"
          size="sm"
          @click="openAssessment(a)"
          data-testid="alert-assessment-btn"
        >{{ $t('alerts.assessment_view') }}</Button>
        <template v-if="(a.status || 'firing') === 'firing'">
          <Button
            variant="primary"
            size="sm"
            :disabled="!canWrite || (isActing(a.alertID))"
            :title="!canWrite ? $t('common.write_denied') : (isActing(a.alertID) ? $t('common.loading') : '')"
            @click="onAck(a.alertID)"
            data-testid="alert-ack-btn"
          >{{ $t('alerts.ack') }}</Button>
          <Button
            variant="ghost"
            size="sm"
            :disabled="!canWrite || (isActing(a.alertID))"
            :title="!canWrite ? $t('common.write_denied') : (isActing(a.alertID) ? $t('common.loading') : '')"
            @click="onSilence(a.alertID)"
            data-testid="alert-silence-btn"
          >{{ $t('alerts.silence') }}</Button>
        </template>
        <span v-else class="muted" style="font-size:12px">
          {{ $t('alerts.handler') }}{{ a.acknowledgedBy || '—' }}<template v-if="a.status === 'silenced' && a.silencedUntil">{{ $t('alerts.silenced_until') }}{{ a.silencedUntil }}</template>
        </span>
      </div>
    </div>

    <!-- 静默时长输入（替代 prompt） -->
    <PromptModal
      v-model="durationModal.show"
      test-id="silence-duration-modal"
      :title="$t('alerts.silence_duration_title')"
      :message="$t('alerts.silence_duration_prompt')"
      :default-value="'1440'"
      placeholder="1440"
      @confirm="onDurationConfirm"
    />
    <!-- 静默备注输入（替代 prompt） -->
    <PromptModal
      v-model="commentModal.show"
      test-id="silence-comment-modal"
      :title="$t('alerts.silence_comment_title')"
      :message="$t('alerts.silence_comment_prompt')"
      @confirm="onCommentConfirm"
    />
    <!-- 错误提示（替代 alert） -->
    <ConfirmModal
      v-model="confirmState.show"
      :title="confirmState.title"
      :message="confirmState.message"
      info
    />
    <!-- 告警处理结果抽屉：只读展示 LEVEE ai-change/v1 回执 -->
    <DetailDrawer
      :open="resolutionDrawer.open"
      :title="$t('alerts.resolution_title')"
      @close="closeResolution"
    >
      <template v-if="resolutionDrawer.alert">
        <div class="res-head">
          <div><b>[{{ resolutionDrawer.alert.severity }}]</b> {{ resolutionDrawer.alert.message }}</div>
          <div class="res-sub muted">
            {{ $t('alerts.device_label') }} {{ resolutionDrawer.alert.deviceID }} ｜
            {{ $t('alerts.agent_label') }} {{ resolutionDrawer.alert.agentID }}
          </div>
          <div class="res-sub muted">{{ fmtTime(resolutionDrawer.alert.createdAt) }}</div>
        </div>
        <div class="res-note">{{ $t('alerts.resolution_ack_note') }}</div>

        <div v-if="resolutionState.loading" class="muted" data-testid="alert-resolution-loading">{{ $t('common.loading') }}</div>
        <div v-else-if="resolutionState.error" class="res-error" data-testid="alert-resolution-error">
          <div>{{ resolutionState.error }}</div>
          <Button variant="ghost" size="sm" @click="refreshResolution" data-testid="alert-resolution-retry">{{ $t('alerts.resolution_refresh') }}</Button>
        </div>
        <div v-else-if="!resolutionState.data && resolutionState.delivery" class="res-note" data-testid="alert-resolution-delivery">
          <span class="res-chip">{{ resolutionDeliveryText(resolutionState.delivery.state) }}</span>
          <div class="muted">{{ $t('alerts.resolution_delivery_attempts') }}: {{ resolutionState.delivery.attempts ?? 0 }}</div>
          <div v-if="resolutionState.delivery.lastError" class="muted">{{ resolutionState.delivery.lastError }}</div>
        </div>
        <div v-else-if="!resolutionState.data" class="muted" data-testid="alert-resolution-none">
          <div>{{ $t('alerts.resolution_none') }}</div>
          <Button variant="ghost" size="sm" @click="refreshResolution" data-testid="alert-resolution-refresh">{{ $t('alerts.resolution_refresh') }}</Button>
        </div>
        <template v-else>
          <div class="res-outcome" data-testid="alert-resolution-outcome">{{ resolutionOutcome(resolutionState.data) }}</div>
          <div class="res-chips">
            <span class="res-chip">{{ resolutionText('alert', resolutionState.data.alert_resolution) }}</span>
            <span class="res-chip">{{ resolutionText('final', resolutionState.data.final_state) }}</span>
            <span class="res-chip">{{ resolutionText('verify', resolutionState.data.verification && resolutionState.data.verification.status) }}</span>
            <span class="res-chip">{{ resolutionText('rollback', resolutionState.data.rollback && resolutionState.data.rollback.status) }}</span>
          </div>
          <p v-if="resolutionState.data.summary" class="res-summary-text">{{ resolutionState.data.summary }}</p>

          <table class="res-table">
            <tbody>
              <tr><th>{{ $t('alerts.resolution_change_id') }}</th><td>{{ resolutionState.data.change_id || '—' }}</td></tr>
              <tr><th>{{ $t('alerts.resolution_proposal_id') }}</th><td>{{ resolutionState.data.proposal_id || '—' }}</td></tr>
              <tr><th>{{ $t('alerts.resolution_id') }}</th><td>{{ resolutionState.data.resolution_id || '—' }}</td></tr>
              <tr><th>{{ $t('alerts.resolution_started') }}</th><td>{{ fmtOptionalTime(resolutionState.data.started_at) }}</td></tr>
              <tr><th>{{ $t('alerts.resolution_completed') }}</th><td>{{ fmtOptionalTime(resolutionState.data.completed_at) }}</td></tr>
            </tbody>
          </table>

          <h4>{{ $t('alerts.resolution_execution') }}</h4>
          <div class="res-grid">
            <div><span class="muted">{{ $t('alerts.resolution_steps') }}</span> {{ executionPair(resolutionState.data.execution, 'steps') }}</div>
            <div><span class="muted">{{ $t('alerts.resolution_targets') }}</span> {{ executionPair(resolutionState.data.execution, 'targets') }}</div>
            <div><span class="muted">{{ $t('alerts.resolution_duration') }}</span> {{ executionDuration(resolutionState.data.execution) }}</div>
          </div>

          <h4>{{ $t('alerts.resolution_verification') }} · {{ resolutionText('verify', resolutionState.data.verification && resolutionState.data.verification.status) }}</h4>
          <table v-if="resolutionState.data.verification && resolutionState.data.verification.checks && resolutionState.data.verification.checks.length" class="res-table">
            <thead>
              <tr>
                <th>{{ $t('alerts.resolution_check_name') }}</th>
                <th>{{ $t('alerts.resolution_check_status') }}</th>
                <th>{{ $t('alerts.resolution_check_observed') }}</th>
                <th>{{ $t('alerts.resolution_check_expected') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="c in resolutionState.data.verification.checks" :key="c.name">
                <td>{{ c.name }}</td>
                <td>{{ resolutionText('verify', c.status) }}</td>
                <td>{{ c.observed || '—' }}</td>
                <td>{{ c.expected || '—' }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="muted">{{ $t('alerts.resolution_no_checks') }}</div>

          <h4>{{ $t('alerts.resolution_rollback') }} · {{ resolutionText('rollback', resolutionState.data.rollback && resolutionState.data.rollback.status) }}</h4>
          <div v-if="resolutionState.data.rollback && resolutionState.data.rollback.summary" class="res-summary-text">{{ resolutionState.data.rollback.summary }}</div>
          <div v-else class="muted">{{ $t('alerts.resolution_no_rollback_summary') }}</div>

          <h4>{{ $t('alerts.resolution_audit') }}</h4>
          <table class="res-table">
            <tbody>
              <tr>
                <th>{{ $t('alerts.resolution_audit_verified') }}</th>
                <td>{{ resolutionState.data.audit && resolutionState.data.audit.verified ? $t('alerts.resolution_yes') : $t('alerts.resolution_no') }}</td>
              </tr>
              <tr><th>{{ $t('alerts.resolution_chain_id') }}</th><td>{{ (resolutionState.data.audit && resolutionState.data.audit.chain_id) || '—' }}</td></tr>
              <tr><th>{{ $t('alerts.resolution_learning') }}</th><td>{{ resolutionState.data.learning_eligible ? $t('alerts.resolution_learning_eligible') : $t('alerts.resolution_learning_ineligible') }}</td></tr>
            </tbody>
          </table>

          <template v-if="resolutionState.data.error">
            <h4>{{ $t('alerts.resolution_error') }}</h4>
            <table class="res-table">
              <tbody>
                <tr><th>{{ $t('alerts.resolution_error_code') }}</th><td>{{ resolutionState.data.error.code || '—' }}</td></tr>
                <tr><th>{{ $t('alerts.resolution_error_message') }}</th><td>{{ resolutionState.data.error.message || '—' }}</td></tr>
                <tr><th>{{ $t('alerts.resolution_error_retryable') }}</th><td>{{ resolutionState.data.error.retryable ? $t('alerts.resolution_yes') : $t('alerts.resolution_no') }}</td></tr>
              </tbody>
            </table>
          </template>
        </template>
      </template>
    </DetailDrawer>

    <!-- 人工建议评估抽屉：与「处理结果」物理分区，append-only 评估记录，不写 learning_eligible -->
    <DetailDrawer
      :open="assessmentDrawer.open"
      :title="$t('alerts.assessment_title')"
      @close="closeAssessment"
    >
      <template v-if="assessmentDrawer.alert">
        <div class="res-note">{{ $t('alerts.assessment_note') }}</div>
        <div v-if="assessmentState.loading" class="muted" data-testid="alert-assessment-loading">{{ $t('common.loading') }}</div>
        <div v-else-if="assessmentState.error" class="res-error" data-testid="alert-assessment-error">
          <div>{{ assessmentState.error }}</div>
          <Button variant="ghost" size="sm" @click="refreshAssessment" data-testid="alert-assessment-retry">{{ $t('alerts.assessment_refresh') }}</Button>
        </div>
        <template v-else>
          <div v-if="assessmentState.metrics && assessmentState.metrics.runs" class="res-note" data-testid="alert-assessment-summary">
            <span>{{ $t('alerts.assessment_summary') }}: </span>
            <b>{{ assessmentState.metrics.adopted }}</b> {{ $t('alerts.assessment_adopted') }} ·
            <b>{{ assessmentState.metrics.edited }}</b> {{ $t('alerts.assessment_edited') }} ·
            <b>{{ assessmentState.metrics.rejected }}</b> {{ $t('alerts.assessment_rejected') }}
            <span class="muted"> · {{ $t('alerts.assessment_summary_note') }}</span>
          </div>
          <form class="assessment-form" @submit.prevent="submitAssessment" data-testid="alert-assessment-form">
            <label class="assessment-field">
              <span>{{ $t('alerts.assessment_disposition') }}</span>
              <select v-model="assessmentForm.disposition" data-testid="alert-assessment-disposition">
                <option value="adopted">{{ $t('alerts.assessment_adopted') }}</option>
                <option value="edited">{{ $t('alerts.assessment_edited') }}</option>
                <option value="rejected">{{ $t('alerts.assessment_rejected') }}</option>
              </select>
            </label>
            <label class="assessment-field">
              <span>{{ $t('alerts.assessment_reason') }}</span>
              <textarea
                v-model="assessmentForm.reason"
                rows="3"
                :required="assessmentForm.disposition !== 'adopted'"
                :placeholder="assessmentForm.disposition === 'adopted' ? '' : $t('alerts.assessment_reason_required')"
                data-testid="alert-assessment-reason"
              ></textarea>
            </label>
            <label v-if="assessmentForm.disposition === 'edited'" class="assessment-field">
              <span>{{ $t('alerts.assessment_edit_summary') }}</span>
              <textarea v-model="assessmentForm.editSummary" rows="2" data-testid="alert-assessment-edit-summary"></textarea>
            </label>
            <div v-if="assessmentForm.error" class="res-error" data-testid="alert-assessment-submit-error">{{ assessmentForm.error }}</div>
            <Button
              variant="primary"
              size="sm"
              type="submit"
              :disabled="!canAssess || assessmentForm.busy"
              :title="!canAssess ? $t('common.write_denied') : ''"
              data-testid="alert-assessment-submit"
            >{{ $t('alerts.assessment_submit') }}</Button>
          </form>

          <div v-if="!assessmentState.data || !assessmentState.data.length" class="muted" data-testid="alert-assessment-none">
            {{ $t('alerts.assessment_none') }}
          </div>
          <div v-else class="assessment-list" data-testid="alert-assessment-list">
            <div v-for="item in assessmentState.data" :key="item.assessment_id" class="assessment-item">
              <div>
                <span class="res-chip">{{ assessmentText(item.disposition) }}</span>
                <span class="muted">{{ $t('alerts.assessment_assessed_by') }} {{ item.assessed_by || '—' }}</span>
              </div>
              <div v-if="item.reason" class="assessment-reason">{{ item.reason }}</div>
              <div v-if="item.edit_summary" class="muted">{{ $t('alerts.assessment_edit_summary') }}: {{ item.edit_summary }}</div>
              <div class="muted">{{ $t('alerts.assessment_created_at') }} {{ fmtOptionalTime(item.created_at) }}</div>
            </div>
          </div>
        </template>
      </template>
    </DetailDrawer>

    <!-- ADR-2026-11-15 §ADR-3：服务端分页 -->
    <Pagination
      v-if="store.total > store.pageSize"
      :page="store.page"
      :page-size="store.list.length"
      :limit="store.pageSize"
      :total="store.total"
      @prev="store.fetchAlerts(store.page - 1)"
      @next="store.fetchAlerts(store.page + 1)"
    />
  </PageShell>
</template>

<script setup>
import PageShell from '@/components/PageShell.vue'
import { computed, reactive, onMounted, defineAsyncComponent } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { useAlertStore } from '@/stores/alert'
import { useRouter } from 'vue-router'
import { t } from '@/i18n'
import StatusBadge from '@/components/StatusBadge.vue'
import Icon from '@/components/Icon.vue'
import ConfirmModal from '@/components/ConfirmModal.vue'
import DetailDrawer from '@/components/DetailDrawer.vue'
import { fmtTime } from '@/composables/useFormatTime'
import Button from "@/components/ui/Button.vue"
import Pagination from '@/components/Pagination.vue'
// PromptModal 仅少数页面使用，改为异步加载减小首屏 components chunk
const PromptModal = defineAsyncComponent(() => import('@/components/PromptModal.vue'))

const store = useAlertStore()
const router = useRouter()


// 写操作门：与后端权限同源；复合串由 hasPerm OR 语义判定。
const auth = useAuthStore()
const canWrite = computed(() => auth.hasPerm('alert:ack/alert:silence'))
// 人工建议评估写门：与后端 recommendation:assess 同源（仅 admin）。
const canAssess = computed(() => auth.hasPerm('recommendation:assess'))
const ackedCount = computed(() =>
  store.list.filter((a) => (a.status || 'firing') !== 'firing').length
)

function alertStatus(a) {
  const s = a.status || 'firing'
  return s === 'acknowledged' ? 'acknowledged' : s === 'silenced' ? 'silenced' : 'firing'
}
function alertStatusText(a) {
  const s = a.status || 'firing'
  return s === 'acknowledged' ? t('alerts.status_acknowledged') : s === 'silenced' ? t('alerts.status_silenced') : t('alerts.status_firing')
}

// 告警处理结果抽屉：数据来自只读 GET /alerts/{id}/resolution。
const resolutionDrawer = reactive({ open: false, alert: null })
const resolutionState = computed(() => {
  const alert = resolutionDrawer.alert
  if (!alert) return { loading: false, loaded: false, error: '', data: null, delivery: null }
  return store.resolutions[alert.alertID] || { loading: false, loaded: false, error: '', data: null, delivery: null }
})

const RESOLUTION_DELIVERY_KEYS = {
  pending: 'alerts.resolution_delivery_pending',
  retry: 'alerts.resolution_delivery_retry',
  sending: 'alerts.resolution_delivery_sending',
  delivered: 'alerts.resolution_delivery_delivered',
  failed: 'alerts.resolution_delivery_failed',
  unknown: 'alerts.resolution_delivery_unknown'
}
function resolutionDeliveryText(state) {
  const key = RESOLUTION_DELIVERY_KEYS[state]
  return key ? t(key) : (state || '—')
}

const RESOLUTION_STATUS_KEYS = {
  alert: {
    resolved: 'alerts.resolution_alert_resolved',
    mitigated: 'alerts.resolution_alert_mitigated',
    not_resolved: 'alerts.resolution_alert_not_resolved',
    unknown: 'alerts.resolution_alert_unknown'
  },
  final: {
    succeeded: 'alerts.resolution_final_succeeded',
    failed: 'alerts.resolution_final_failed',
    partially_completed: 'alerts.resolution_final_partially_completed',
    rolled_back: 'alerts.resolution_final_rolled_back',
    cancelled: 'alerts.resolution_final_cancelled'
  },
  verify: {
    passed: 'alerts.resolution_verify_passed',
    failed: 'alerts.resolution_verify_failed',
    not_run: 'alerts.resolution_verify_not_run',
    unknown: 'alerts.resolution_verify_unknown'
  },
  rollback: {
    not_needed: 'alerts.resolution_rollback_not_needed',
    succeeded: 'alerts.resolution_rollback_succeeded',
    failed: 'alerts.resolution_rollback_failed',
    partial: 'alerts.resolution_rollback_partial'
  }
}

function resolutionText(group, value) {
  if (!value) return '—'
  const key = RESOLUTION_STATUS_KEYS[group] && RESOLUTION_STATUS_KEYS[group][value]
  return key ? t(key) : value
}

function resolutionOutcome(data) {
  if (!data) return ''
  const verification = data.verification ? data.verification.status : ''
  if (data.alert_resolution === 'resolved' && data.final_state === 'succeeded' && verification === 'passed') {
    return t('alerts.resolution_outcome_resolved')
  }
  if (data.final_state === 'rolled_back') return t('alerts.resolution_outcome_rolled_back')
  if (data.alert_resolution === 'not_resolved') return t('alerts.resolution_outcome_not_resolved')
  if (data.alert_resolution === 'unknown' || verification === 'unknown') return t('alerts.resolution_outcome_unknown')
  return t('alerts.resolution_outcome_partial')
}

function openResolution(alert) {
  resolutionDrawer.alert = alert
  resolutionDrawer.open = true
  store.fetchResolution(alert.alertID).catch(() => {})
}
function closeResolution() {
  resolutionDrawer.open = false
}
function refreshResolution() {
  if (resolutionDrawer.alert) store.fetchResolution(resolutionDrawer.alert.alertID).catch(() => {})
}

// 人工建议评估抽屉：读写与 Resolution 完全分离。
const assessmentDrawer = reactive({ open: false, alert: null })
const assessmentState = computed(() => {
  const alert = assessmentDrawer.alert
  if (!alert) return { loading: false, loaded: false, error: '', data: [], metrics: null }
  return store.assessments[alert.alertID] || { loading: false, loaded: false, error: '', data: [], metrics: null }
})
const assessmentForm = reactive({ disposition: 'adopted', reason: '', editSummary: '', busy: false, error: '' })
const ASSESSMENT_KEYS = {
  adopted: 'alerts.assessment_adopted',
  edited: 'alerts.assessment_edited',
  rejected: 'alerts.assessment_rejected'
}
function assessmentText(value) {
  const key = ASSESSMENT_KEYS[value]
  return key ? t(key) : (value || '—')
}
function openAssessment(alert) {
  assessmentDrawer.alert = alert
  assessmentDrawer.open = true
  assessmentForm.disposition = 'adopted'
  assessmentForm.reason = ''
  assessmentForm.editSummary = ''
  assessmentForm.error = ''
  store.fetchAssessments(alert.alertID).catch(() => {})
}
function closeAssessment() {
  assessmentDrawer.open = false
}
function refreshAssessment() {
  if (assessmentDrawer.alert) store.fetchAssessments(assessmentDrawer.alert.alertID).catch(() => {})
}
async function submitAssessment() {
  if (!assessmentDrawer.alert || assessmentForm.busy) return
  assessmentForm.error = ''
  if (assessmentForm.disposition !== 'adopted' && !assessmentForm.reason.trim()) {
    assessmentForm.error = t('alerts.assessment_reason_required')
    return
  }
  assessmentForm.busy = true
  const body = {
    disposition: assessmentForm.disposition,
    reason: assessmentForm.reason,
    ...(assessmentForm.disposition === 'edited' ? { edit_summary: assessmentForm.editSummary } : {})
  }
  try {
    await store.submitAssessment(assessmentDrawer.alert.alertID, body)
    assessmentForm.reason = ''
    assessmentForm.editSummary = ''
    assessmentForm.disposition = 'adopted'
  } catch (e) {
    const apiError = e.j?.error
    const message = typeof apiError === 'string' ? apiError : (apiError?.message || '')
    assessmentForm.error = message || t('error.assessmentSubmitFailed')
  } finally {
    assessmentForm.busy = false
  }
}

function fmtOptionalTime(value) {
  if (!value || String(value).startsWith('0001-01-01')) return '—'
  return fmtTime(value)
}
function executionPair(execution, prefix) {
  if (!execution) return '—'
  const ok = execution[prefix + '_succeeded'] || 0
  const total = execution[prefix + '_total'] || 0
  return `${ok}/${total}`
}
function executionDuration(execution) {
  if (!execution || !execution.duration_seconds) return '0s'
  return `${execution.duration_seconds}s`
}

// 获取告警的 AIOps 根因（SSE 推送后缓存到 store）
function getRootCause(a) {
  return store.rootCauses[a.alertID]
}

// 跳转到链路追踪详情
function goToTrace(a) {
  const traceID = store.traceIDs[a.alertID]
  if (traceID) {
    router.push({ name: 'trace', query: { traceID } })
  }
}

// 错误提示弹窗（替代 alert）
const confirmState = reactive({ show: false, title: '', message: '' })
function showConfirm(title, message) {
  confirmState.title = title
  confirmState.message = message
  confirmState.show = true
}

// 静默流程：先输入时长，再输入备注，最后调用 API
const durationModal = reactive({ show: false, id: null })
const commentModal = reactive({ show: false, id: null, duration: 1440 })

// 在飞态（P1-8 余项）：同一告警的 ack/silence 请求未返回前禁用按钮 + handler 重入守卫——
// 连击会造成重复 ack 与重复静默（两个接口都不幂等，且会重复写审计）。
const actingIds = reactive(new Set())
function isActing(id) { return actingIds.has(id) }

async function onAck(id) {
  if (actingIds.has(id)) return
  actingIds.add(id)
  try { await store.ack(id) }
  catch (e) { showConfirm(t('common.error'), t('alerts.ack_failed') + (e.j?.error || e.s)) }
  finally { actingIds.delete(id) }
}

function onSilence(id) {
  durationModal.id = id
  durationModal.show = true
}

function onDurationConfirm(value) {
  let minutes = parseInt(value, 10)
  if (isNaN(minutes) || minutes <= 0) minutes = 1440
  commentModal.id = durationModal.id
  commentModal.duration = minutes
  commentModal.show = true
}

async function onCommentConfirm(value) {
  const comment = value || ''
  const id = commentModal.id
  const duration = commentModal.duration
  if (actingIds.has(id)) return          // 重入守卫：静默请求在飞时不重复下发
  actingIds.add(id)
  try { await store.silence(id, { durationMinutes: duration, comment }) }
  catch (e) { showConfirm(t('common.error'), t('alerts.silence_failed') + (e.j?.error || e.s)) }
  finally { actingIds.delete(id) }
}

onMounted(() => { if (!store.list.length) store.fetchAlerts() })
</script>

<style scoped>
.stats { display: grid; grid-template-columns: repeat(4, 1fr); gap: 14px; margin-bottom: 18px; }
.stat {
  background: var(--surface); border: 1px solid var(--border);
  border-radius: var(--radius); padding: 14px 16px;
  border-top: 3px solid var(--accent); box-shadow: var(--shadow);
}

.alert {
  background: var(--fail-soft); border: 1px solid var(--fail-bg);
  padding: 10px 13px; border-radius: var(--radius-sm);
  margin-top: 8px; font-size: 13px;
}
.alert.warn { background: var(--warn-soft); border-color: var(--warn-bg); }
.alert-head { display: flex; align-items: center; gap: 6px; margin-bottom: 4px; }
.alert-actions { margin-top: 8px; display: flex; gap: 8px; align-items: center; }

.root-cause {
  margin-top: 6px; padding: 6px 10px; background: var(--muted-soft);
  border-radius: var(--radius-sm); font-size: 12.5px;
}
.root-cause .rc-label { color: var(--text-2); font-weight: 600; margin-right: 6px; }
.root-cause .rc-desc { color: var(--text); margin-right: 8px; }
.root-cause .rc-conf { color: var(--text-2); font-size: 11.5px; }

.res-head { margin-bottom: 8px; }
.res-sub { font-size: 12px; margin-top: 2px; }
.res-note {
  margin: 10px 0; padding: 8px 10px; background: var(--muted-soft);
  border-radius: var(--radius-sm); font-size: 12.5px;
}
.res-outcome { font-weight: 600; margin: 10px 0 6px; }
.res-chips { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 8px; }
.res-chip {
  padding: 2px 8px; border-radius: 999px; background: var(--muted-soft);
  color: var(--text-2); font-size: 12px;
}
.res-summary-text { font-size: 12.5px; margin: 6px 0; }
.res-table {
  width: 100%; border-collapse: collapse; font-size: 12.5px; margin-top: 6px;
}
.res-table th, .res-table td {
  text-align: left; padding: 5px 8px; border-bottom: 1px solid var(--border); vertical-align: top;
}
.res-table th { color: var(--text-2); font-weight: 600; width: 38%; }
.res-grid {
  display: grid; grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px 12px; font-size: 12.5px; margin-top: 6px;
}
.res-error { color: var(--fail); font-size: 12.5px; display: grid; gap: 6px; justify-items: start; }
.assessment-form { display: grid; gap: 10px; margin: 12px 0; padding: 12px; border: 1px solid var(--border); border-radius: 8px; }
.assessment-field { display: grid; gap: 4px; font-size: 12.5px; }
.assessment-field select, .assessment-field textarea {
  font: inherit; padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px;
  background: var(--bg-1); color: var(--text-1);
}
.assessment-list { display: grid; gap: 8px; margin-top: 12px; }
.assessment-item { display: grid; gap: 4px; padding: 10px; border: 1px solid var(--border); border-radius: 8px; font-size: 12.5px; }
.assessment-reason { white-space: pre-wrap; }
@media (max-width: 768px) { .stats { grid-template-columns: repeat(2, 1fr); } }
</style>
