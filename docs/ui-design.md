# OpsMesh UI 设计文档

> 适用范围：OpsMesh 控制台前端（个人版引导页 + 企业版 Vue 3 应用）
> 设计基调：收敛低调、靛蓝主色、信息密度优先、零第三方 UI 框架依赖
> 维护者：前端组 · 版本 v0.4.0+ · 最后更新 2026-12-16

---

## 第1章 设计总览

### 1.1 设计目标

OpsMesh 控制台面向运维工程师与平台管理员，需在单屏内呈现大量设备、任务、告警、配置项等结构化信息。UI 设计遵循以下原则：

- **信息密度优先**：默认字号 13.5px，表格行高紧凑，单屏可承载更多数据。
- **收敛低调**：低饱和度靛蓝主色，避免高对比强光配色；动画时长统一在 0.15s–0.35s，拒绝浮夸过渡。
- **零依赖**：组件库自研，图标、图表、关系图谱均纯 SVG 实现，不引入 Element Plus / Ant Design / ECharts 等重型框架。
- **双前端共存**：个人版（原生 JS 引导页）与企业版（Vue 3 + Vite + Pinia）共享设计 token，但仅企业版承载完整业务功能。
- **主题与语言可切换**：light/dark 双主题 + zh/en 双语，运行时切换并持久化。

### 1.2 双前端策略

OpsMesh 自 v0.4.0 起将完整 UI 套件收敛至企业版前端，个人版仅保留引导页。两者关系如下：

表：双前端对照表

| 维度 | 个人版 | 企业版 |
|---|---|---|
| 路径 | `internal/controlplane/web/` | `web/enterprise/` |
| 访问入口 | `/` | `/enterprise/` |
| 技术栈 | 原生 ES Module + 单页 HTML | Vue 3.5 + Vite 5 + Pinia 2 + Vue Router 4 |
| 样式范围 | `assets/app.css`（19 行最小样式） | `src/styles/design-tokens.css`（令牌真值）+ `src/assets/tokens.css`（legacy 别名层）+ 各组件 scoped 样式 |
| 功能职责 | 引导跳转至 `/enterprise/`，3 秒自动重定向 | 全部业务功能：设备/任务/告警/CMDB/作业编排/部署/日志/用户/角色/权限/密钥 |
| 主题机制 | `assets/theme.js` 仅保留 stub（满足契约测试） | `src/stores/theme.js` Pinia store + `data-theme` 属性切换 |
| 设计 token | 内联 CSS 变量（`--bg`/`--accent` 等 7 个） | 完整 token 体系（背景/表面/主色/四色搭配/状态色/圆角/阴影/间距/字号/字体） |
| 共享约定 | 与企业版共用靛蓝主色 `#4f46e5` 系、`system-ui` 字体栈、12px 圆角 | 同左 |

个人版 `index.html` 内嵌样式仅用于引导卡片，色值与企业版 token 保持同源（如 `--accent:#4f46e5` 对应企业版 `--indigo`），确保跳转前后视觉连续。

### 1.3 文件结构

```text
opsmesh/
├── internal/controlplane/web/          # 个人版（引导页）
│   ├── index.html                      # 引导卡片 + 3s 跳转
│   └── assets/
│       ├── app.css                     # 最小样式（19 行）
│       ├── main.js                     # ES module 跳转脚本
│       └── theme.js                    # 主题 stub
└── web/enterprise/                     # 企业版（Vue 3）
    ├── index.html                      # SPA 入口
    └── src/
        ├── App.vue                     # 顶栏 + 侧栏 + 内容 + 底栏布局
        ├── main.js                     # 应用入口（Pinia + Router + i18n + 主题初始化）
        ├── assets/tokens.css           # legacy 别名层（var() 引用，不持颜色真值）
        ├── styles/design-tokens.css    # 设计令牌真值（颜色/间距/圆角/阴影/字体）
        ├── components/                 # 自研组件（16 个顶层 .vue + ui/ 9 个基础组件）
        ├── composables/                # 组合式工具（useFormatTime）
        ├── i18n/                       # zh.json / en.json / index.js
        ├── router/                     # 路由表 + 守卫
        ├── stores/                     # Pinia stores（13 个领域 store）
        └── views/                      # 页面视图（93 个 View.vue）
```

> 2026-12-16：`components/ui/` 删除 9 个零引用组件（Breadcrumb / Form / Header / Layout / Notification / Popover / Sidebar / TabPanel / Tooltip，合计 3,944 行），保留 9 个在用的基础组件（Button / Drawer / FormItem / Input / Modal / Select / Table / TabItem / Tabs）。

---

## 第2章 设计系统

### 2.1 色彩体系

> **单源约定（2026-12-16 收敛）**：颜色真值唯一来源是 `src/styles/design-tokens.css`（`--color-*` / `--surface-*` / `--text-*` 等）；`src/assets/tokens.css` 只保留 legacy 短名别名（`--accent` / `--bg` / `--border-2` …，值一律是 `var()` 引用，不写颜色字面量），不再有独立 `[data-theme="dark"]` 覆盖块。下方表格列的是**解析后的生效值**（light / dark），由 `src/styles/design-tokens.test.js` 门禁守护。修改颜色请改 `design-tokens.css`，勿在 `tokens.css` 加回字面量。

#### 2.1.1 主色与功能色

主色采用靛蓝（Indigo），用于操作按钮、链接、激活态、品牌标识。搭配四色用于不同业务模块的视觉区分，避免单一色调疲劳。

表：主色与功能色定义（解析后的生效值，light / dark）

| Token | light | dark | 用途 |
|---|---|---|---|
| `--accent` | `#4f46e5` | `#4f46e5` | 主操作色（primary 按钮、激活态），= `--color-primary-600` |
| `--accent-2` | `#4338ca` | `#818cf8` | 主色悬停态，= `--color-primary-hover` |
| `--accent-soft` | `#eef2ff` | `#1e1b4b` | 主色浅底（激活行背景、徽章底），= `--color-primary-lighter` |
| `--indigo` | `#6366f1` | `#6366f1` | 靛蓝（作业编排模块），= `--color-primary-500` |
| `--teal` | `#0d9488` | `#0d9488` | 青色（中间件部署、成功强调），= `--color-teal-600` |
| `--amber` | `#d97706` | `#d97706` | 琥珀（告警 warning、OS 优化），= `--color-amber-600` |
| `--rose` | `#dc2626` | `#dc2626` | 玫红（失败、critical 告警），= `--color-red-600` |
| `--sky` | `#0284c7` | `#0ea5e9` | 天蓝（K8s 管理、信息提示），= `--color-info-hover` |
| `--green` | `#0d9488` | `#14b8a6` | 绿色（纳管成功、健康状态），= `--color-success` |

每个功能色均配对 `*-soft` 浅底版本，用于徽章背景、卡片图标底色等低饱和场景，保证文字与背景对比度 ≥ 4.5:1。

#### 2.1.2 背景与表面

采用三层表面体系，通过明度梯度建立层次感：

表：背景与表面 token（解析后的生效值，light / dark）

| Token | light | dark | 用途 |
|---|---|---|---|
| `--bg` | `#e4e9f2` | `#07080c` | 页面底色，= `--surface-canvas` |
| `--bg-soft` | `color-mix(in srgb, var(--color-primary) 10%, transparent)` | 同（跟随主色） | 悬停底色、表头底 |
| `--surface` | `#ffffff` | `#131620` | 卡片、侧栏、抽屉表面，= `--surface-l1` |
| `--surface-2` | `#f7f9fc` | `#1a1e2a` | 输入框、弹窗内表面对比层，= `--surface-l2` |
| `--surface-3` | `#eef1f7` | `#222734` | 表头、徽章底、tab 编号底，= `--surface-l3` |
| `--border` | `#d3dbe8` | `#2b3243` | 主边框，= `--border-primary` |
| `--border-2` | `#bcc7da` | `#39415a` | 输入框边框（稍深以聚焦），= `--border-secondary` |

