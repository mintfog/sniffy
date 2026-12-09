/**
 * 「复制为 cURL」的导出侧：bash 与 cmd 两种形态都要经构造器的 cURL 导入还原成原请求，
 * 且值里的 shell 元字符、环境变量与控制字符不会被 shell 解释。
 * 测试加载 clipboard.ts 时为 `@/` 与无后缀相对 import 提供解析钩子，并以空模块代替桌面运行时。
 */
import test from 'node:test'
import assert from 'node:assert/strict'
import * as nodeModule from 'node:module'
import type { TrafficRow } from './types.ts'

interface ResolveResult {
  url: string
  shortCircuit?: boolean
}
type Resolve = (
  spec: string,
  ctx: unknown,
  next: (s: string, c: unknown) => ResolveResult
) => ResolveResult

// registerHooks 在 @types/node 20 中尚未声明，这里补充运行时类型。
const { registerHooks } = nodeModule as unknown as {
  registerHooks(hooks: { resolve: Resolve }): void
}

const SRC = new URL('../../', import.meta.url)

registerHooks({
  resolve(spec, ctx, next) {
    if (spec === '@/i18n') {
      return {
        url: 'data:text/javascript,export default { t: (k) => k }',
        shortCircuit: true,
      }
    }
    if (spec === '@wailsio/runtime') {
      return {
        url: 'data:text/javascript,export const Clipboard = {}',
        shortCircuit: true,
      }
    }
    if (spec.startsWith('@/'))
      return next(new URL(`${spec.slice(2)}.ts`, SRC).href, ctx)
    return next(
      spec.startsWith('.') && !spec.endsWith('.ts') ? `${spec}.ts` : spec,
      ctx
    )
  },
})

const { buildCurl } = await import('./clipboard.ts')
const { parseCurl } = await import('../views/compose/curl.ts')
type CurlShell = Parameters<typeof buildCurl>[1]

interface Req {
  row: TrafficRow
  body?: string
}

function row(
  method: string,
  url: string,
  hs: [string, string][],
  body: string
): Req {
  return {
    row: { method, url, reqHeaders: Object.fromEntries(hs) } as TrafficRow,
    body: body || undefined,
  }
}

const curlOf = (r: Req, shell?: CurlShell) => buildCurl(r.row, shell, r.body)

function imported(curl: string) {
  const r = parseCurl(curl)
  assert.equal(r.ok, true, r.ok ? '' : `parse failed: ${r.error.code}\n${curl}`)
  const { draft } = r as Extract<typeof r, { ok: true }>
  const hs = draft.headers
    .filter(h => h.name !== '' || h.value !== '')
    .map(h => [h.name, h.value])
  return { method: draft.method, url: draft.url, headers: hs, body: draft.body }
}

function roundTrip(
  shell: CurlShell,
  method: string,
  url: string,
  hs: [string, string][],
  body: string
) {
  assert.deepEqual(imported(curlOf(row(method, url, hs, body), shell)), {
    method,
    url,
    headers: hs,
    body,
  })
}

const SHELLS: CurlShell[] = ['bash', 'cmd']

// 有体却没有 Content-Type 时，导入会像 curl 一样补上表单类型；带上它，往返才能逐字比较。
const TEXT: [string, string] = ['Content-Type', 'text/plain']

// 两种 shell 都在意的元字符、变量与命令替换写法，外加 cmd 的 MSVCRT 反斜杠规则：紧挨引号与结尾的反斜杠。
const HOSTILE = `it's "q" & calc | more > out < in ^ %PATH% %=C:% !x! $(id) \`id\` $HOME ; # \\"tail\\`

for (const shell of SHELLS) {
  test(`${shell}：基本 POST + JSON 往返`, () => {
    roundTrip(
      shell,
      'POST',
      'https://api.example.com/v1/items',
      [
        ['Content-Type', 'application/json'],
        ['Accept', 'application/json'],
      ],
      '{"a":1,"b":"x"}'
    )
  })

  test(`${shell}：URL、头值与体里的元字符原样往返`, () => {
    roundTrip(
      shell,
      'PUT',
      'https://api.example.com/s?q=it\'s&r=%41&x="y"',
      [TEXT, ['X-Test', 'a"b; c=d'], ['X-Hostile', HOSTILE]],
      HOSTILE
    )
  })

  test(`${shell}：体里的换行往返`, () => {
    roundTrip(shell, 'POST', 'https://x.test/', [TEXT], 'line1\nline2\n\nend')
  })

  test(`${shell}：非标准方法加引号后照样往返`, () => {
    roundTrip(shell, 'FOO&BAR', 'https://x.test/', [], '')
  })
}

