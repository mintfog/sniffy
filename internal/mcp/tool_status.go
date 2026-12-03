// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"strconv"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/service"
)

var getStatusTool = &sdk.Tool{
	Name:  "get_status",
	Title: "Sniffy status",
	Description: "Show Sniffy's state (proxy, recording, HTTPS decryption, root certificate trust, session counts, MCP access) " +
		"and the proxy address, CA certificate file and environment variables that route a command's traffic through Sniffy.",
	Annotations: readOnly(),
}

type noInput struct{}

func (s *Server) getStatus(_ context.Context, _ *sdk.CallToolRequest, _ noInput) (*sdk.CallToolResult, any, error) {
	cfg := s.svc.Config()
	proxy := s.svc.ProxyStatus()
	// 代理只监听通配地址，同机的命令经回环地址连接。
	proxyURL := "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(proxy.Port))
	var b strings.Builder
	fmt.Fprintf(&b, "Sniffy %s\n", s.version)
	fmt.Fprintf(&b, "proxy: %s (%s)\n", proxyURL, proxyState(proxy))
	if s.svc.IsRecording() {
		b.WriteString("recording: on\n")
	} else {
		b.WriteString("recording: off; new traffic isn't recorded, except requests from send_request. The user can turn it on in Sniffy\n")
	}
	fmt.Fprintf(&b, "HTTPS decryption: %s; root certificate trusted by this system: %s\n", onOff(cfg.EnableHTTPS), s.caTrust())
	fmt.Fprintf(&b, "virtual network interface (TUN): %s\n", tunState(s.svc.TunStatus()))
	b.WriteString(s.captureScopeState() + "\n")
	n := s.svc.SessionCounts()
	fmt.Fprintf(&b, "sessions (each kind keeps only the newest, up to its capacity): %d of %d HTTP, %d of %d WebSocket, %d of %d stream\n",
		n.HTTP, n.HTTPCapacity, n.WebSocket, n.WebSocketCapacity, n.Stream, n.StreamCapacity)
	if bp := s.breakpointState(); bp != "" {
		fmt.Fprintf(&b, "breakpoints: %s; paused requests wait until the user continues them in Sniffy or they continue on their own\n", bp)
	}
	a := s.Access()
	fmt.Fprintf(&b, "MCP access: read on; modify %s; send requests %s; reveal secrets %s\n", onOff(a.Modify), onOff(a.Network), onOff(a.Reveal))
	if cfg.ProxyAuth {
		b.WriteString("The proxy requires a username and password. Ask the user for them and put them in the proxy URL as http://USER:PASSWORD@host:port.\n")
	}

	s.writeCaptureEnv(&b, cfg, proxyURL)
	return textResult(b.String()), nil, nil
}

// breakpointState 概括用户在 Sniffy 里设的断点：启用中的规则、全局暂停开关与此刻暂停中的请求，都没有时为空。
// 请求迟迟不结束时，Agent 据此知道是不是被断点挡住了。
func (s *Server) breakpointState() string {
	if s.bp == nil {
		return ""
	}
	var parts []string
	onRequest, onResponse := s.bp.GlobalBreak()
	switch {
	case onRequest && onResponse:
		parts = append(parts, "pausing every request and response")
	case onRequest:
		parts = append(parts, "pausing every request")
	case onResponse:
		parts = append(parts, "pausing every response")
	}
	enabled := 0
	for _, r := range s.bp.ListRules() {
		if r.Enabled {
			enabled++
		}
	}
	if enabled > 0 {
		parts = append(parts, plural(enabled, "enabled breakpoint rule"))
	}
	if n := len(s.bp.List()); n > 0 {
		parts = append(parts, plural(n, "request")+" paused now")
	}
	return strings.Join(parts, ", ")
}

// plural 写出数量与名词，数量不是 1 时名词加 s。
func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// proxyState、caTrust 与 tunState 不输出状态里的原因文本，那是给界面看的中文，只按分类说明。
func proxyState(p service.ProxyStatus) string {
	if p.Running {
		return "listening"
	}
	switch p.ErrorCode {
	case service.ProxyErrorAddressInUse:
		return "not listening: the port is used by another program"
	case service.ProxyErrorPermissionDenied:
		return "not listening: no permission to listen on this port"
	case service.ProxyErrorListenFailed:
		return "not listening: listening failed"
	}
	return "not listening"
}

func (s *Server) caTrust() string {
	trusted, err := s.svc.IsCATrusted()
	switch {
	case err != nil:
		return "unknown"
	case trusted:
		return "yes"
	}
	return "no (HTTPS clients reject Sniffy's certificates unless told to trust its CA file)"
}