dark 主题采用深蓝灰（非纯黑），保留靛蓝主色但降低亮度，状态色提高亮度保证可读性。

#### 2.1.3 文字色

表：文字色 token

| Token | light | dark | 用途 |
|---|---|---|---|
| `--text` | `#111827` | `#f8fafc` | 主文字（标题、正文），= `--text-primary` |
| `--text-2` | `#4b5563` | `#cbd5e1` | 次要文字（描述、表头），= `--text-secondary` |
| `--text-3` | `#6b7280` | `#94a3b8` | 辅助文字（hint、底栏），= `--text-tertiary` |

#### 2.1.4 状态色

状态色与功能色复用，但提供语义化别名与配套底色，用于 StatusBadge、ProgressRing、消息提示：

表：状态色 token（解析后的生效值）

| Token | light | dark | 语义 |
|---|---|---|---|
| `--ok` / `--ok-bg` | `#0d9488` / `color-mix(in srgb, var(--color-success) 15%, transparent)` | `#14b8a6` / 同（跟随 `--color-success`） | 成功 / 已纳管 / done |
| `--fail` / `--fail-bg` | `#dc2626` / `color-mix(in srgb, var(--color-error) 15%, transparent)` | `#ef4444` / 同 | 失败 / error / critical |
| `--warn` / `--warn-bg` | `#d97706` / `color-mix(in srgb, var(--color-warning) 15%, transparent)` | `#f59e0b` / 同 | 警告 / running / warning |
| `--info` / `--info-bg` | `#0ea5e9` / `color-mix(in srgb, var(--color-info) 15%, transparent)` | `#38bdf8` / 同 | 信息 / pending / created |

### 2.2 字体

#### 2.2.1 字体栈

```css
/* legacy 别名（tokens.css 专属刻度） */
--font: system-ui, -apple-system, "Segoe UI", Roboto, "Helvetica Neue", Arial, "PingFang SC", "Microsoft YaHei", sans-serif;
/* 等宽：来自 design-tokens.css 的 --font-family-mono（--font-mono 为其别名） */
--font-mono: 'JetBrains Mono', 'Fira Code', 'SF Mono', 'Monaco', 'Consolas', 'Liberation Mono', monospace;
```

优先使用系统原生字体，避免 webfont 加载开销；中文环境自动 fallback 到 PingFang SC（macOS）与 Microsoft YaHei（Windows）。等宽字体用于代码、ID、数值。

#### 2.2.2 字号阶梯

表：字号 token

| Token | 像素值 | 用途 |
|---|---|---|
| `--fs-xs` | 11.5px | tab 编号、徽章、图例 |
| `--fs-sm` | 12.5px | 次要文字、表头、hint |
| `--fs-base` | 13.5px | 正文、按钮、输入框（默认） |
| `--fs-md` | 14px | 卡片标题 h3、强调正文 |
| `--fs-lg` | 16px | 页面标题 h2、品牌名 |
| `--fs-xl` | 18px | 文档标题 h1 |

行高统一 1.6，标题 `letter-spacing: -.01em` 微收紧。数值类文字（计数、百分比）使用 `font-variant-numeric: tabular-nums` 保证等宽对齐。

### 2.3 间距

采用 4px 基准网格，6 阶间距 token：

表：间距 token

| Token | 值 | 典型用途 |
|---|---|---|
| `--space-1` | 4px | 图标与文字间隙、徽章内边距 |
| `--space-2` | 8px | 按钮组 gap、卡片内小间距 |
| `--space-3` | 12px | 卡片标题与正文、侧栏 tab 内边距 |
| `--space-4` | 16px | 卡片 padding、行间主间距 |
| `--space-5` | 20px | 内容区 padding、row gap |
| `--space-6` | 24px | 大区块分隔、抽屉 padding |

### 2.4 圆角

表：圆角 token（解析后的生效值）

| Token | 值 | 用途 |
|---|---|---|
| `--radius` | 6px（= `--radius-md`） | 卡片、弹窗、抽屉外层 |
| `--radius-sm` | 4px（= `--radius-sm`） | 按钮、输入框、表格、tab |
| `--radius-full` | 9999px | 徽章、chip（胶囊形） |

> 完整圆角刻度在 `styles/design-tokens.css`：`--radius-xs 2px` / `sm 4px` / `md 6px` / `lg 8px` / `xl 12px` / `2xl 16px` / `full 9999px`。`assets/tokens.css` 旧的 `--radius: 14px; --radius-sm: 9px` 自 import 顺序起就被新轨覆盖、从未生效，2026-12-16 已删除。

### 2.5 阴影

采用双层阴影（近距 + 远距）模拟柔和浮起感，dark 主题下减弱：

```css
/* light（design-tokens.css :root） */
--shadow: 0 1px 3px 0 rgb(0 0 0 / 0.1), 0 1px 2px -1px rgb(0 0 0 / 0.1);
/* dark（design-tokens.css [data-theme="dark"]） */
--shadow: 0 1px 3px 0 rgb(0 0 0 / 0.2), 0 1px 2px -1px rgb(0 0 0 / 0.2);
```

特殊场景阴影：

- 弹窗：`0 12px 40px rgba(31,37,64,0.22)`（更强浮起）
- 抽屉：`--drawer-shadow: 0 10px 25px -5px rgb(0 0 0 / 0.4)`（由 design-tokens.css 统一给出，light/dark 同值）
- 品牌图标：`0 4px 14px rgba(99,102,241,.4)`（主色光晕）
- primary 按钮：`--shadow-brand: 0 2px 8px rgba(91, 94, 240, 0.32)`（light）/ `0 2px 8px rgba(124, 129, 245, 0.35)`（dark）
- teal 按钮：`--shadow-brand-teal: 0 2px 8px rgba(13, 148, 136, 0.30)`（light）/ `0 2px 8px rgba(45, 212, 191, 0.30)`（dark）

### 2.6 动画

所有动画时长统一在 0.15s–0.35s 区间，缓动函数以 `ease` 为主，避免弹性/回弹等浮夸过渡：

表：动画时长规范

| 场景 | 时长 | 触发 |
|---|---|---|
| 按钮/输入框 hover、focus | 0.15s | 颜色、边框过渡 |
| 表格行 hover | 0.12s | 背景色过渡 |
| 路由切换淡入淡出 | 0.2s | opacity + translateY 4px |
| 弹窗进出 | 0.18s | opacity + translateY(-8px) scale(0.98) |
| 抽屉进出 | 0.22s | translateX(100%) |
| ProgressRing 进度变化 | 0.35s | stroke-dashoffset |

路由切换使用 Vue `<transition name="fade" mode="out-in">`，确保旧组件先离开再进入新组件，避免重叠。

---

## 第3章 组件库

企业版组件库位于 `web/enterprise/src/components/`，全部自研。当前分两层（2026-12-16 实测）：

- **基础组件** `components/ui/`（9 个，统一经 `components/ui/index.js` barrel 导出）：
  `Button`、`Input`、`Select`、`Modal`、`Drawer`、`Table`、`FormItem`、`Tabs`、`TabItem`。
  视图通过 `import { Button, Input, ... } from '@/components/ui'` 消费（当前消费者：`K8sResourcesView.vue`、`SystemOpsView.vue` 等）。
- **业务/展示组件** `components/`（16 个）：`CapabilityNotice`、`ConfirmModal`、`DataTable`、`DetailDrawer`、`Icon`、`K8sSubNav`、`MetricsCard`、`OptimizedImage`、`PageShell`、`Pagination`、`PasswordStrength`、`ProgressRing`、`PromptModal`、`RelationGraph`、`StatusBadge`、`ToastHost`。

> 2026-12-16：删除了 9 个零引用组件（`Breadcrumb` / `Form` / `Header` / `Layout` / `Notification` / `Popover` / `Sidebar` / `TabPanel` / `Tooltip`，合计 3,944 行）—— 全仓无任何 import、barrel 导出亦无消费者。下方 §3.1–§3.11 为业务/展示组件说明：

