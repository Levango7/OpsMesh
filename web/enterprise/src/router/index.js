// 路由表 — 概览 + 运维 + 资产 + 交付 + 观测 + 系统管理 + 登录/注册
import { createRouter, createWebHistory } from 'vue-router'
import { watch, defineComponent, h } from 'vue'
import { useAuthStore } from '@/stores/auth'
import { t, currentLang, loadRouteDomain } from '@/i18n'
import { toast } from '@/utils/toast'

const RouteSkeleton = defineComponent({
  name: 'RouteSkeleton',
  setup() {
    return () =>
      h('div', { class: 'route-skeleton', style: { padding: '22px' } }, [
        h('div', { class: 'skeleton-line', style: { width: '30%', height: '28px', marginBottom: '18px' } }),
        h('div', { class: 'skeleton-line', style: { width: '60%', height: '16px', marginBottom: '12px' } }),
        h('div', { class: 'skeleton-line', style: { width: '45%', height: '16px', marginBottom: '12px' } }),
        h('div', { class: 'skeleton-line', style: { width: '80%', height: '16px', marginBottom: '24px' } }),
        h('div', { class: 'skeleton-card', style: { height: '120px', marginBottom: '16px' } }),
        h('div', { class: 'skeleton-card', style: { height: '120px' } })
      ])
  }
})

