// 告警相关 API
import { getJSON, postJSON, postEmpty } from './request'

export const getAlerts = (params) => getJSON('/alerts', params)
export const getAlertResolution = (id) => getJSON(`/alerts/${encodeURIComponent(id)}/resolution`)
// OPS-ASSESS-P1-01：人工建议评估（与 Resolution 物理分区，评估不得写 learning_eligible）
export const getRecommendationAssessments = (id) => getJSON(`/alerts/${encodeURIComponent(id)}/recommendation-assessments`)
export const createRecommendationAssessment = (id, body) => postJSON(`/alerts/${encodeURIComponent(id)}/recommendation-assessments`, body)
export const ackAlert = (id) => postEmpty(`/alerts/${encodeURIComponent(id)}/ack`)
export const silenceAlert = (id, body) => postJSON(`/alerts/${encodeURIComponent(id)}/silence`, body)