表：业务/展示组件清单

| 组件 | 文件 | 职责 | 关键 props |
|---|---|---|---|
| Icon | `Icon.vue` | 单色填充 SVG 图标 | `name`, `size` |
| DataTable | `DataTable.vue` | 数据表格（排序/空态/自定义 slot） | `columns`, `rows`, `sortKey`, `clickable` |
| ConfirmModal | `ConfirmModal.vue` | 确认/信息对话框 | `modelValue`, `title`, `message`, `info` |
| PromptModal | `PromptModal.vue` | 输入对话框 | `modelValue`, `title`, `defaultValue` |
| DetailDrawer | `DetailDrawer.vue` | 右侧滑出抽屉 | `open`, `title` |
| MetricsCard | `MetricsCard.vue` | 指标卡片（标题+图标+插槽） | `title`, `icon`, `accent` |
| Pagination | `Pagination.vue` | 简易分页（上/下页） | `page`, `pageSize`, `limit` |
| ProgressRing | `ProgressRing.vue` | 圆环进度条（SVG） | `value`, `size`, `warnAt`, `dangerAt` |
| StatusBadge | `StatusBadge.vue` | 状态徽章 | `status`, `text` |
| RelationGraph | `RelationGraph.vue` | CMDB 关系图谱（力导向/拓扑） | `graph`, `mode`, `width`, `height` |

### 3.1 按钮

按钮通过全局 `tokens.css` 中的 `button` 选择器定义，无独立组件，使用 class 组合：

表：按钮 variant

| class | 外观 | 用途 |
|---|---|---|
| 默认 | 灰底 `--surface-3` | 次要操作、取消 |
| `.primary` | 靛蓝底白字 + 光晕 | 主操作（确认、提交） |
| `.teal` | 青底白字 | 中间件部署等独立流程 |
| `.danger` | 玫红底白字 | 删除、强制下线 |
| `.outline` | 透明底 + 边框 | 弹窗取消、抽屉关闭 |
| `.xs` | 高 26px、字号 sm | 表格行内操作、工具栏 |

按钮交互态：hover 切换底色、active `translateY(1px)` 模拟按下、disabled `opacity:.55` + `not-allowed`。

代码示例：按钮基础用法（HTML）

```html
<button class="primary">提交</button>
<button class="outline">取消</button>
<button class="danger xs" :disabled="!selected">删除</button>
```

### 3.2 卡片（MetricsCard）

`MetricsCard` 为通用指标卡片，统一标题 + 可选图标 + 内容插槽 + 操作插槽：

代码示例：MetricsCard 用法（Vue）

```vue
<MetricsCard title="设备总数" icon="device" accent="--indigo">
  <div class="big-num">{{ total }}</div>
  <template #actions>
    <button class="xs outline" @click="refresh">刷新</button>
  </template>
</MetricsCard>
```

卡片样式：`--surface` 底 + `--border` 边框 + `--radius` 圆角 + `--shadow` 阴影，padding 16px 18px。图标置于 28×28 圆角方框内，可指定 `accent` CSS 变量名改变图标颜色。

通用 `.card` 工具类提供相同外观，用于不需要标题图标结构的场景。

### 3.3 表格（DataTable）

`DataTable` 支持自定义单元格 slot、格式化函数、行点击、受控/非受控排序：

代码示例：DataTable 用法（Vue）

```vue
<DataTable
  :columns="[
    { key: 'name', title: '名称', sortable: true },
    { key: 'status', title: '状态', slot: 'status' },
    { key: 'created', title: '创建时间', format: fmtTime }
  ]"
  :rows="devices"
  row-key="id"
  clickable
  @row-click="onSelect"
>
  <template #status="{ value }">
    <StatusBadge :status="value" />
  </template>
</DataTable>
```

特性：

- **排序**：点击表头 asc → desc → 取消三态循环；支持自定义 `col.sort(a,b)` 比较函数；null/undefined 统一排末尾；数字按数值比较，字符串按 `localeCompare`（支持中文）。
- **空状态**：`rows` 为空时渲染整行 `colspan` 占位，文案走 i18n `common.no_data` 或 `emptyText` prop。
- **行点击**：`clickable` 开启后行 hover 变 `--accent-soft` 底，点击 emit `row-click`。
- **受控排序**：传入 `sortKey` + `sortOrder` 时由外部控制，组件 emit `sort-change` 通知；否则使用内部状态。

样式：`border-collapse: separate` + `--radius-sm` 外圆角，表头 `--surface-3` 底 + 12px 字号 + `letter-spacing:.02em`，行 hover `--bg-soft`。

### 3.4 表单控件

输入框、选择框、文本域通过全局 `input, select, textarea` 选择器统一样式：

- 背景 `--surface-2`、边框 `--border-2`、padding 7px 10px、圆角 `--radius-sm`。
- focus 态：边框变 `--accent` + `0 0 0 3px var(--accent-soft)` 光环。
- label：`inline-flex` + gap 6px、字号 13px、色 `--text-2`。

复杂表单（登录、注册、用户编辑）在各自 View 内组合，未抽取独立 Form 组件，保持轻量。

### 3.5 对话框（ConfirmModal / PromptModal）

#### 3.5.1 ConfirmModal

替代原生 `confirm()` / `alert()`，通过 `<Teleport to="body">` 渲染到 body 末尾，避免被父级 `overflow` 裁切。

代码示例：ConfirmModal 用法（Vue）

```vue
<ConfirmModal
  v-model="showDelete"
  title="删除设备"
  message="确认删除 device-001？此操作不可撤销。"
  @confirm="doDelete"
/>
```

模式：

- **普通模式**：显示「取消 + 确认」两按钮，点击遮罩或 ESC 触发 cancel。
- **info 模式**（`info` prop）：仅显示「确定」按钮，点击遮罩不关闭（强制用户确认）。

#### 3.5.2 PromptModal

替代原生 `prompt()`，提供单行输入对话框。打开时自动聚焦输入框并全选默认值，回车确认，ESC 取消。

代码示例：PromptModal 用法（Vue）

```vue
<PromptModal
  v-model="showRename"
  title="重命名"
  :default-value="currentName"
  @confirm="onRename"
/>
```

两者共享遮罩与弹窗样式：遮罩 `rgba(31,37,64,0.42)` + flex 居中，弹窗 `--surface` 底 + `--radius` 圆角 + `0 12px 40px` 阴影，最大宽 420px。进出动画 0.18s opacity + translateY(-8px) scale(0.98)。

### 3.6 抽屉（DetailDrawer）

右侧滑出抽屉，用于详情面板（设备详情、CI 详情）。宽度 `min(460px, 92vw)`，高度 100vh，左侧 `--drawer-shadow` 阴影。

代码示例：DetailDrawer 用法（Vue）

```vue
<DetailDrawer :open="open" :title="device.name" @close="open = false">
  <h4>基本信息</h4>
  <table>...</table>
  <h4>指标</h4>
  <ProgressRing :value="cpuUsage" />
</DetailDrawer>
```

进出动画 0.22s `translateX(100%)`。内部 `:deep()` 样式作用于插槽内 table，保持抽屉内表格与 DataTable 视觉一致。

### 3.7 导航

导航在 `App.vue` 内实现，分顶栏与侧栏两部分（详见第4章）。侧栏采用分组 + 全局连续编号设计：

- 分组标题：11px、`uppercase`、`letter-spacing:.06em`、色 `--text-3`。
- tab 项：编号方框（20×20、`--radius-sm`）+ 图标 + 文字；激活态 `--accent-soft` 底 + `--accent` 文字 + 编号方框变主色实心。
- 编号即「功能入口序号」，用户点击即可执行对应操作，符合运维场景的「编号直达」习惯。

### 3.8 图标（Icon）

`Icon.vue` 为单色填充 SVG 图标组件，24×24 viewBox，`fill="currentColor"` 继承文字颜色便于主题切换。图标字典内置 30+ 图标，按功能模块、顶栏、业务实体、状态、操作、品牌分类。

