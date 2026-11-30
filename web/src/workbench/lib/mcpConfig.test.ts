import test from 'node:test'
import assert from 'node:assert/strict'
import { agentPrompt, httpConfig, installLink, manualConfig, parsePort } from './mcpConfig.ts'

const relay = 'C:\\Users\\Kia Pini\\.sniffy\\bin\\sniffy-mcp.exe'

test('手动配置写安装后的绝对路径，Windows 路径的反斜杠在 JSON 里正确转义', () => {
  assert.deepEqual(manualConfig('claudeCode', relay), { kind: 'command', text: `claude mcp add -s user sniffy -- "${relay}"` })
  assert.deepEqual(manualConfig('claudeCode', relay, true), {
    kind: 'command',
    text: `claude mcp remove -s user sniffy\nclaude mcp add -s user sniffy -- "${relay}"`,
  })
  assert.deepEqual(manualConfig('codex', relay), { kind: 'command', text: `codex mcp add sniffy -- "${relay}"` })
  for (const id of ['cursor', 'claudeDesktop'] as const) {
    const c = manualConfig(id, relay)
    assert.equal(c.kind, 'json')
    assert.deepEqual(JSON.parse(c.text), { mcpServers: { sniffy: { command: relay } } })
  }
  assert.deepEqual(JSON.parse(manualConfig('vscode', relay).text), { servers: { sniffy: { type: 'stdio', command: relay } } })
})

test('安装链接只给 Cursor 与 VS Code，路径里的非 ASCII 字符照样还原', () => {
  const path = '/Users/小明/.sniffy/bin/sniffy-mcp'
  const cursor = new URL(installLink('cursor', path)!)
  assert.equal(cursor.protocol, 'cursor:')
  assert.equal(cursor.searchParams.get('name'), 'sniffy')
  const config = Uint8Array.from(atob(cursor.searchParams.get('config')!), (c) => c.charCodeAt(0))
  assert.deepEqual(JSON.parse(new TextDecoder().decode(config)), { command: path })

  const vscode = installLink('vscode', relay)!
  assert.ok(vscode.startsWith('vscode:mcp/install?'))
  assert.doesNotMatch(vscode, /[\\$<> ;|`]/, '链接里不能有被 Wails 当作 shell 元字符拒绝的字符')
  assert.deepEqual(JSON.parse(decodeURIComponent(vscode.slice('vscode:mcp/install?'.length))), {
    name: 'sniffy',
    type: 'stdio',
    command: relay,
  })
  for (const id of ['claudeCode', 'claudeDesktop', 'codex'] as const) assert.equal(installLink(id, relay), undefined)
})

test('HTTP 的配置把 token 写成环境变量的展开', () => {
  assert.deepEqual(JSON.parse(httpConfig('http://127.0.0.1:8899/mcp')), {
    mcpServers: {
      sniffy: {
        type: 'http',
        url: 'http://127.0.0.1:8899/mcp',
        headers: { Authorization: 'Bearer ${SNIFFY_API_TOKEN}' },
      },
    },
  })
})

test('端口只接受 1–65535 的整数', () => {
  assert.equal(parsePort('8899'), 8899)
  assert.equal(parsePort(' 1 '), 1)
  assert.equal(parsePort('65535'), 65535)
  for (const bad of ['', '0', '65536', '8899.5', '-1', 'abc', '1e3']) assert.equal(parsePort(bad), null)
})

test('给 AI 的提示词按客户端选命令或文件，没检测到配置文件时不写路径', () => {
  const t = (key: string, opts?: Record<string, unknown>) => (opts ? `${key} ${JSON.stringify(opts)}` : key)
  const codex = agentPrompt(t, 'codex', relay).split('\n\n')
  assert.equal(codex.length, 3)
  assert.ok(codex[1].startsWith('mcp.setup.prompt.commandReplace '))
  assert.deepEqual(JSON.parse(codex[1].slice('mcp.setup.prompt.commandReplace '.length)), {
    command: `codex mcp add sniffy -- "${relay}"`,
  })
  const claude = agentPrompt(t, 'claudeCode', relay).split('\n\n')
  assert.deepEqual(JSON.parse(claude[1].slice('mcp.setup.prompt.command '.length)), {
    command: `claude mcp add -s user sniffy -- "${relay}"`,
    remove: 'claude mcp remove -s user sniffy',
  })
  assert.ok(agentPrompt(t, 'vscode', relay, '~/.config/Code/User/mcp.json').includes('mcp.setup.prompt.file {"path":"~/.config/Code/User/mcp.json"'))
  assert.ok(agentPrompt(t, 'claudeDesktop', relay).includes('mcp.setup.prompt.fileUnknown {"client":"mcp.clients.claudeDesktop"'))
})
