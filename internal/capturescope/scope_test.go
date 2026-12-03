// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package capturescope

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"

	"github.com/dop251/goja"

	"github.com/mintfog/sniffy/internal/hostglob"
)

func TestNormalizeHosts(t *testing.T) {
	got, err := NormalizeHosts([]string{
		" Example.COM ", "https://api.example.com/v1?x=1", "example.com", "*.Example.org:443",
		"10.0.0.1:8080", "[2001:DB8::1]:443", "2001:0db8::2", "", "trailing.dot.",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"example.com", "api.example.com", "*.example.org", "10.0.0.1", "2001:db8::1", "2001:db8::2", "trailing.dot"}
	if !slices.Equal(got, want) {
		t.Fatalf("NormalizeHosts = %q，期望 %q", got, want)
	}

	for _, bad := range []string{"exa mple.com", "a..b", ".example.com", "例子.com", strings.Repeat("a", 254)} {
		if _, err := NormalizeHosts([]string{bad}); err == nil {
			t.Errorf("NormalizeHosts(%q) 应当报错", bad)
		}
	}
	many := make([]string, MaxHosts+1)
	for i := range many {
		many[i] = fmt.Sprintf("h%d.example.com", i)
	}
	if _, err := NormalizeHosts(many); err == nil {
		t.Error("超过上限的白名单应当报错")
	}
}

func TestHostAllows(t *testing.T) {
	hosts, err := NormalizeHosts([]string{"example.com", "*.example.org", "api-*.test", "*.cdn*.net", "10.0.0.1", "2001:db8::1"})
	if err != nil {
		t.Fatal(err)
	}
	s := New(hosts, nil)
	for host, want := range map[string]bool{
		"example.com:443":     true,
		"EXAMPLE.com.":        true,
		"www.example.com":     false,
		"example.org":         true,
		"a.b.example.org:443": true,
		"badexample.org":      false,
		"api-v1.test":         true,
		"api.test":            false,
		"cdn1.net":            true,
		"x.cdn-east.net":      true,
		"10.0.0.1:80":         true,
		"10.0.0.2":            false,
		"[2001:DB8::1]:443":   true,
		"[2001:db8::2]:443":   false,
	} {
		if got := s.HostAllows(host); got != want {
			t.Errorf("HostAllows(%q) = %v，期望 %v", host, got, want)
		}
	}

	var all *Scope
	if !all.HostAllows("anything") || all.HasApp() || all.HasHosts() {
		t.Error("nil 快照应当不限范围")
	}
	if New(nil, nil) != nil {
		t.Error("不限主机也不限应用时应返回 nil")
	}
}

// 白名单的匹配与解密范围共用同一套写法，结论须与 hostglob 的正则一致。
func TestHostPatternMatchesHostglob(t *testing.T) {
	patterns := []string{"example.com", "*.example.com", "*", "a*", "*b", "a*b*c", "*.x*.com", "*.*.com", "*example*"}
	hosts := []string{"example.com", "a.example.com", "example.com.cn", "abc", "ab", "b", "a.x1.com", "x.com", "foo.bar.com", "myexample.net", ""}
	for _, p := range patterns {
		re := hostglob.Compile(p)
		hp := compileHost(p)
		for _, h := range hosts {
			if got, want := hp.match(h), re.MatchString(h); got != want {
				t.Errorf("模式 %q 匹配 %q = %v，hostglob 为 %v", p, h, got, want)
			}
		}
	}
}

func TestAppAllows(t *testing.T) {
	calls := 0
	s := New(nil, func(client, local net.Addr) (bool, error) {
		calls++
		return false, errors.New("boom")
	})
	ok, err := s.AppAllows(&net.TCPAddr{}, &net.TCPAddr{})
	if ok || err == nil || calls != 1 || !s.HasApp() || s.HasHosts() {
		t.Fatalf("AppAllows = (%v, %v)，调用 %d 次", ok, err, calls)
	}
	if !s.HostAllows("any.host") {
		t.Error("没有主机白名单时应当不限主机")
	}
}

// PAC 在系统的 JS 环境里求值，与 HostAllows 逐项比对。
func TestPACMatchesHostAllows(t *testing.T) {
	hosts, err := NormalizeHosts([]string{"example.com", "*.example.org", "api-*.test", "*.cdn*.net", "10.0.0.1", "2001:db8::1"})
	if err != nil {
		t.Fatal(err)
	}
	vm := goja.New()
	// 与浏览器内置的同名函数语义一致：shExpMatch 只用到 *，dnsDomainIs 是后缀比较。
	if _, err := vm.RunString(`
function dnsDomainIs(host, domain) { return host.length >= domain.length && host.substring(host.length - domain.length) == domain; }
function shExpMatch(str, exp) {
  var re = new RegExp("^" + exp.replace(/[.+^${}()|[\]\\]/g, "\\$&").replace(/\*/g, ".*").replace(/\?/g, ".") + "$");
  return re.test(str);
}`); err != nil {
		t.Fatal(err)
	}
	if _, err := vm.RunString(PAC(hosts, "127.0.0.1:8080")); err != nil {
		t.Fatal(err)
	}
	find, _ := goja.AssertFunction(vm.Get("FindProxyForURL"))
	s := New(hosts, nil)
	for _, host := range []string{"example.com", "Example.COM", "www.example.com", "example.org", "a.b.example.org", "badexample.org",
		"api-v1.test", "api.test", "cdn1.net", "x.cdn-east.net", "10.0.0.1", "10.0.0.2", "2001:db8::1", "[2001:db8::1]", "2001:db8::2"} {
		v, err := find(goja.Undefined(), vm.ToValue("http://"+host+"/"), vm.ToValue(host))
		if err != nil {
			t.Fatal(err)
		}
		want := "DIRECT"
		if s.HostAllows(host) {
			want = "PROXY 127.0.0.1:8080"
		}
		if got := v.String(); got != want {
			t.Errorf("PAC(%q) = %q，期望 %q", host, got, want)
		}
	}

	if !strings.Contains(PAC(nil, "127.0.0.1:1"), `return "PROXY 127.0.0.1:1"`) {
		t.Error("空白名单的 PAC 应当一律经代理")
	}
	if PACVersion(hosts) == PACVersion(hosts[1:]) {
		t.Error("白名单变化后 PAC 版本应当随之变化")
	}
}

func BenchmarkHostAllows(b *testing.B) {
	for _, n := range []int{1, 16, 256} {
		hosts := make([]string, n)
		for i := range hosts {
			hosts[i] = fmt.Sprintf("*.h%d.example.com", i)
		}
		s := New(hosts, nil)
		b.Run(fmt.Sprintf("%d项未命中", n), func(b *testing.B) {
			for b.Loop() {
				s.HostAllows("www.google.com:443")
			}
		})
	}
}