设计原则：

- **风格统一**：全部 Boxicons Solid 风格（圆润、实心、辨识度高），拒绝线性/双色混搭。
- **独一无二**：每个功能模块图标不重复（home/ops/cmdb/deploy/flow/logs/alerts/users/roles/permissions 各异）。
- **简约小众**：避免花哨图标，优先几何感强的实心填充。
- **无障碍**：`aria-hidden="true"`，装饰性图标不朗读。

代码示例：Icon 用法（Vue）

```vue
<Icon name="device" :size="16" />
<Icon name="alerts" :size="18" />
```

未匹配 name 时回退到 `home` 图标，避免渲染空白。

### 3.9 图表

#### 3.9.1 ProgressRing

圆环进度条，纯 SVG 实现，通过 `stroke-dasharray` + `stroke-dashoffset` 控制进度，中心展示百分比文字。颜色按阈值自动切换：

- `value < warnAt`（默认 60）：`--ok` 绿色
- `warnAt ≤ value < dangerAt`（默认 85）：`--warn` 琥珀
- `value ≥ dangerAt`：`--fail` 玫红

可通过 `color` prop 覆盖阈值判定。进度变化 0.35s 过渡动画。

#### 3.9.2 RelationGraph

CMDB 关系图谱可视化组件，纯 SVG + 轻量力模拟，零第三方依赖：

- **力导向布局**（force）：斥力 + 弹簧力 + 中心引力，迭代收敛。
- **网络拓扑布局**（topology）：按 CI 类型分层，体现 cluster → machine → os → service → app 层次。
- **交互**：节点拖拽、点击选中、hover 高亮、滚轮缩放、空白拖拽平移。
- **视觉编码**：不同 CI 类型用不同颜色，不同关系类型用不同线型（实线/虚线）+ 箭头。
- **辅助**：工具栏（布局切换/缩放/重置）、图例（类型 + 关系）、节点详情浮层、空状态。

布局算法为确定性实现，便于单元测试断言节点位置。

### 3.10 状态徽章（StatusBadge）

`StatusBadge` 将后端多种状态字符串归一化到四类视觉：

表：StatusBadge 状态映射

| 输入 status | 输出 class | 视觉 |
|---|---|---|
| ok / success / done / managed / acknowledged | `ok` | 绿底绿字 |
| fail / failed / error / critical | `fail` | 玫红底玫红字 |
| warn / warning / running / rolledback | `warn` | 琥珀底琥珀字 |
| info / pending / created / draft / discovered / silenced | `info` | 靛蓝底靛蓝字 |

样式：胶囊形（`border-radius:999px`）、高 20px、字号 11.5px、font-weight 600。

### 3.11 分页（Pagination）

简易上/下页分页，显示当前页与已加载数量信息，按钮在无更多数据时 disabled。适用于按 limit 分批加载的列表（设备、告警、日志）。

代码示例：Pagination 用法（Vue）

```vue
<Pagination :page="page" :page-size="list.length" :limit="200"
  @prev="page--" @next="loadMore" />
```

---

## 第4章 页面布局

### 4.1 整体结构

企业版已登录态采用「顶栏 + 侧栏 + 内容 + 底栏」四区布局，未登录态仅渲染路由（登录/注册页全屏自管布局）。

```text
┌─────────────────────────────────────────────┐
│  appbar（sticky, 玻璃质感）                  │  ← 顶栏
├──────────┬──────────────────────────────────┤
│          │                                  │
│ sidebar  │  content (max-width 1200px)      │  ← 主区
│ (210px)  │                                  │
│          │                                  │
├──────────┴──────────────────────────────────┤
│  footbar                                     │  ← 底栏
└─────────────────────────────────────────────┘
```

布局容器 `.app` 使用 `flex-direction:column; min-height:100vh`，主区 `.layout` 使用 `flex:1` 撑满剩余高度。

### 4.2 顶栏（appbar）

顶栏 `position:sticky; top:0; z-index:30`，背景 `--appbar-bg`（带 0.86 透明度的 `--surface`）+ `backdrop-filter:blur(10px)` 玻璃质感，底部 1px `--border` 分隔线。

左右分区：

- **左侧 brand**：38×38 圆角 logo（靛蓝→天蓝渐变 + 主色光晕）+ 标题 h1（16px）+ 副标题（12px、`--text-3`）。
- **右侧 appbar-right**：
  - 资源统计 chip 组：设备/纳管/告警三个胶囊 chip，数值加粗 + tabular-nums。
  - 主题切换按钮（icon-btn，根据当前主题显示对应图标）。
  - 语言切换按钮（icon-btn + 中/EN 文字标签）。
  - 用户信息胶囊（`--accent-soft` 底 + 头像 + 用户名）。
  - 退出按钮（icon-btn danger，hover 变玫红）。

icon-btn 统一样式：高 34px、`--surface-3` 底、`--border` 边框、`--radius-sm` 圆角。

### 4.3 侧边栏（sidebar）

侧栏 `flex:0 0 210px`，背景 `--surface`，右侧 1px `--border` 分隔线，padding 14px 10px，`overflow:auto`。

#### 4.3.1 分组导航

导航按业务域分 6 组，每组带 `labelKey` 走 i18n：

表：侧栏分组与功能入口

| 分组 | labelKey | 入口 |
|---|---|---|
| 概览 | `nav.overview` | 总览 |
| 运维管理 | `nav.ops` | 设备纳管 / 任务下发 / 监控告警 / OS 优化 / 中间件部署 / K8s 管理 |
| 资产配置 | `nav.assets` | 配置项 CMDB |
| 交付中心 | `nav.delivery` | 作业编排 / 部署中心 |
| 可观测性 | `nav.observability` | 日志检索 |
| 系统管理 | `nav.system` | 用户中心 / 角色管理 / 权限管理 / 密钥管理 |

每个入口按当前用户权限过滤（`authStore.hasPerm(it.required)`），过滤后赋予全局连续编号 1、2、3…。编号方框在激活态变主色实心白字，强化「当前所在位置」。

#### 4.3.2 API 信息区

侧栏底部虚线分隔后展示 API base / Web base 信息，12px、`--text-3`、行高 1.8，便于运维快速定位后端地址。

### 4.4 内容区（content）

内容区 `flex:1; max-width:1200px; margin:0 auto; padding:22px`，居中约束最大宽度避免超宽屏拉伸。路由切换通过 `<transition name="fade" mode="out-in">` 包裹 `<router-view>`，0.2s 淡入淡出 + 4px 垂直位移。

### 4.5 底栏（footbar）

底栏 `flex` 两端对齐，背景 `--surface`，顶部 1px `--border`，padding 10px 24px，字号 12px、色 `--text-3`。左侧显示 `app.footer`（技术栈信息），右侧显示 `app.copyright`（版权）。

### 4.6 响应式断点

表：响应式断点

| 断点 | 行为 |
|---|---|
| `max-width: 768px` | 侧栏变全宽固定定位 + `translateX(-100%)` 隐藏（需配合汉堡按钮展开，当前版本简化处理）；内容区 padding 降至 14px；顶栏 padding 降至 8px 12px；顶栏 chip 组隐藏（`display:none`）；`.col` 最小宽变 100% 单列堆叠 |
| 默认（>768px） | 侧栏 210px 固定，内容区 max-width 1200px 居中，`.col` 最小宽 380px 双列 |

个人版引导页为单卡片居中布局，`max-width:44rem`，无响应式断点需求。

---

## 第5章 交互规范

### 5.1 加载状态

#### 5.1.1 按钮加载

按钮在异步操作期间 disabled + 文案切换为「…中」（走 i18n，如 `login.loading` → 「登录中…」），避免用户重复点击。

#### 5.1.2 数据轮询

App.vue 在已登录态启动两类数据刷新：

