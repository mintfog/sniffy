import { Clipboard } from '@wailsio/runtime'
import { headerEntries } from './format'
import type { TrafficRow } from './types'

/**
 * 写剪贴板。Clipboard API 要求仍在用户手势之内，先按需取正文再复制时可能已经失效，
 * 依次退回桌面端的原生剪贴板与 execCommand。
 */
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    /* 退回原生剪贴板 */
  }
  try {
    await Clipboard.SetText(text)
    return true
  } catch {
    try {
      const ta = document.createElement('textarea')
      ta.value = text
      ta.style.position = 'fixed'
      ta.style.opacity = '0'
      document.body.appendChild(ta)
      ta.select()
      const ok = document.execCommand('copy')
      ta.remove()
      return ok
    } catch {
      return false
    }
  }
}

/** headers 对象 → "Key: Value" 多行文本；字节旁路值按 Latin-1 渲染 */
export function headersToText(headers?: Record<string, string>, rawB64?: Record<string, string>): string {
  return headerEntries(headers, rawB64)
    .map(([k, v]) => `${k}: ${v}`)
    .join('\n')
}

/** cURL 命令的目标 shell：bash 用单引号 / $'…' + 反斜杠续行；cmd 用 ^" + 脱字符续行。 */
export type CurlShell = 'bash' | 'cmd'

/*
 * 以下 cURL 生成逻辑移植自 Chrome DevTools 的 NetworkLogView.generateCurlCommand，转义规则保持原样：
 * https://github.com/ChromeDevTools/devtools-frontend/blob/a8ae8fd9c15e3a13d28264365918fc6622496d30/front_end/panels/network/NetworkLogView.ts
 * Copyright 2021 The Chromium Authors. Use of this source code is governed by a BSD-style license
 * that can be found at https://github.com/ChromeDevTools/devtools-frontend/blob/main/LICENSE.
 */

function escapeStringWin(str: string): string {
  /* Always escape the " characters so that we can use caret escaping.

     Because cmd.exe parser and MS Crt arguments parsers use some of the
     same escape characters, they can interact with each other in
     horrible ways, the order of operations is critical.

     Replace \ with \\ first because it is an escape character for certain
     conditions in both parsers.

     Replace all " with "" so that a quote in the value cannot end the
     quoted argument in either shell. After caret escaping it becomes
     ^"^". cmd.exe strips the carets, and inside a quoted argument the
     MS Crt parser reads "" as a literal " and stays in quoted mode.
     PowerShell treats neither ^ nor \ as an escape: it sees the string
     close and immediately reopen around a bare ^, so the value stays a
     single argument and its text stays quoted. With \" PowerShell would
     end the string at the quote and run whatever follows a ; or |.

     Then escape all characters we are not sure about with ^ to ensure it
     gets to MS Crt parser safely.

     The % character is special because MS Crt parser will try and look for
     ENV variables and fill them in its place. We cannot escape them with %
     and cannot escape them with ^ (because it's cmd.exe's escape not MS Crt
     parser); So we can get cmd.exe parser to escape the character after it,
     if it is followed by a valid beginning character of an ENV variable.
     This ensures we do not try and double escape another ^ if it was placed
     by the previous replace.

     Lastly we replace new lines with ^ and TWO new lines because the first
     new line is there to enact the escape command the second is the character
     to escape (in this case new line).

     All other whitespace characters are replaced with a single space, as there
     is no way to enter their literal values in a command line, and they do break
     the command allowing for injection.
    */
  const encapsChars = '^"'
  return (
    encapsChars +
    str
      .replace(/\\/g, '\\\\')
      .replace(/"/g, '""')
      .replace(/[^a-zA-Z0-9\s_\-:=+~'/.',?;*]/g, '^$&')
      .replace(/%(?=[a-zA-Z0-9_])/g, '%^')
      .replace(/[^ -~\r\n]/g, ' ')
      .replace(/\r?\n|\r/g, '^\n\n') +
    encapsChars
  )
}

function escapeStringPosix(str: string): string {
  function escapeCharacter(x: string): string {
    const code = x.charCodeAt(0)
    let hexString = code.toString(16)
    // Zero pad to four digits to comply with ANSI-C Quoting:
    // http://www.gnu.org/software/bash/manual/html_node/ANSI_002dC-Quoting.html
    while (hexString.length < 4) {
      hexString = '0' + hexString
    }

    return '\\u' + hexString
  }

  // eslint-disable-next-line no-control-regex
  if (/[\0-\x1F\x7F-\x9F!]|'/.test(str)) {
    // Use ANSI-C quoting syntax.
    return (
      "$'" +
      str
        .replace(/\\/g, '\\\\')
        .replace(/'/g, "\\'")
        .replace(/\n/g, '\\n')
        .replace(/\r/g, '\\r')
        // eslint-disable-next-line no-control-regex
        .replace(/[\0-\x1F\x7F-\x9F!]/g, escapeCharacter) +
      "'"
    )
  }
  // Use single quote syntax.
  return `'${str}'`
}

/** 由行模型构造 cURL 命令（headers/body 缺省时只含 URL） */
export function buildCurl(row: TrafficRow, shell: CurlShell = 'bash', body?: string): string {
  let command: string[] = []
  // Most of these headers are derived from the URL and are automatically added by cURL.
  // The |Accept-Encoding| header is ignored to prevent decompression errors. crbug.com/1015321
  const ignoredHeaders = new Set(['accept-encoding', 'host', 'method', 'path', 'scheme', 'version', 'authority', 'protocol'])

  // cURL command expected to run on the same platform that DevTools run
  // (it may be different from the inspected page platform).
  const escapeString = shell === 'cmd' ? escapeStringWin : escapeStringPosix

  command.push('--url ' + escapeString(row.url).replace(/[[{}\]]/g, '\\$&'))

  let inferredMethod = 'GET'
  const data: string[] = []
  if (body) {
    // Note that formData is not necessarily urlencoded because it might for example
    // come from a fetch request made with an explicitly unencoded body.
    data.push('--data-raw ' + escapeString(body))
    ignoredHeaders.add('content-length')
    inferredMethod = 'POST'
  } else if (row.reqBodyNotKept) {
    // 正文没有保存，命令里给不出 --data；留着原 Content-Length，curl 会按它等一个永远不来的正文。
    ignoredHeaders.add('content-length')
  }

  // WebSocket 行的方法记为 WS，握手本身是 GET。
  const method = row.method === 'WS' ? 'GET' : row.method
  if (method !== inferredMethod) {
    command.push('-X ' + escapeString(method))
  }

  for (const [rawName, value] of headerEntries(row.reqHeaders, row.reqHeadersB64)) {
    const name = rawName.replace(/^:/, '') // Translate SPDY v3 headers to HTTP headers.
    if (ignoredHeaders.has(name.toLowerCase())) {
      continue
    }
    if (!value.trim()) {
      // A header passed with -H with no value or only whitespace as its
      // value tells curl to not set the header at all. To post an empty
      // header, you have to terminate it with a semicolon.
      command.push('-H ' + escapeString(name + ';'))
    } else if (name.toLowerCase() === 'cookie' && value.includes('=')) {
      // If value contains no '=', curl treats it as a filename to read
      // cookies from, which would be a security risk. Fall back to -H in
      // that case.
      command.push('-b ' + escapeString(value))
    } else {
      command.push('-H ' + escapeString(name + ': ' + value))
    }
  }
  command = command.concat(data)

  return 'curl ' + command.join(command.length >= 3 ? (shell === 'cmd' ? ' ^\n  ' : ' \\\n  ') : ' ')
}