const routes = [
  // 公共路由：登录 / 注册 / 修改密码
  { path: '/login', name: 'login', component: () => import('@/views/LoginView.vue'), meta: { public: true, title: 'login.title' } },
  { path: '/register', name: 'register', component: () => import('@/views/RegisterView.vue'), meta: { public: true, title: 'register.title' } },
  { path: '/change-password', name: 'change-password', component: () => import('@/views/ChangePasswordView.vue'), meta: { public: true, title: 'change_password.title' } },

  // 概览
  { path: '/', redirect: '/overview' },
  { path: '/overview', name: 'overview', component: () => import('@/views/OverviewView.vue'), meta: { title: 'nav.home', group: '概览', icon: 'home', requirePerm: '', prefetch: true } },

  // 运维管理
  { path: '/devices', name: 'devices', component: () => import('@/views/DevicesView.vue'), meta: { title: 'nav.devices', group: '运维管理', icon: 'device', requirePerm: 'device:read', prefetch: true } },
  { path: '/devices/:id', name: 'device-detail', component: () => import('@/views/DeviceDetailView.vue'), meta: { title: 'device_detail.title', group: '运维管理', icon: 'device', requirePerm: 'device:read', hideInNav: true } },
  { path: '/tasks', name: 'tasks', component: () => import('@/views/TasksView.vue'), meta: { title: 'nav.tasks', group: '运维管理', icon: 'task', requirePerm: 'task:read' } },
  { path: '/dead-letter', name: 'dead-letter', component: () => import('@/views/DeadLetterView.vue'), meta: { title: 'nav.dead_letter', group: '运维管理', icon: 'fail', requirePerm: 'task:read' } },
  { path: '/device-discovery', name: 'device-discovery', component: () => import('@/views/DeviceDiscoveryView.vue'), meta: { title: 'nav.deviceDiscovery', group: '运维管理', icon: 'discover', requirePerm: 'device:read' } },
  { path: '/alerts', name: 'alerts', component: () => import('@/views/AlertsView.vue'), meta: { title: 'nav.alerts', group: '运维管理', icon: 'alerts', requirePerm: 'alert:read' } },
  { path: '/os-optimize', name: 'os-optimize', component: () => import('@/views/OSOptimizeView.vue'), meta: { title: 'nav.osopt', group: '运维管理', icon: 'task', requirePerm: 'task:read' } },
  { path: '/system-ops', name: 'system-ops', component: () => import('@/views/SystemOpsView.vue'), meta: { title: 'nav.system_ops', group: '运维管理', icon: 'settings', requirePerm: 'system:write' } },
  // 基础设施运维台：P4/P5/P6 全部运维能力统一入口（消息队列/数据库/OLAP/时序/向量/图/LB/存储/Harbor/监控/Kernel/安全/虚拟化/Ansible）
  { path: '/infra-console', name: 'infra-console', component: () => import('@/views/InfraConsoleView.vue'), meta: { title: 'nav.infra_console', group: '运维管理', icon: 'deploy', requirePerm: 'device:read' } },
  // 原型/半成品页（2026-12-27 评估报告：API 调通即 `JSON.stringify` 塞 <pre> 的「接口调通即原型完成」形态）：
  // meta.prototype=true ⇒ 退出正式侧栏导航（buildNavGroups 跳过），仍可经直接 URL 访问；
  // 守卫见 src/nav/model.test.js 的 PROTOTYPE_ALLOW（新增/移除须登记，防当藏页后门）。
  { path: '/db-ops', name: 'db-ops', component: () => import('@/views/DBOpsView.vue'), meta: { title: 'nav.db_ops', group: '运维管理', icon: 'database', requirePerm: 'device:read', prototype: true } },
  { path: '/oracle-ops', name: 'oracle-ops', component: () => import('@/views/OracleOpsView.vue'), meta: { title: 'nav.oracle_ops', group: '运维管理', icon: 'database', requirePerm: 'device:read', prototype: true } },
  { path: '/bigdata-ops', name: 'bigdata-ops', component: () => import('@/views/BigDataOpsView.vue'), meta: { title: 'nav.bigdata_ops', group: '运维管理', icon: 'database', requirePerm: 'device:read', prototype: true } },
  { path: '/governance', name: 'governance', component: () => import('@/views/GovernanceView.vue'), meta: { title: 'nav.governance', group: '数据平台', icon: 'shield', requirePerm: 'task:read', prototype: true } },
  { path: '/etl', name: 'etl', component: () => import('@/views/ETLView.vue'), meta: { title: 'nav.etl', group: '数据平台', icon: 'workflow', requirePerm: 'task:read', prototype: true } },
  { path: '/lakehouse', name: 'lakehouse', component: () => import('@/views/LakehouseView.vue'), meta: { title: 'nav.lakehouse', group: '数据平台', icon: 'layers', requirePerm: 'task:read', prototype: true } },
  { path: '/tuning', name: 'tuning', component: () => import('@/views/TuningView.vue'), meta: { title: 'nav.tuning', group: '数据平台', icon: 'sliders', requirePerm: 'task:read', prototype: true } },
  { path: '/diststorage-ops', name: 'diststorage-ops', component: () => import('@/views/DistStorageOpsView.vue'), meta: { title: 'nav.diststorage_ops', group: '运维管理', icon: 'database', requirePerm: 'device:read', prototype: true } },
  { path: '/middleware', name: 'middleware', component: () => import('@/views/MiddlewareDeployView.vue'), meta: { title: 'nav.mwdep', group: '运维管理', icon: 'deploy', requirePerm: 'deploy:read' } },
  // K8s 管理（运维管理）：拆分为「集群管理 / 资源管理」两个子页面
  // /k8s 保留为入口，重定向到集群管理；子页面通过 meta.navKey 归并回同一个侧栏条目。
  { path: '/k8s', redirect: '/k8s/clusters' },
  { path: '/k8s/clusters', name: 'k8s-clusters', component: () => import('@/views/K8sClustersView.vue'), meta: { title: 'k8s.clusters', group: '运维管理', icon: 'k8s', requirePerm: 'device:read', navKey: 'k8s' } },
  { path: '/k8s/resources', name: 'k8s-resources', component: () => import('@/views/K8sResourcesView.vue'), meta: { title: 'k8s.resources', group: '运维管理', icon: 'k8s', requirePerm: 'device:read', navKey: 'k8s' } },
  { path: '/k8s/deploy', name: 'k8s-deploy', component: () => import('@/views/K8sClusterDeployView.vue'), meta: { title: 'k8s.deploy', group: '运维管理', icon: 'k8s', requirePerm: 'device:write', navKey: 'k8s' } },
  { path: '/k8s/lifecycle', name: 'k8s-lifecycle', component: () => import('@/views/K8sLifecycleView.vue'), meta: { title: 'k8s.lifecycle', group: '运维管理', icon: 'k8s', requirePerm: 'device:write', navKey: 'k8s' } },
  // 批量运维（运维管理）：多设备批量下发 + 状态查看
  { path: '/batch', name: 'batch', component: () => import('@/views/BatchView.vue'), meta: { title: 'nav.batch', group: '运维管理', icon: 'task', requirePerm: 'task:read', prefetch: true } },
  // 批量执行（运维管理）：批量下发执行页
  { path: '/batch-exec', name: 'batch-exec', component: () => import('@/views/BatchView.vue'), meta: { title: 'nav.batch_exec', group: '运维管理', icon: 'task', requirePerm: 'task:write', prefetch: true, hideInNav: true } },
  // 批量详情（运维管理）：单批次任务状态与明细
  { path: '/batch/:id', name: 'batch-detail', component: () => import('@/views/BatchView.vue'), meta: { title: 'batch_detail.title', group: '运维管理', icon: 'task', requirePerm: 'task:read', hideInNav: true } },

  // 资产配置
  { path: '/cmdb', name: 'cmdb', component: () => import('@/views/CMDBView.vue'), meta: { title: 'nav.cmdb', group: '资产配置', icon: 'cmdb', requirePerm: 'cmdb:read' } },

  // 交付中心
  { path: '/workflows', name: 'workflows', component: () => import('@/views/WorkflowsView.vue'), meta: { title: 'nav.workflows', group: '交付中心', icon: 'flow', requirePerm: 'workflow:read' } },
  { path: '/deploys', name: 'deploys', component: () => import('@/views/DeploysView.vue'), meta: { title: 'nav.deploys', group: '交付中心', icon: 'deploy', requirePerm: 'deploy:read' } },
  // 灰度发布（交付中心）：创建灰度 + 状态 + 推进 + 流量分割 + 指标
  { path: '/canary', name: 'canary', component: () => import('@/views/CanaryView.vue'), meta: { title: 'nav.canary', group: '交付中心', icon: 'flow', requirePerm: 'traffic:read', prefetch: true } },
  // 灰度详情（交付中心）：单灰度发布状态与流量分割
  { path: '/canary/:id', name: 'canary-detail', component: () => import('@/views/CanaryView.vue'), meta: { title: 'canary_detail.title', group: '交付中心', icon: 'flow', requirePerm: 'traffic:read', hideInNav: true } },

  // 可观测性
  { path: '/logs', name: 'logs', component: () => import('@/views/LogsView.vue'), meta: { title: 'nav.logs', group: '可观测性', icon: 'logs', requirePerm: 'log:read' } },
  // 告警规则管理（可观测性）：规则 / 引擎 / 静默 三 Tab
  { path: '/alert-rules', name: 'alert-rules', component: () => import('@/views/AlertRulesView.vue'), meta: { title: 'nav.alertRules', group: '可观测性', icon: 'alerts', requirePerm: 'alert:read' } },

  // 系统管理
  { path: '/users', name: 'users', component: () => import('@/views/UsersView.vue'), meta: { title: 'nav.users', group: '系统管理', icon: 'users', requirePerm: 'user:read' } },
  { path: '/roles', name: 'roles', component: () => import('@/views/RolesView.vue'), meta: { title: 'nav.roles', group: '系统管理', icon: 'roles', requirePerm: 'role:read' } },
  { path: '/permissions', name: 'permissions', component: () => import('@/views/PermissionsView.vue'), meta: { title: 'nav.permissions', group: '系统管理', icon: 'permissions', requirePerm: 'role:read' } },
  { path: '/secrets', name: 'secrets', component: () => import('@/views/secrets/SecretsView.vue'), meta: { title: 'nav.secrets', group: '系统管理', icon: 'key', requirePerm: 'role:read' } },
  { path: '/admin-console', name: 'admin-console', component: () => import('@/views/AdminConsoleView.vue'), meta: { title: 'nav.admin_console', group: '系统管理', icon: 'settings', requirePerm: 'diagnostics:dump' } },

  // ================= 插件市场 =================
  // 后端端点齐备（internal/controlplane/server_lifecycle.go：/api/v1/marketplace/plugins 与
  // /api/v1/marketplace/plugins/ 子树均已注册），src/api/plugin.js 走 baseURL 之后的相对路径，
  // 页面直接可用（无「修复端点后可用」的历史遗留前提）。
  { path: '/plugins', name: 'plugins', component: () => import('@/views/PluginView.vue'), meta: { title: 'nav.plugins', group: '平台', icon: 'cmdb', requirePerm: 'plugin:read' } },

  // ======================================================================
  // 七域管理页（schedules/automation/webhooks/scripts/tickets/slos/traffic，
  // 后端 handler 在 internal/controlplane/{server_schedules,automation,webhook,
  // script,ticket,slo,traffic}.go 注册，API 契约见 src/api/*.js 注释头）。
  // ======================================================================
  // 定时任务（自动化）
  { path: '/schedules', name: 'schedules', component: () => import('@/views/SchedulesView.vue'), meta: { title: 'nav.schedules', group: '自动化', icon: 'task', requirePerm: 'automation:read' } },

  // 自动化规则（自动化）
  { path: '/automation', name: 'automation', component: () => import('@/views/AutomationView.vue'), meta: { title: 'nav.automation', group: '自动化', icon: 'flow', requirePerm: 'automation:read' } },

  // Webhook 管理（自动化）
  { path: '/webhooks', name: 'webhooks', component: () => import('@/views/WebhooksView.vue'), meta: { title: 'nav.webhooks', group: '自动化', icon: 'alerts', requirePerm: 'webhook:read' } },

  // 自定义脚本（自动化）
  { path: '/scripts', name: 'scripts', component: () => import('@/views/ScriptsView.vue'), meta: { title: 'nav.scripts', group: '自动化', icon: 'settings', requirePerm: 'script:read' } },

  // 工单（系统管理）
  { path: '/tickets', name: 'tickets', component: () => import('@/views/TicketsView.vue'), meta: { title: 'nav.tickets', group: '系统管理', icon: 'users', requirePerm: 'ticket:read' } },

  // SLO 目标（可观测性）
  { path: '/slos', name: 'slos', component: () => import('@/views/SLOsView.vue'), meta: { title: 'nav.slos', group: '可观测性', icon: 'alerts', requirePerm: 'slo:read' } },

  // 流量策略（交付中心）
  { path: '/traffic', name: 'traffic', component: () => import('@/views/TrafficPoliciesView.vue'), meta: { title: 'nav.traffic', group: '交付中心', icon: 'flow', requirePerm: 'traffic:read' } },

  // ======================================================================
  // 六域接线现状（M13 聚合层补齐，2026-09；bot 域 2026-09-29 收敛）：
  //   gpu/runbooks/incidents/autoscaler/portal → controlplane service_proxy.go
  //     转发到 services/* 独立进程（后端地址 env 覆盖：*_SVC_URL）；
  //   bot → controlplane bot_bridge.go（Web 命令台；原 bot-svc 已删除，本处为
  //     唯一实现：/opsmesh status|devices|alerts|ack|metrics|help）。
  // 后端服务未启动时代理返回 503 service unreachable（页面报错但不 404）。
  // ======================================================================
  // GPU 资源管理
  { path: '/gpu', name: 'gpu', component: () => import('@/views/GPUView.vue'), meta: { title: 'nav.gpu', group: 'AI 算力', icon: 'device', requirePerm: 'gpu:read' } },

  // ChatOps
  { path: '/bot', name: 'bot', component: () => import('@/views/BotView.vue'), meta: { title: 'nav.bot', group: 'AI 算力', icon: 'flow', requirePerm: 'bot:read' } },

  // Runbook 自动化
  { path: '/runbooks', name: 'runbooks', component: () => import('@/views/RunbookView.vue'), meta: { title: 'nav.runbooks', group: '自动化', icon: 'task', requirePerm: 'runbook:read' } },

  // Incident 管理
  { path: '/incidents', name: 'incidents', component: () => import('@/views/IncidentView.vue'), meta: { title: 'nav.incidents', group: '自动化', icon: 'alerts', requirePerm: 'incident:read' } },

  // 自动扩缩容
  { path: '/autoscaler', name: 'autoscaler', component: () => import('@/views/AutoscalerView.vue'), meta: { title: 'nav.autoscaler', group: '自动化', icon: 'settings', requirePerm: 'autoscaler:read' } },

  // AIOps（AI 算力）：故障根因分析 + 智能修复生成 + 自然语言运维 + 自动执行
  // 后端 handler 在 internal/aiops/handler.go，mux 在 internal/controlplane/server_lifecycle.go 注册，
  // API 契约见 src/api/aiops.js 注释头。
  { path: '/aiops', name: 'aiops', component: () => import('@/views/AIOpsView.vue'), meta: { title: 'nav.aiops', group: 'AI 算力', icon: 'alerts', requirePerm: 'aiops:read' } },
  { path: '/ai-chat', name: 'ai-chat', component: () => import('@/views/AIChatView.vue'), meta: { title: 'nav.aiChat', group: 'AI 算力', icon: 'flow', requirePerm: 'ai:read' } },
  { path: '/agent', name: 'agent', component: () => import('@/views/AgentView.vue'), meta: { title: 'nav.agent', group: 'AI 算力', icon: 'flow', requirePerm: 'ai:read' } },
  { path: '/knowledge', name: 'knowledge', component: () => import('@/views/KnowledgeView.vue'), meta: { title: 'nav.knowledge', group: 'AI 算力', icon: 'flow', requirePerm: 'knowledge:read' } },
  // AI 提示词模板管理（2026-11-02 补「后端有、前端无界面」缺口：后端 5 条 CRUD 全在 api 层已接）
  { path: '/ai/prompts', name: 'ai-prompts', component: () => import('@/views/AIPromptsView.vue'), meta: { title: 'nav.aiPrompts', group: 'AI 算力', icon: 'flow', requirePerm: 'ai:read' } },
  { path: '/cost', name: 'cost', component: () => import('@/views/CostView.vue'), meta: { title: 'nav.cost', group: 'AI 算力', icon: 'flow', requirePerm: 'cost:read' } },
  // RAG 知识检索/入库（2026-11-02 补缺口：后端 /ai/rag/search|ingest 已有、api 层已接、无界面）
  { path: '/ai/rag', name: 'ai-rag', component: () => import('@/views/AIRagView.vue'), meta: { title: 'nav.aiRag', group: 'AI 算力', icon: 'flow', requirePerm: 'ai:read' } },
  // 云资源列表（2026-11-02 补缺口：后端 GET /api/v1/cloud-resources 已有，此前无界面）
  { path: '/cloud/resources', name: 'cloud-resources', component: () => import('@/views/CloudResourcesView.vue'), meta: { title: 'nav.cloudResources', group: 'AI 算力', icon: 'flow', requirePerm: 'cloud:read' } },

  // 可观测性：链路追踪（Jaeger / OTLP collector 查询）
  // 不设 requirePerm：observability:read 不在 RBAC 目录（admin 权限集由 PermSpecs 派生 ⇒ 挂它对含 admin
  // 的全部角色都进不去，是死路由）；且 /api/services、/api/traces 的后端 handler 无权限守卫
  // （controlplane/trace.go 为 graceful 空结果 stub）。前端门若保留就是虚构的门。
  { path: '/trace', name: 'trace', component: () => import('@/views/TraceView.vue'), meta: { title: 'nav.trace', group: '可观测性', icon: 'alerts' } },

  // 自助服务门户
  { path: '/portal', name: 'portal', component: () => import('@/views/PortalView.vue'), meta: { title: 'nav.portal', group: '平台', icon: 'users', requirePerm: 'portal:read' } },

  // ======================================================================
  // 七域管理页（pipeline/argocd/compliance/ha/backups/quotas/tenants，
  // 后端 handler 在 internal/controlplane/server_lifecycle.go 注册，
  // API 契约见 src/api/{pipeline,argocd,compliance,ha,backup,quota,tenant}.js 注释头）。
  // ======================================================================
  // CI/CD 流水线（交付中心）
  { path: '/pipeline', name: 'pipeline', component: () => import('@/views/PipelineView.vue'), meta: { title: 'nav.pipeline', group: '交付中心', icon: 'flow', requirePerm: 'pipeline:read' } },

  // ArgoCD 应用（交付中心）
  { path: '/argocd', name: 'argocd', component: () => import('@/views/ArgoCDView.vue'), meta: { title: 'nav.argocd', group: '交付中心', icon: 'deploy', requirePerm: 'argocd:read' } },

  // Flux 应用（交付中心，GitOps 原生第二大支柱）
  { path: '/flux', name: 'flux', component: () => import('@/views/FluxView.vue'), meta: { title: 'nav.flux', group: '交付中心', icon: 'flow', requirePerm: 'flux:read' } },

  // GitOps 整体仪表盘（交付中心：与 ArgoCD/Flux 同域，2026-10-27 从可观测性归位）
  // 复合只读页（argocd + flux 两个受守卫的源）。原挂的 observability:read 不存在 ⇒ 死路由。
  // 改正为 argocd:read，与兄弟页 /argocd 同门（flux-only 角色可走独立 /flux 页）。
  { path: '/gitops/dashboard', name: 'gitops-dashboard', component: () => import('@/views/GitOpsDashboardView.vue'), meta: { title: 'nav.gitops', group: '交付中心', icon: 'branch', requirePerm: 'argocd:read' } },

  // 合规管理（系统管理）
  { path: '/compliance', name: 'compliance', component: () => import('@/views/ComplianceView.vue'), meta: { title: 'nav.compliance', group: '系统管理', icon: 'permissions', requirePerm: 'compliance:read' } },

  // 高可用状态（系统管理）
  { path: '/ha', name: 'ha', component: () => import('@/views/HAView.vue'), meta: { title: 'nav.ha', group: '系统管理', icon: 'device', requirePerm: 'ha:read' } },

  // 灾备备份（系统管理）
  { path: '/backups', name: 'backups', component: () => import('@/views/BackupsView.vue'), meta: { title: 'nav.backups', group: '系统管理', icon: 'alerts', requirePerm: 'backup:read' } },

  // 租户配额（系统管理，quotas 无独立权限点，复用 tenant:read）
  { path: '/quotas', name: 'quotas', component: () => import('@/views/QuotasView.vue'), meta: { title: 'nav.quotas', group: '系统管理', icon: 'settings', requirePerm: 'tenant:read' } },

  // 租户管理（系统管理）
  { path: '/tenants', name: 'tenants', component: () => import('@/views/TenantsView.vue'), meta: { title: 'nav.tenants', group: '系统管理', icon: 'users', requirePerm: 'tenant:read' } },

  // ======================================================================
  // 平台运营五域管理页（billing/apikeys/gateway-routes/audit-events/
  // notify-channels，后端 handler 在 internal/controlplane/
  // {billing,apikey,gateway,audit_query,server_alerts_m2}.go 注册）。
  // ======================================================================
  // 计费管理（平台：订阅计划 / 订阅 / 账单 / 用量）
  { path: '/billing', name: 'billing', component: () => import('@/views/BillingView.vue'), meta: { title: 'nav.billing', group: '平台', icon: 'cmdb', requirePerm: 'billing:read' } },

  // API Key 管理（平台）
  { path: '/apikeys', name: 'apikeys', component: () => import('@/views/APIKeysView.vue'), meta: { title: 'nav.apikeys', group: '平台', icon: 'key', requirePerm: 'apikey:read' } },

  // API 网关路由（平台）
  { path: '/gateway-routes', name: 'gateway-routes', component: () => import('@/views/GatewayRoutesView.vue'), meta: { title: 'nav.gatewayRoutes', group: '平台', icon: 'flow', requirePerm: 'gateway:read' } },

  // 审计事件（系统管理：只读查询 + 导出）
  { path: '/audit-events', name: 'audit-events', component: () => import('@/views/AuditEventsView.vue'), meta: { title: 'nav.auditEvents', group: '系统管理', icon: 'alerts', requirePerm: 'audit:read' } },

  // 通知渠道（平台：渠道 + 模板；无独立权限点，复用告警权限）
  { path: '/notify-channels', name: 'notify-channels', component: () => import('@/views/NotifyChannelsView.vue'), meta: { title: 'nav.notifyChannels', group: '平台', icon: 'alerts', requirePerm: 'alert:read' } },

  // 云账号管理（资产配置：多云厂商账号属资产侧，2026-10-27 从平台归位）
  { path: '/cloud-accounts', name: 'cloud-accounts', component: () => import('@/views/CloudAccountsView.vue'), meta: { title: 'nav.cloudAccounts', group: '资产配置', icon: 'cloud', requirePerm: 'cloud:read' } },

  // ======================================================================
  // P1 五子域管理页（platform/federation/deploys-federation/config/
  // cmdb-advanced，后端 handler 在 internal/controlplane/{platform,federation,
  // deploys_federation,config_hotpush,cmdb_advanced,cmdb_attr_templates}.go
  // 注册，API 契约见 src/api/*.js 注释头）。
  // ======================================================================
  // 平台配置（系统管理）：配置 / 健康检查 / 指标汇总
  { path: '/platform', name: 'platform', component: () => import('@/views/PlatformConfigView.vue'), meta: { title: 'nav.platform', group: '系统管理', icon: 'settings', requirePerm: '' } },

  // 控制面联邦（系统管理）：Peer 管理 / 设备聚合 / 任务转发
  { path: '/federation', name: 'federation', component: () => import('@/views/FederationView.vue'), meta: { title: 'nav.federation', group: '系统管理', icon: 'flow', requirePerm: '' } },

  // 多集群联邦部署（交付中心）：联邦部署列表 + 创建 + 详情
  { path: '/deploys-federation', name: 'deploys-federation', component: () => import('@/views/FederationDeploysView.vue'), meta: { title: 'nav.federationDeploys', group: '交付中心', icon: 'deploy', requirePerm: 'deploy:read' } },

  // 配置热推送（运维管理）：热推送 / 灰度发布 / 版本历史
  { path: '/config', name: 'config', component: () => import('@/views/ConfigHotpushView.vue'), meta: { title: 'nav.config', group: '运维管理', icon: 'task', requirePerm: 'task:read' } },

  // CMDB 变更审批（运维管理）：变更列表 + 详情 + approve/reject
  { path: '/cmdb-changes', name: 'cmdb-changes', component: () => import('@/views/CMDBChangesView.vue'), meta: { title: 'nav.cmdbChanges', group: '运维管理', icon: 'cmdb', requirePerm: 'cmdb:read' } },

  // CMDB 属性模板（运维管理）：模板 CRUD
  { path: '/cmdb-attr-templates', name: 'cmdb-attr-templates', component: () => import('@/views/CMDBAttrTemplatesView.vue'), meta: { title: 'nav.cmdbAttrTemplates', group: '运维管理', icon: 'cmdb', requirePerm: 'cmdb:read' } },

  // CMDB 采集管理（运维管理）：触发采集 + CI 导入导出 + 待审批 CI
  { path: '/cmdb-collect', name: 'cmdb-collect', component: () => import('@/views/CMDBCollectView.vue'), meta: { title: 'nav.cmdbCollect', group: '运维管理', icon: 'cmdb', requirePerm: 'cmdb:read' } },

  // ======================================================================
  // P2 四子域管理页（approval/network/audits/provision，后端 handler 在
  // internal/controlplane/{approval,network,audit_query,provision}.go 注册，
  // API 契约见 src/api/{approval,network,audit,provision}.js 注释头）。
  // ======================================================================
  // 审批流定义（系统管理）：审批流 CRUD + 多级审批节点配置
  { path: '/approval-flows', name: 'approval-flows', component: () => import('@/views/ApprovalFlowsView.vue'), meta: { title: 'nav.approvalFlows', group: '系统管理', icon: 'flow', requirePerm: '' } },

  // 审批请求（系统管理）：审批请求列表 + 待我审批（approve/reject/cancel + history）
  { path: '/approval-requests', name: 'approval-requests', component: () => import('@/views/ApprovalRequestsView.vue'), meta: { title: 'nav.approvalRequests', group: '系统管理', icon: 'task', requirePerm: '' } },

  // 网络拓扑（运维管理）：拓扑图展示 + 刷新 + 缓存
  { path: '/network-topology', name: 'network-topology', component: () => import('@/views/NetworkTopologyView.vue'), meta: { title: 'nav.networkTopology', group: '运维管理', icon: 'device', requirePerm: '' } },

  // 网络诊断（运维管理）：诊断工具表单 + 结果展示 + 批量连通性检测
  { path: '/network-diagnose', name: 'network-diagnose', component: () => import('@/views/NetworkDiagnoseView.vue'), meta: { title: 'nav.networkDiagnose', group: '运维管理', icon: 'task', requirePerm: '' } },

  // 网络设备（运维管理）：设备 CRUD + 指标查看 + 配置下发 + 网络发现
  { path: '/network-devices', name: 'network-devices', component: () => import('@/views/NetworkDevicesView.vue'), meta: { title: 'nav.networkDevices', group: '运维管理', icon: 'cmdb', requirePerm: '' } },

  // 审计检索（系统管理）：筛选 action/user/时间范围 + 分页列表
  { path: '/audits', name: 'audits', component: () => import('@/views/AuditsView.vue'), meta: { title: 'nav.audits', group: '系统管理', icon: 'logs', requirePerm: '' } },

  // 自动纳管（运维管理）：触发表单 + 结果展示
  { path: '/auto-provision', name: 'auto-provision', component: () => import('@/views/AutoProvisionView.vue'), meta: { title: 'nav.autoProvision', group: '运维管理', icon: 'device', requirePerm: '' } },

  // ======================================================================
  // P3 Helm 应用商店三子域管理页（helm-repos/helm-catalog/helm-releases，
  // 后端 handler 在 internal/controlplane/helm.go 注册，
  // API 契约见 src/api/helm.js 注释头）。
  // ======================================================================
  // Helm 仓库管理（交付中心）：仓库列表 + 添加 + 删除 + 查看仓库 Chart
  { path: '/helm-repos', name: 'helm-repos', component: () => import('@/views/HelmReposView.vue'), meta: { title: 'nav.helmRepos', group: '交付中心', icon: 'cmdb', requirePerm: '' } },

  // Helm 应用目录（交付中心）：预置分类 + Chart 搜索 + Chart 详情
  { path: '/helm-catalog', name: 'helm-catalog', component: () => import('@/views/HelmCatalogView.vue'), meta: { title: 'nav.helmCatalog', group: '交付中心', icon: 'cmdb', requirePerm: '' } },

  // Helm Release 管理（交付中心）：列表 + 安装 + 升级 + 卸载 + 回滚 + 历史
  { path: '/helm-releases', name: 'helm-releases', component: () => import('@/views/HelmReleasesView.vue'), meta: { title: 'nav.helmReleases', group: '交付中心', icon: 'deploy', requirePerm: '' } },
  { path: '/:pathMatch(.*)*', name: 'NotFound', component: () => import('@/views/NotFoundView.vue') }
]