- **轮询兜底**：设备列表 5s、告警列表 10s 间隔轮询。
- **SSE 实时推送**：连接 `/api/v1/events/stream`，事件到达即刷新对应 store（`device_online`/`device_offline`/`alert_new`/`task_status` 等），SSE 正常时暂停轮询，断线时恢复轮询兜底。
- **可见性控制**：`document.hidden` 时暂停所有轮询与 SSE，可见时恢复，避免后台标签页空耗。

#### 5.1.3 路由懒加载

所有 View 组件通过 `() => import('@/views/XxxView.vue')` 懒加载，首次访问时显示路由切换淡入动画，避免白屏。

### 5.2 空状态

空状态统一由 `DataTable` 的 `emptyText` 或 i18n `common.no_data` 处理，渲染整行 `colspan` 占位 + `--text-3` 居中文字。`RelationGraph` 在无节点时显示 `cmdb.graph_empty` 文案。

### 5.3 错误状态

#### 5.3.1 表单错误

表单错误以 `.msg.err`（`--fail` 色）显示在表单下方，`white-space:pre-wrap` 支持多行。错误文案走 i18n（如 `login.invalid_credentials`）。

#### 5.3.2 API 错误

API 调用失败时在页面顶部或卡片内显示错误消息，使用 `.msg.err` 样式。401 未授权由路由守卫统一处理，重定向到登录页。

### 5.4 确认操作

所有破坏性操作（删除设备、删除用户、强制下线）必须通过 `ConfirmModal` 二次确认：

- 普通确认：显示「取消 + 确认」两按钮，文案明确说明后果（如「此操作不可撤销」）。
- 信息提示：`info` 模式仅「确定」按钮，用于不可逆操作后的结果告知。

禁止使用原生 `confirm()` / `alert()` / `prompt()`，统一走组件保证视觉一致与无障碍。
补充（2026-11-03 SystemOpsView 批次）：补充二（2026-11-03 K8s 命名空间批次）：**表单提交一律用原生 `<form>` + `Button native-type="submit"`**——ui 库的 `Form` 组件渲染的是 `div`，挂 `@submit` 收不到事件（SystemOpsView 三处创建弹窗因此从未真正提交过，被 spec 里的 stub 掩盖）。**组件缺陷同样会藏在「默认关闭的容器」里**：FormItem 的 labelWidth 分支曾让任何真实渲染必抛，因表单项全在未展开的 Drawer 内而无人在生产见到——测试 stub 掉的组件，缺陷就不会出现，新交互入口要第一个做真渲染验证。
**表格声明了 `cell-actions` 列就必须渲染对应 slot**——SystemOpsView 四张表曾声明列却未渲染，删除处理函数一度不可达，现由 `SystemOpsView.spec.js` 6 例锁定四类删除与服务三动作的下发参数。服务动作（start/stop/restart）与删除同规格：逐个经确认弹窗后再下发（后端动作白名单另有 reload/enable/disable/status，其中 status 只读、其余口径未定，UI 不暴露）。

### 5.5 反馈提示

操作成功后通过 `.msg.ok`（`--ok` 色）显示成功消息，或通过 `ConfirmModal` info 模式弹窗告知。消息区 `margin-top:10px`、`white-space:pre-wrap` 支持多行换行。

---

## 第6章 主题切换

### 6.1 机制

主题通过 `data-theme` 属性 + CSS 变量实现：

1. `tokens.css` 在 `:root` 定义 light 主题 token，在 `[data-theme="dark"]` 选择器下覆盖 dark 主题 token。
2. `useThemeStore`（Pinia）管理当前主题，`toggle()` 切换并调用 `apply(theme)` 设置 `document.documentElement.setAttribute('data-theme', theme)`。
3. 主题选择持久化到 `localStorage` key `opsmesh-theme`，初始化时读取，默认 light。
4. `main.js` 在 `app.mount('#app')` 前调用 `useThemeStore().init()`，避免首屏闪烁（FOUC）。

### 6.2 切换按钮

顶栏右侧 icon-btn，根据当前主题显示对应图标（dark 态显示 `theme-light` 图标提示切换到浅色，反之亦然），`title` 属性走 i18n（`topbar.theme_light` / `topbar.theme_dark`）提供无障碍 tooltip。

### 6.3 dark 主题设计要点

- **非纯黑**：背景采用深蓝灰 `#0f1424`，与 `--surface` 层次分明，避免 OLED 烧屏与视觉疲劳。
- **主色降亮**：`--accent` 从 `#5b5ef0` 调到 `#7c81f5`，保证暗背景上对比度。
- **状态色提亮**：`--ok` 从 `#059669` 调到 `#34d399`，`--fail` 从 `#e11d48` 调到 `#fb7185`，保证暗背景可读性。
- **阴影减弱**：dark 主题阴影透明度提高（`rgba(0,0,0,.3/.4)`），避免暗背景上阴影过重。
- **玻璃质感**：`--appbar-bg` 改为 `rgba(26,33,56,.86)`，保持 blur 效果。

---

## 第7章 国际化

### 7.1 实现方案

i18n 采用自研轻量模块（`src/i18n/index.js`），不依赖 vue-i18n，避免额外依赖与 bundle 体积：

- **语言资源**：`zh.json`（782 行）+ `en.json`，按业务域分组（`app`/`nav`/`topbar`/`login`/`register`/`overview`/`users`/`common`/`cmdb` 等）。
- **响应式当前语言**：`currentLang = ref(localStorage.getItem('opsmesh-lang') || 'zh')`。
- **翻译函数**：`t(key, params?)` 按点分路径取嵌套值，支持 `{name}` 插值。
- **回退机制**：当前语言缺少某键时回退到 `FALLBACK_LANG='zh'`，仍找不到返回 key 本身（便于排查缺失翻译）。
- **持久化**：`setLang(lang)` 写入 `localStorage` + 设置 `document.documentElement.setAttribute('data-lang', lang)`。
- **全局注入**：`main.js` 将 `t` 挂到 `app.config.globalProperties.$t`，模板内直接用 `$t('key')`。

### 7.2 切换按钮

顶栏右侧 icon-btn + 文字标签（中文态显示「中」，英文态显示「EN」），点击切换 `zh ↔ en`。

### 7.3 时间格式化

`useFormatTime` composable 根据当前语言选择 locale（zh → `zh-CN`，en → `en-US`），通过 `Intl.DateTimeFormat` 格式化为 `YYYY/MM/DD HH:mm` 24 小时制，空值返回占位符。

### 7.4 路由标题

`router.afterEach` 钩子根据 `to.meta.title` 设置 `document.title`，格式 `${title} · OpsMesh 企业版`。`meta.title` 当前为中文硬编码，未走 i18n（因 document.title 在路由守卫中同步设置，i18n 切换时不自动更新，待后续优化）。

---

## 第8章 无障碍

### 8.1 ARIA

- **图标**：`Icon.vue` 根 `<svg>` 设置 `aria-hidden="true"`，装饰性图标不朗读，避免屏幕阅读器冗余。
- **弹窗**：`ConfirmModal` / `PromptModal` 通过 `<Teleport to="body">` 渲染到 body 末尾，避免被父级 `aria-hidden` 继承遮蔽。
- **状态徽章**：`StatusBadge` 文字本身即语义，无需额外 `aria-label`。

### 8.2 键盘导航

#### 8.2.1 弹窗 ESC 关闭

`ConfirmModal`（非 info 模式）与 `PromptModal` 监听 `window.keydown`，ESC 触发 cancel 关闭。监听在 `modelValue` 变为 true 时添加、false 时移除，避免泄漏。

#### 8.2.2 输入框回车确认

`PromptModal` 输入框 `@keyup.enter="onConfirm"`，回车即确认提交，符合表单习惯。

#### 8.2.3 焦点管理

`PromptModal` 打开时通过 `nextTick` + `inputRef.focus()` + `inputRef.select()` 自动聚焦并全选默认值，用户可直接输入覆盖或编辑。

#### 8.2.4 按钮 disabled 语义

按钮 disabled 态 `opacity:.55` + `cursor:not-allowed`，键盘 Tab 跳过 disabled 按钮（浏览器原生行为）。

