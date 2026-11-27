import test from 'node:test'
import assert from 'node:assert/strict'
import { mcpSnippets, parsePort } from './mcpConfig.ts'

test('中继的配置写安装后的绝对路径，Windows 路径的反斜杠在 JSON 里正确转义', () => {
  const relay = 'C:\\Users\\Kia Pini\\.sniffy\\bin\\sniffy-mcp.exe'
  const snippets = mcpSnippets({ relayPath: relay, wslPath: '/mnt/c/Users/Kia Pini/.sniffy/bin/sniffy-mcp.exe' })
  assert.deepEqual(
    snippets.map((s) => s.id),
    ['claudeCode', 'claudeDesktop', 'vscode', 'wsl'],
  )
  const byId = Object.fromEntries(snippets.map((s) => [s.id, s.text]))
  assert.equal(byId.claudeCode, `claude mcp add -s user sniffy -- "${relay}"`)
  assert.deepEqual(JSON.parse(byId.claudeDesktop), { mcpServers: { sniffy: { command: relay } } })
  assert.deepEqual(JSON.parse(byId.vscode), { servers: { sniffy: { type: 'stdio', command: relay } } })
  assert.equal(byId.wsl, 'claude mcp add -s user sniffy -- "/mnt/c/Users/Kia Pini/.sniffy/bin/sniffy-mcp.exe"')
})

test('没装中继时只给 HTTP 的配置，token 写成环境变量的展开', () => {
  const snippets = mcpSnippets({ httpUrl: 'http://127.0.0.1:8899/mcp' })
  assert.deepEqual(
    snippets.map((s) => s.id),
    ['http'],
  )
  assert.deepEqual(JSON.parse(snippets[0].text), {
    mcpServers: {
      sniffy: {
        type: 'http',
        url: 'http://127.0.0.1:8899/mcp',
        headers: { Authorization: 'Bearer ${SNIFFY_API_TOKEN}' },
      },
    },
  })
  assert.deepEqual(mcpSnippets({}), [])
})

test('端口只接受 1–65535 的整数', () => {
  assert.equal(parsePort('8899'), 8899)
  assert.equal(parsePort(' 1 '), 1)
  assert.equal(parsePort('65535'), 65535)
  for (const bad of ['', '0', '65536', '8899.5', '-1', 'abc', '1e3']) assert.equal(parsePort(bad), null)
})