func tunState(t service.TunStatus) string {
	state := t.State
	switch {
	case t.ErrorCode == service.TunErrorElevationUnavailable:
		state += " (needs administrator rights; the user has to run Sniffy as administrator)"
	case t.State == service.TunStateFailed:
		state += " (see Sniffy for the reason)"
	}
	if t.CAUntrusted {
		state += "; TLS is forwarded without decryption until the root certificate is trusted"
	}
	return state
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// writeCaptureEnv 写出让一个命令走代理、信任根证书的环境变量。HTTPS 解密关闭时不需要根证书；
// 只解密部分主机时，替换信任库的变量会让其余主机的 HTTPS 失败。
func (s *Server) writeCaptureEnv(b *strings.Builder, cfg service.AppConfig, proxyURL string) {
	ca := ""
	if cfg.EnableHTTPS {
		path, err := s.caFile()
		if err != nil {
			fmt.Fprintf(b, "\nCA certificate: not available (%v)\n", err)
			path = "/path/to/sniffy-ca.pem"
		} else {
			fmt.Fprintf(b, "\nCA certificate (PEM): %s\n", path)
		}
		ca = path
	}
	shell := shellFor(runtime.GOOS)
	fmt.Fprintf(b, "\nTo capture a command's traffic, set these in its environment (%s):\n", shell.name)
	for _, v := range captureEnv {
		if v.ca && !cfg.EnableHTTPS {
			continue
		}
		fmt.Fprintf(b, "%s  # %s\n", shell.assign(v.name, v.value(proxyURL, ca)), v.note)
	}
	switch {
	case !cfg.EnableHTTPS:
		b.WriteString("HTTPS decryption is off, so HTTPS passes through unchanged and needs no certificate variables.\n")
	case cfg.DecryptScope == "allow":
		fmt.Fprintf(b, "Sniffy decrypts HTTPS only for %s. %s\n", hostList(cfg.DecryptAllow), partialDecryptNote)
	case cfg.DecryptScope == "deny":
		fmt.Fprintf(b, "Sniffy decrypts HTTPS for every host except %s. %s\n", hostList(cfg.DecryptDeny), partialDecryptNote)
	}
	b.WriteString("Call get_reference with topic capture_setup for runtimes that ignore these variables.\n")
}

const partialDecryptNote = "Variables that replace the trust store make HTTPS to the hosts it does not decrypt fail, " +
	"so set them only for commands that talk to decrypted hosts; NODE_EXTRA_CA_CERTS adds to the trust store and is always safe."

// listedHosts 是解密范围说明里最多列出的主机模式数。
const listedHosts = 10

func hostList(hosts []string) string {
	if len(hosts) == 0 {
		return "no hosts"
	}
	shown := make([]string, min(len(hosts), listedHosts))
	for i := range shown {
		shown[i] = inline(hosts[i])
	}
	text := strings.Join(shown, ", ")
	if extra := len(hosts) - len(shown); extra > 0 {
		text += fmt.Sprintf(" and %d more", extra)
	}
	return text
}

// captureEnv 是让常见运行时走代理、信任根证书的环境变量，get_status 与 capture_setup 参考共用。
// ca 标出指向根证书的变量。
var captureEnv = []struct {
	name  string
	value func(proxyURL, caFile string) string
	note  string
	ca    bool
}{
	{"HTTP_PROXY", proxyValue, "most HTTP clients", false},
	{"HTTPS_PROXY", proxyValue, "most HTTP clients", false},
	{"http_proxy", proxyValue, "curl and wget read the lowercase names", false},
	{"https_proxy", proxyValue, "curl and wget read the lowercase names", false},
	{"NODE_USE_ENV_PROXY", constValue("1"), "Node.js 24+ built-in fetch and http honor the proxy variables only with this set", false},
	{"NODE_EXTRA_CA_CERTS", caValue, "Node.js; adds to its trust store", true},
	{"REQUESTS_CA_BUNDLE", caValue, "Python requests; replaces its trust store", true},
	{"SSL_CERT_FILE", caValue, "OpenSSL-based clients: Python ssl and httpx, Ruby, Go on Linux; replaces the trust store", true},
	{"CURL_CA_BUNDLE", caValue, "curl; replaces its trust store", true},
	{"GIT_SSL_CAINFO", caValue, "git; replaces its trust store", true},
}

func proxyValue(proxyURL, _ string) string { return proxyURL }
func caValue(_, caFile string) string      { return caFile }
func constValue(v string) func(string, string) string {
	return func(string, string) string { return v }
}

type shellSyntax struct {
	name   string
	assign func(name, value string) string
}

func shellFor(goos string) shellSyntax {
	if goos == "windows" {
		return shellSyntax{"PowerShell", func(n, v string) string {
			return fmt.Sprintf("$env:%s = '%s'", n, strings.ReplaceAll(v, "'", "''"))
		}}
	}
	return shellSyntax{"POSIX shell", func(n, v string) string { return fmt.Sprintf("export %s=%s", n, shellQuote(v)) }}
}

// shellQuote 只在值含 shell 元字符时加单引号。
func shellQuote(v string) string {
	if v != "" && strings.IndexFunc(v, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:@", r))
	}) < 0 {
		return v
	}
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}