### 8.3 对比度

色彩体系按 WCAG AA 标准设计：

- 主文字 `--text` on `--bg`：light `#1f2540` on `#e8ecf7` 对比度 ≈ 13:1，dark `#e6ebf5` on `#0f1424` 对比度 ≈ 14:1，均远超 AA 4.5:1。
- 次要文字 `--text-2` on `--surface`：light ≈ 7:1，dark ≈ 8:1。
- 状态徽章文字 on 状态底：`--ok` on `--ok-bg` 等，light 主题对比度 ≥ 4.5:1，dark 主题通过提亮状态色保证。
- 链接 `--accent` on `--bg`：light ≈ 5:1，dark ≈ 6:1。

### 8.4 焦点可见性

输入框 focus 态通过 `border-color:var(--accent)` + `box-shadow:0 0 0 3px var(--accent-soft)` 光环明确标识焦点位置，键盘用户可清晰感知。按钮依赖浏览器原生 `:focus` outline（未全局移除）。

---

## 第9章 双前端共享设计 token

### 9.1 共享约定

个人版与企业版虽技术栈不同，但共享以下设计约定，保证跳转前后视觉连续：

表：共享设计 token

| 维度 | 个人版（app.css 内联） | 企业版（tokens.css） | 一致性 |
|---|---|---|---|
| 主色 | `--accent:#4f46e5` | `--indigo:#6366f1` / `--accent:#5b5ef0` | 同靛蓝系，企业版略调亮以适配多层表面 |
| 字体栈 | `system-ui,-apple-system,"Segoe UI",Roboto,...` | 同左 + `"PingFang SC","Microsoft YaHei"` | 同源，企业版补充中文字体 |
| 圆角 | `12px`（卡片）/ `8px`（按钮） | `--radius:14px` / `--radius-sm:9px` | 同区间，企业版略大以适配高密度 |
| 阴影 | `0 6px 24px rgba(15,23,42,.06)` | `0 1px 2px ... 0 6px 20px ...` | 同低透明度柔和浮起 |
| 文字色 | `--text:#1f2329` / `--text2:#6b7280` | `--text:#1f2540` / `--text-2:#525a78` | 同深灰系 |
| 背景 | `--bg:#f5f7fb` | `--bg:#e8ecf7` | 同浅灰蓝 |

### 9.2 个人版引导页

个人版 `index.html` 为单卡片居中布局，仅承担「跳转引导」职责：

- 卡片：`max-width:44rem`、`border-radius:12px`、`padding:2.5rem 3rem`、`box-shadow:0 6px 24px rgba(15,23,42,.06)`。
- 内容：OpsMesh badge + h1 标题 + 说明文字 + 跳转按钮 + 活跃告警提示 + 部署指引链接 + 控制面运行状态。
- 跳转：`<meta http-equiv="refresh" content="3; url=/enterprise/">` 3 秒自动跳转 + `main.js` ES module 兜底 `window.location.replace('/enterprise/')`。

### 9.3 演进方向

个人版原完整 UI 套件（约 1.3 万行原生 ES module）已于 v0.4.0 移除，仅保留引导页所需最小样式（19 行 CSS + 12 行 JS + 6 行 theme stub）。后续所有业务功能迭代集中到企业版 Vue 3 应用，个人版仅作为「根路径引导」存在。

---

## 第10章 设计交付物

### 10.1 设计 token 文件

- `web/enterprise/src/styles/design-tokens.css`：设计令牌真值（`--color-*` / `--surface-*` / `--text-*` / 圆角 / 阴影 / 间距 / 字体，含 light + dark），为颜色真值的唯一来源。
- `web/enterprise/src/assets/tokens.css`：legacy 别名层（`--accent` / `--bg` / `--border-2` … 一律 `var()` 引用，不持颜色字面量；无独立 dark 覆盖块）。
- `web/enterprise/src/styles/design-tokens.test.js`：门禁测试（legacy 不持颜色真值 / 无独立 dark 覆盖 / 无自引用变量 / 被引用变量都有定义）。
- `internal/controlplane/web/assets/app.css`：个人版最小样式（19 行），与 token 同源但内联简化。

### 10.2 组件库清单

组件位于 `web/enterprise/src/components/`：顶层 16 个业务/展示组件 + `ui/` 9 个基础组件（见第 3 章清单）。所有组件：

- 使用 Vue 3 `<script setup>` 语法。
- 样式 `<style scoped>` 隔离，通过 `:deep()` 穿透插槽内容。
- 通过 `defineProps` + `defineEmits` 声明接口，无运行时 props 校验开销（生产模式剔除）。
- 配套 `.test.js` 使用 Vitest + @vue/test-utils，覆盖核心交互与边界条件（如 `Drawer.a11y.test.js`、`InteractionGeometry.test.js`）。

### 10.3 i18n 资源

- `web/enterprise/src/i18n/zh.json`（782 行）：中文基准语言，覆盖最全。
- `web/enterprise/src/i18n/en.json`：英文翻译，缺失键回退到 zh。
- `web/enterprise/src/i18n/index.js`：自研 i18n 模块（61 行），无 vue-i18n 依赖。

### 10.4 主题 store

- `web/enterprise/src/stores/theme.js`：Pinia store，管理 light/dark 切换 + localStorage 持久化 + DOM 属性同步。

### 10.5 验证结果

| 项 | 状态 | 说明 |
|---|---|---|
| 设计 token 完整性 | ✅ | light + dark 双主题；颜色真值单源在 `styles/design-tokens.css`，`tokens.css` 仅别名层（`design-tokens.test.js` 门禁） |
| 组件库覆盖度 | ✅ | 16 个业务/展示组件 + 9 个 `ui/` 基础组件，覆盖按钮/卡片/表格/表单/对话框/抽屉/页签/图标/图表/徽章/分页/关系图谱 |
| 主题切换 | ✅ | light/dark 运行时切换 + localStorage 持久化 + 首屏防闪烁 |
| i18n | ✅ | zh/en 双语 + 回退机制 + 持久化 + 全局 $t 注入 |
| 无障碍 | ✅ | ARIA hidden + ESC 关闭 + 焦点管理 + 对比度 AA |
| 响应式 | ⚠️ | 仅 768px 单断点，移动端侧栏展开未完整实现（当前版本简化处理） |
| 双前端 token 共享 | ✅ | 个人版与企业版主色/字体/圆角/阴影同源，跳转视觉连续 |

### 10.6 需要确认

1. **移动端侧栏展开**：当前 768px 断点下侧栏 `translateX(-100%)` 隐藏，但未实现汉堡按钮展开交互。是否需要补充移动端抽屉式侧栏？
2. **路由标题 i18n**：`router.meta.title` 当前为中文硬编码，i18n 切换语言时 `document.title` 不自动更新。是否需要改为 i18n key？
3. **暗色主题首屏**：`main.js` 在 mount 前调用 `themeStore.init()` 读取 localStorage 应用主题，但 CSS 首次加载时仍为 light 默认值。若用户偏好 dark，首帧仍会闪一下 light。是否需要在 `index.html` 内联一段同步脚本提前应用 `data-theme`？
4. **`aria-label` 补充**：icon-btn（主题/语言/退出）仅有 `title` tooltip，未设置 `aria-label`。屏幕阅读器在 icon-only 按钮上可能朗读不友好，是否需要补充 `aria-label`？

---

> 本文档基于 `web/enterprise/src/` 与 `internal/controlplane/web/` 源码编写，所有 token 值、组件 props、样式参数均来自实际代码。如需调整设计系统，请先修改 `styles/design-tokens.css`（颜色真值唯一来源）并同步更新本文档；`assets/tokens.css` 只允许写 `var()` 别名。
---

## 页面骨架统一规则（2026-10-27 布局专项，强制）

> 背景：实测 82 个视图曾出现 7 种页面标题写法 + 一堆一次性类名（`t-title`/`ntitle`/`cap-title`…），
> 根容器/工具条/错误横幅各页自造。以下为统一规则，由门禁 `page-conventions.spec.js` 守护。

