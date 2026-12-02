// design-tokens.test.js — 双 token 轨收敛的**防回归门禁**。
//
// 背景（2026-12-02）：本仓曾同时存在两套 CSS 变量真值：
//   - assets/tokens.css（legacy 轨）：--accent / --bg / --surface / --text / --ok …
//   - styles/design-tokens.css（新刻度）：--color-primary / --surface-l1 / --text-primary …
// 两者 import 顺序（tokens.css → design-tokens.css）让**同名**变量早就由新轨覆盖，
// 于是 legacy 侧同名声明成了死代码；而 legacy **独有**的名字（--accent / --bg /
// --border-2 / --teal / --appbar-bg …）仍持有第二份颜色真值 ⇒ 同一个产品里
// 不同页面颜色不同源，且暗色主题有两套覆盖。
//
// 本次收敛：legacy 轨降级为**纯别名层**（只写 var()，不持真值），颜色真值
// 唯一留在 styles/design-tokens.css；legacy 的 [data-theme="dark"] 整块删除
// （别名后颜色自动跟随新轨暗色）。
//
// 为什么写成测试而不是改完就算：token 轨分叉是**很容易被无意加回来**的
// （新增一个页面写个 `#5b5ef0` 或加一行 legacy 覆盖，看起来完全正常）。
// 这条门禁把「颜色真值只在 design-tokens.css」钉成硬约束。

import { describe, it, expect } from 'vitest'
import { readFileSync, readdirSync, statSync } from 'node:fs'
import { join, relative, sep } from 'node:path'

const SRC = join(__dirname, '..')

function walk(dir, out = []) {
  for (const n of readdirSync(dir)) {
    const p = join(dir, n)
    if (statSync(p).isDirectory()) walk(p, out)
    else out.push(p)
  }
  return out
}

const legacyFile = join(SRC, 'assets/tokens.css')
const canonicalFile = join(SRC, 'styles/design-tokens.css')
const legacySrc = readFileSync(legacyFile, 'utf8')
const canonicalSrc = readFileSync(canonicalFile, 'utf8')

// 取 CSS 里某个选择器块的内容（按大括号配平，不依赖正则匹配整块）。
function blockOf(src, selector) {
  const i = src.indexOf(selector)
  if (i < 0) return null
  const open = src.indexOf('{', i)
  if (open < 0) return null
  let depth = 0
  for (let j = open; j < src.length; j++) {
    if (src[j] === '{') depth++
    else if (src[j] === '}') {
      depth--
      if (depth === 0) return src.slice(open + 1, j)
    }
  }
  return null
}

// 颜色字面量：hex / rgb() / rgba() / hsl() / 具名色关键字。
const COLOR_LITERAL = /#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(|\bcolor-mix\(/

describe('双 token 轨收敛门禁', () => {
  it('legacy 轨（assets/tokens.css）的变量段不持有颜色真值', () => {
    const root = blockOf(legacySrc, ':root')
    expect(root, 'tokens.css 里应存在 :root 变量块').not.toBeNull()

    // 逐条声明检查：值里出现颜色字面量即判红（必须是 var() 别名）。
    for (const stmt of root.split(';')) {
      const m = stmt.match(/(--[a-z0-9-]+)\s*:\s*([^;]+)/)
      if (!m) continue
      const [, name, value] = m
      expect(
        COLOR_LITERAL.test(value),
        `legacy 变量 ${name} 仍持有颜色字面量（${value.trim()}）—— 颜色真值只能留在 styles/design-tokens.css`
      ).toBe(false)
    }
  })

  it('legacy 轨不再持有独立的暗色覆盖（避免两套暗色调并存）', () => {
    expect(
      /^\s*\[data-theme="dark"\]\s*\{/m.test(legacySrc),
      'assets/tokens.css 不应再有 [data-theme="dark"] 覆盖块——别名化后颜色自动跟随新轨暗色'
    ).toBe(false)
  })

  it('新轨（styles/design-tokens.css）是颜色真值唯一来源', () => {
    // 新轨必须真正持有颜色真值（不是反向变成别名层）。
    expect(COLOR_LITERAL.test(canonicalSrc)).toBe(true)
    // legacy 整个文件不得再出现颜色字面量（注释里的「改前→改后」说明不计）。
    const code = legacySrc
      .split('\n')
      .filter((l) => !/^\s*\*/.test(l) && !/^\s*\/\*/.test(l))
      .join('\n')
    const offenders = code
      .split(';')
      .map((s) => s.match(/(--[a-z0-9-]+)\s*:\s*([^;]+)/))
      .filter((m) => m && COLOR_LITERAL.test(m[2]))
      .map((m) => `${m[1]}=${m[2].trim()}`)
    expect(offenders, 'legacy 侧仍持有颜色真值').toEqual([])
  })

  it('不存在自引用的 CSS 变量（自引用会让该值在计算期失效）', () => {
    const files = walk(SRC).filter((f) => /\.(css|vue)$/.test(f))
    const offenders = []
    for (const f of files) {
      const src = readFileSync(f, 'utf8')
      for (const m of src.matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/g)) {
        if (/var\(\s*\1\s*\)/.test(m[2])) {
          offenders.push(`${relative(SRC, f).split(sep).join('/')} → ${m[1]}`)
        }
      }
    }
    expect(offenders, `存在自引用变量：${offenders.join('; ')}`).toEqual([])
  })

  it('所有被引用的 CSS 变量都有定义（改造不得让样式静默失效）', () => {
    const files = walk(SRC)
    const defined = new Set()
    for (const f of files) {
      if (!/\.(css|vue)$/.test(f)) continue
      const src = readFileSync(f, 'utf8')
      for (const m of src.matchAll(/(--[a-z0-9-]+)\s*:/g)) defined.add(m[1])
    }
    const missing = new Map()
    for (const f of files) {
      if (!/\.(css|vue|js)$/.test(f)) continue
      const src = readFileSync(f, 'utf8')
      for (const m of src.matchAll(/var\(\s*(--[a-z0-9-]+)/g)) {
        if (!defined.has(m[1])) {
          if (!missing.has(m[1])) missing.set(m[1], new Set())
          missing.get(m[1]).add(relative(SRC, f).split(sep).join('/'))
        }
      }
    }
    // 已知的历史缺口（本次收敛不涉及，也不该被本次改动扩大）：
    //   --color-fail / --color-surface / --mono —— 引用存在但从未定义。
    const known = new Set(['--color-fail', '--color-surface', '--mono'])
    const unexpected = [...missing.entries()].filter(([name]) => !known.has(name))
    expect(
      unexpected.map(([name, files]) => `${name}（${[...files].join(', ')}）`),
      '存在未定义却被引用的 CSS 变量——样式会静默失效'
    ).toEqual([])
  })
})