const router = createRouter({
  history: createWebHistory('/enterprise/'),
  routes,
  scrollBehavior(to, from, savedPosition) {
    if (savedPosition) return savedPosition
    return { top: 0 }
  }
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  await auth.ready
  if (!to.meta.public && !auth.isLoggedIn) {
    return { name: 'login' }
  }
  if (to.meta.public && auth.isLoggedIn && (to.name === 'login' || to.name === 'register')) {
    return { name: 'overview' }
  }
  if (to.meta.requirePerm && !auth.hasPerm(to.meta.requirePerm)) {
    // 权限不足静默重定向曾让用户困惑；跳转前 toast 提示（toast 自带同文案节流）
    toast.warn(t('error.noPermission'))
    return { name: 'overview' }
  }
  // 按需加载当前路由对应的功能域翻译（i18n 模块拆分后路由切换时异步加载）
  await loadRouteDomain(to.name)
  return true
})

function updateTitle(to) {
  const pageTitle = to.meta.title ? t(to.meta.title) : ''
  const appTitle = t('app.title')
  document.title = pageTitle ? `${pageTitle} · ${appTitle}` : appTitle
}
router.afterEach(updateTitle)
watch(currentLang, () => {
  const route = router.currentRoute.value
  if (route) updateTitle(route)
})

router.afterEach((to) => {
  if (to.meta.prefetch) return
  const currentIndex = routes.findIndex((r) => r.name === to.name)
  if (currentIndex === -1) return
  const nextRoute = routes[currentIndex + 1]
  if (nextRoute?.meta.prefetch && typeof nextRoute.component === 'function') {
    nextRoute.component()
  }
})

// routes 一并导出：侧栏导航（App.vue → src/nav/model.js）以本表为单一来源。
// 分组/图标/权限门槛/标签全部取自 meta：新增页面只改本表即自动进侧栏；
// 详情/子tab 页用 meta.hideInNav 显式排除（守卫见 src/nav/model.test.js）。
export { RouteSkeleton, routes }
export default router