1. **每个视图必须由 `<PageShell>` 组件包裹**（`@/components/PageShell.vue`，样式在 `styles/pages.css`）：
   ```vue
   <PageShell :title="$t('x.title')" :desc="$t('x.subtitle')" testid="x" :error="store.error">
     <div class="btnbar">…操作按钮…</div>
     <DataTable … />
   </PageShell>
   ```
   - 标题/描述/操作区（`#actions` 插槽）/错误横幅的唯一实现；**不许页面自造标题类名**。
   - `testid` 生成 `data-testid` 前缀：外层=`{testid}`、标题=`{testid}-title`、错误=`{testid}-error`。
2. **表格数据用 `DataTable` 组件**；原生 `<table>` 仅限非数据网格场景（矩阵/时间轴/对账视图），
   且须在视图头部注释写明理由。
3. **工具条**：按钮栏 `.btnbar`、筛选表单栏 `.flowbar`；**模态**用 `.modal-*` 全局类、
   抽屉用 `DetailDrawer`；行内操作组 `.row-actions`。
4. **页面分组**（侧栏组）：概览 / 运维管理 / 资产配置 / 交付中心 / 可观测性 / 自动化 / AI 算力 / 平台 / 系统管理——
   新页面必须归入既有组，不新开组（分组顺序以 `src/nav/model.js` 的 `GROUP_ORDER` 为准）；
   跨组归属存疑时写进 PR 说明由评审定，不默默塞。
5. 存量迁移按门禁豁免清单（`page-conventions.spec.js` 的 `EXEMPT`）棘轮递减；**新增页面一律直接合规**。
   迁移终态（2026-10-27）：78 页四波迁完，豁免账 82 → 3，余下仅全屏认证页（app 壳之外）为永久豁免。

### 侧栏导航统一规则（2026-10-27，强制）

> 背景：侧栏曾由 `App.vue` 手写 25 项，与路由 `meta.group` 两套分组互相漂移——4 个页面分组矛盾
> （runbooks/incidents/autoscaler/portal）、**38 条已实现路由全站零入口**（批量执行/Helm/备份/审批/
> AIOps 等只能手打 URL）、9 条路由漏配按需翻译致整页裸键。现以路由表为单一来源，由守卫
> `src/nav/model.test.js` 守护。

6. **侧栏入口 = 路由表**（`src/nav/model.js` 从 `src/router/index.js` 生成）：
   分组/入口标签（`meta.title`）/图标（`meta.icon`）/权限门槛（`meta.requirePerm`）全部取自 route meta；
   **新增页面只改路由表即自动进侧栏**。同 `meta.navKey` 的家族页合并为一个入口（如 k8s 四页）。
7. **隐藏页面必须显式**：详情页/子 tab 页用 `meta.hideInNav: true`，且只允许出现在守卫测试的
   白名单里（目前 4 条：device-detail / batch-exec / batch-detail / canary-detail）——防「藏页面」后门。
8. **翻译映射必须同步**：新路由必须登记 `src/i18n/index.js` 的 `ROUTE_DOMAIN_MAP`（漏登记 = 页面裸键），
   守卫 ⑦ 强制；侧栏标签键须 zh/en 双语可解析（守卫 ④）。
10. **新页面 i18n 用独立域文件，不复用他线在改的域**（2026-11-02）：路由切换按
    ROUTE_DOMAIN_MAP 懒加载 locales/<lang>/<domain>.json，新页面若要复用 ops.json 这类
    被其他 agent 认领/频繁编辑的域文件就会撞车。正确做法：建独立域文件 + 在 DOMAINS 与
    ROUTE_DOMAIN_MAP 登记，新文件自动被 naked-keys 守卫覆盖双语一致性。
    另：**筛选栏一律用 .flowbar**（pages.css canonical）；`.filter-bar` 是历史分歧名、
    pages.css 未收，用了就没样式。

9. **`requirePerm` 必须存在于后端 RBAC 目录**（2026-11-02 新增，守卫 ⑧ `router-perms.test.js` 强制）：
   router meta 的 `requirePerm` 是前端发明的门，可满足性完全取决于 `internal/store/model/perm.go` 的
   `PermSpecs`——admin 的权限集由该目录派生，**目录里没有的权限点 ⇒ 该路由对含 admin 在内的全部角色
   都是死路由**（前端不报错，只表现为点了没反应/静默重定向）。真实案例：`observability:read`
   （/trace 与 /gitops/dashboard 长期死路由，2026-11-02 修）、`cloud:read`（2026-10-22）、`flux:read`
   （2026-11-02）。该守卫与后端 `sql_rbac_catalog_test.go` 的 handlerRequiredPerms 守护互为补面。
   同时**门词汇要与后端同域 handler 一致**：前端挂 A:read 而后端按 B:read 把关时，内置角色可能因权限
   并集不露馅，但自定义角色/按域下放会变成「页面进得去、API 全 403」——2026-11-02 按此修正 `/ai-chat`、
   `/agent`（→ `ai:read`）、`/knowledge`（→ `knowledge:read`）、`/cost`（→ `cost:read`）。

**共享原语收编（2026-10-28，已完成）**：此前共享原语寄生在 `styles/k8s.css`（K8s 命名当全站事实标准，
靠 main.js 的 import 顺序压过 `assets/tokens.css` 的同名规则取胜），同时 78 个视图各自复制一份
`<style scoped>` 副本——实测 **178 处 scoped 声明**，同名类最多 **8 种 `.card` / 16 种 `.btnbar` /
10 种 `.field`** 写法。这正是「东一榔头西一棒子」的技术根源。

已收编至 `styles/pages.css`（唯一权威）的原语：`.card`（含 `.card h3` / `.card__title`）、
`.field`（含 `.field label`）、`.btnbar`、`.flowbar`（含 `.flowbar .field*`）、`.row`、
`.row-actions`、`.muted`、`.msg`（含 `.msg.ok/.err`）、`.hint`、`.poll-err`、
`.status-row/.status-label/.status-value`、`.node-row`；`assets/tokens.css` 的同名定义与响应式规则
一并移除（不再靠 import 顺序决胜）。

**变体走显式修饰类，不靠各页自写**（原 67 处 scoped 携带 canonical 没有的属性，一刀删会造成渲染回退）：
`.card--raised`（抬升卡片）/ `.card--flat`（紧凑容器）/ `.btnbar--bottom`（内容之后的动作行）/
`.btnbar--end`（右对齐）/ `.btnbar--grid-row`（栅格整行）/ `.field--fixed`（等宽筛选字段）/
`.flowbar--inline`（横向字段筛选栏）/ `.status-row--divided`（分隔列表行）。
因原 scoped 规则作用于该文件全部实例，删除时同步在模板给全部实例挂上对应修饰类，渲染等价。

**守卫**：`src/styles/__tests__/shared-primitives.spec.js`——按归一化选择器串**精确匹配**（不按类名前缀猜，
`.card h4`/`.field-hint`/`.card-grid` 等页面专属派生类不会误伤），用括号配对解析（**不能按 `;` 切分**，
那会把上条规则的 `}` 带进下一条选择器，导致每个 style 块只抓到第一条规则——这个漏报陷阱开发中真实踩到过），
`@media` 内嵌套规则同样检查；豁免清单只减不增。

**对话框收编（2026-10-30，已完成，第 6 批）**：`.modal-*` 家族已从 `styles/k8s.css` 收编至
`styles/pages.css`，k8s.css 的清单一度只剩 k8s 专属类。收编时发现仓里并存**两套**对话框家族：
A「遮罩+面板」`.modal-mask > .modal > .modal-head/.modal-body`（8 个视图在用）与
B「浮层+盒子」`.modal-overlay > .modal-box`（ConfirmModal/PromptModal 在用，二者此前互为近乎逐字重复，
仅 `.modal-message` 下间距 18 vs 12）。两族均在 pages.css 单一来源，BEM 命名的
`.modal__*`/`.modal--*`（components/ui/Modal.vue）是第三种实现、不参与遮蔽，未纳入本批。