test("bash：控制字符写成 $'…' 转义序列，输出里没有裸控制字符", () => {
  const body = "a\x1b[31mred\x07\tb\r\nc\x7f\x85\\'d"
  const curl = curlOf(row('POST', 'https://x.test/', [], body), 'bash')
  // 只允许续行用的换行出现在输出里。
  assert.doesNotMatch(curl.replace(/ \\\n {2}/g, ' '), /[\x00-\x1f\x7f-\x9f]/) // eslint-disable-line no-control-regex
  assert.equal(imported(curl).body, body)
})

test('cmd：除 ^ 转义外不留 cmd 元字符，变量名开头的 % 后都跟 ^', () => {
  const curl = curlOf(
    row(
      'POST',
      'https://x.test/?a=1&b=%TEMP%',
      [['X', HOSTILE]],
      `${HOSTILE}\nnext`
    ),
    'cmd'
  )
  assert.doesNotMatch(curl, /%[A-Za-z0-9_]/)
  const bare = curl
    .replace(/\^\n\n/g, '')
    .replace(/ \^\n {2}/g, ' ')
    .replace(/\^[\s\S]/g, '')
  assert.doesNotMatch(bare, /[&|<>"%^\n]/)
})

test('cmd：CR 写不进命令行，CRLF 只留下 LF', () => {
  const curl = curlOf(row('POST', 'https://x.test/', [], 'a\r\nb'), 'cmd')
  assert.equal(imported(curl).body, 'a\nb')
})

test('cmd：非可打印 ASCII 字符换成空格', () => {
  const curl = curlOf(
    row('POST', 'https://x.test/', [TEXT], '中文\t＂x'),
    'cmd'
  )
  assert.equal(imported(curl).body, '    x')
})

test('不导出伪头、Host、Content-Length 与 Accept-Encoding', () => {
  const hs: [string, string][] = [
    [':authority', 'x.test'],
    ['Host', 'x.test'],
    ['Content-Length', '3'],
    ['Accept-Encoding', 'gzip'],
    ['Accept', '*/*'],
    TEXT,
  ]
  const curl = curlOf(row('POST', 'https://x.test/', hs, 'abc'), 'bash')
  assert.deepEqual(imported(curl).headers, [['Accept', '*/*'], TEXT])
  assert.doesNotMatch(curl, /authority|Host:|Content-Length|compressed/i)
})

test('请求体没有保存时不带 Content-Length，curl 不会去等一个不存在的正文', () => {
  const hs: [string, string][] = [['Content-Length', '33554432'], ['Content-Type', 'video/mp4']]
  const kept = curlOf(row('POST', 'https://x.test/upload', hs, ''))
  assert.match(kept, /Content-Length: 33554432/)
  const req = row('POST', 'https://x.test/upload', hs, '')
  req.row.reqBodyNotKept = true
  const curl = curlOf(req)
  assert.doesNotMatch(curl, /Content-Length/i)
  assert.match(curl, /-X 'POST'/)
  assert.match(curl, /Content-Type: video\/mp4/)
})

for (const shell of SHELLS) {
  test(`${shell}：URL 里的 [] {} 转义成字面量，不触发 curl 通配，导入后还原`, () => {
    const curl = curlOf(
      row('GET', 'https://x.test/?a[]=1&b={x}', [], ''),
      shell
    )
    // cmd 下转义前还有一个 ^，cmd 去掉后 curl 收到的同样是 \[。
    assert.match(curl, /\^?\\\[\^?\\\]=1/)
    assert.match(curl, /\^?\\\{x\^?\\\}/)
    assert.equal(imported(curl).url, 'https://x.test/?a[]=1&b={x}')
  })

  test(`${shell}：GET 带体时保留 -X GET，POST 带体时省略 -X`, () => {
    assert.match(
      curlOf(row('GET', 'https://x.test/', [TEXT], 'a'), shell),
      /-X /
    )
    assert.doesNotMatch(
      curlOf(row('POST', 'https://x.test/', [TEXT], 'a'), shell),
      /-X /
    )
    assert.equal(
      imported(curlOf(row('GET', 'https://x.test/', [TEXT], 'a'), shell))
        .method,
      'GET'
    )
  })

  test(`${shell}：空值头以分号结尾，含 = 的 Cookie 走 -b`, () => {
    const curl = curlOf(
      row(
        'GET',
        'https://x.test/',
        [
          ['X-Empty', ''],
          ['Cookie', 'a=1; b=2'],
        ],
        ''
      ),
      shell
    )
    assert.match(curl, /-H \S*X-Empty;/)
    assert.match(curl, /-b /)
    assert.deepEqual(imported(curl).headers, [
      ['X-Empty', ''],
      ['Cookie', 'a=1; b=2'],
    ])
  })
}