分歧用**正交**修饰类固化，不要用捆绑式变体（否则「只要 padding」的页面被迫连带改 z-index——
这是本次收编中实际踩到的设计错误，已改为 `.modal-mask--inset` 与 `--top` 分离）：
`.modal-mask--inset`（16px 内距）/ `--top`（z-index 9999）/ `.modal--fluid`（撑满+520px 上限+内距交给页头）/
`--wide`（上限 760）/ `--narrow`（上限 420）/ `.modal-head--bordered`（带下边框页头）/
`.modal-message--tight`（消息下间距 12px）。删除时同步在模板给全部实例挂 modifier，渲染等价。

守卫 OWNED 集已扩展到 44 个 `.modal-*` 选择器，`shared-primitives.spec.js` 118 条仍全绿。

**仍遗留**：① 家族 B 的最终统一目标 = 迁到 `components/ui/Modal.vue` 组件（届时 B 族删除），
需视觉回归验证；② MiddlewareDeployView 的 `.modal-deploy`（700px 专属宽度）与
PromptModal 的 `.modal-input` 为页面/组件专属，刻意保留在 scoped。

**派生类零泄漏去重（2026-10-30，已完成，第 7 批）**：`.modal-*` 收完后，实测全站还有
**72 个选择器在 ≥3 个文件里重复声明**。本批收编判据是**双重客观校验**，不是按类名猜：
① 该选择器在 ≥3 个文件里的 scoped 正文**逐字节相同**（归一化 md5 同组）；
② 全局化后不会有任何「模板用了该类、但没有同选择器 scoped 副本」的文件突然获得样式
（逐文件测泄漏，为 0 才收）。按此筛出 **18 个选择器 / 29 个文件 / 82 处声明**搬入 pages.css
（认证页骨架、统计卡四色、状态丸三态、`.badge.info`/`.tag.st-failed`/`.tool-btn`/`.tab:hover`/
`.chart-bar:hover`/`.bg-blob`/`.submit-btn .spin`），守卫 OWNED 集同步扩充。

**为什么必须做第②项校验**：`.status-pill`、`.entity-form`、`.chk`、`.tag`、`.tab`、`.kv` 族、
`.checkbox-group`、`.data-table tr:hover` 这些类名很通用，**有其他文件在模板里用了却没有
scoped 副本**（即当前没有样式）。若只按「正文相同」就全局化，那些页面会突然获得样式——
那不是去重，是悄悄改观感。故本批**刻意排除**上述 54 个选择器，留待单独判断（要么补副本、
要么产品上确认「未覆盖用法本就该有这个样式」）。

**仍遗留**：`.row-2`（11 文件，2 种正文）、`.tag`（11 文件，3 种）、`.field input`（10 文件，6 种）、
`.entity-form`（8 文件同文但 4 个未覆盖用法）、`.status-pill` 基类（11 文件同文但 3 个未覆盖）、
`.code-block`（8 文件 8 种）、`.metrics-row`、`.checkbox-item` 等——均有分歧或会波及未覆盖用法。


**剩余族范式定稿（2026-11-01，第 9 批）**：第 7/8 批排除的选择器在本批**逐族裁定**并落实现。
判据三档：①零泄漏直接收；②未覆盖用法=修正（这些页面当前渲染的是无形状文字/无布局的元素，
补上样式是修 bug 级而非改观感）；③有泄漏或与组件纠缠 = 排除并写明迁移路径。

**本批实现（12 项，canonical 已入 pages.css「剩余族范式定稿」节）**：
- 直接收（零泄漏）：`.kv`/`.kv .k`/`.kv .v`（5 文件同文）、`.checkbox-group`（3）、
  `.stat-v`（22px，AlertsView 25→22、CanaryView 20→22）、`.stat-l`（11.5px，AlertsView 12→11.5）、
  `.err-msg`（RegisterView 两种变体收敛；其 `.err-msg, .ok-msg` 多选择器拆分，`.ok-msg` 保留原样）、
  `.data-table` + `.data-table tr:hover`（3 文件同文；DataTable 组件的 separate 边框是自有设计、
  scoped 特异性胜全局，组件在守卫 EXEMPT 有据）、`.metrics-row`（canonical=auto-fit minmax(200px,1fr)；
  固定列数是合法版式 → 修饰类 `.metrics-row--two`/`--four`，AIOpsView/CostView/KnowledgeView/TraceView
  模板挂修饰类、渲染与原 scoped 等价——TraceView mb 14→18 除外）。
- 未覆盖=修正：`.status-pill` 基类（11 文件同文；6 个未覆盖文件此前渲染无形状文字——
  CMDBCollect 的 ok/off 丸只有颜色没有 padding/圆角，看着是坏的）、`.entity-form`（8 同文；
  4 个未覆盖文件获得表单纵排）、`.tag` 胶囊范式（9 同文；9 个未覆盖文件获得样式——
  InfraConsole 的 `HTTP: 200` 状态签等此前是裸文字）、`.metric-value`（28px canonical；
  AIOpsView/TraceView 未覆盖获得样式，CostView/KnowledgeView 24→28）。
- 搬址零变化：`.code-block`/`.logs-block` 自 k8s.css 逐字迁入 pages.css（k8s.css 本就全局提供，
  未覆盖文件今天就在用它）。k8s.css 至此只剩 k8s 专属两类（`.k8s-subnav*`/`.res-tab*`）。
- 删除不加全局：`.card h4` 四个 scoped 副本删除后回落 tokens.css 元素级 h4——
  范式「卡内标题层级走元素默认」，不新增全局规则。
- 有意设计的保留：SystemOpsView 的无底 token 式标签改名 `.tag--plain`、TraceView 的紧凑描边式
  改名 `.tag--outline`（模板同步改名，原样式以新类名保留在各自 scoped）——设计差异显式化，
  不再以遮蔽全局的方式存在。

**守卫 EXEMPT 首次启用（2 条，棘轮语义不变、条目只减不增）**：
`views/K8sLifecycleView.vue` 的 `.code-block`（qoder 认领中，不代改，待其收敛后删条）；
`components/DataTable.vue` 的 `.data-table`（组件自有 separate 边框设计，scoped 胜全局）。

**裁定暂不实现（写明迁移路径，不做无基线盲收敛）**：
- `.field input`（6 种）/`.field textarea`（4 种）：**新代码一律用 `ui/Input` 组件**（32/40/48px 三档），
  遗留裸 input 的页内样式待逐域迁移组件时消亡——6 种变体盲收敛是无视觉基线的大改；
- `.tabs`/`.tabbar`/`.tab`/`.tab.active`：页签用 `ui/Tabs` 组件；裸页签泄漏 9 处且与组件纠缠
  （`.tab` 同时被组件模板与 9 个视图以不同形态使用），InfraConsoleView 的胶囊式页签是有意设计——
  待逐页迁组件时消亡；
- `.filter-bar`（3 种）：`.flowbar` 已是筛选栏 canonical，`.filter-bar` 是旧名遗留，待逐页迁移；
- `.stat` 基类（泄漏 4 处、未覆盖文件内层结构未知）、`.stat-card`/`.stat-label`（3 文件 3 种）、
  `.brand` 族、`.chart-area`/`.mock-chart`/`.chart-bar`、`.section-title` 已收部分之外——页簇特定，待域审查。

**教训（写入 spec 注释）**：脚本化删规则不能用 `str.find(选择器)`——`.kv` 会先命中 `.kv-grid`、
`.tag` 会先命中 `.tag-label`（前缀碰撞导致静默跳过，本轮 7 处残留全源于此）；必须用
「选择器后紧跟 `{`」的正则（`(?<![.\w-])sel\s*\{`）。多选择器规则含 owned 选择器时只能拆分
（如 RegisterView 的 `.err-msg, .ok-msg` 只删 `.err-msg` 部分保留 `.ok-msg`），不能整条删。
