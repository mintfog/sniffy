// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build windows

package sysproxy

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"
)

type registryCall struct {
	op, name string
	value    any
}

type fakeProxyKey struct {
	calls    *[]registryCall
	failAt   string
	err      error
	enabled  uint64
	server   string
	override string
	pac      string
	// marked 为真时注册表里有 autoDetectMark;flags 是 WinINet 连接标志。
	marked bool
	flags  uint32
}

func (k *fakeProxyKey) record(op, name string, value any) error {
	*k.calls = append(*k.calls, registryCall{op, name, value})
	if op+":"+name == k.failAt {
		return k.err
	}
	return nil
}

func (k *fakeProxyKey) SetStringValue(name, value string) error {
	return k.record("string", name, value)
}

func (k *fakeProxyKey) SetDWordValue(name string, value uint32) error {
	return k.record("dword", name, value)
}

func (k *fakeProxyKey) GetIntegerValue(name string) (uint64, uint32, error) {
	err := k.record("integer", name, nil)
	if err == nil && name == autoDetectMark && !k.marked {
		err = registry.ErrNotExist
	}
	return k.enabled, registry.DWORD, err
}

func (k *fakeProxyKey) GetStringValue(name string) (string, uint32, error) {
	switch name {
	case "AutoConfigURL":
		return k.pac, registry.SZ, k.record("get", name, nil)
	case "ProxyOverride":
		return k.override, registry.SZ, k.record("get", name, nil)
	}
	return k.server, registry.SZ, k.record("get", name, nil)
}

func (k *fakeProxyKey) DeleteValue(name string) error {
	return k.record("delete", name, nil)
}

func (k *fakeProxyKey) Close() error {
	return k.record("close", "", nil)
}

// tempBackup 返回备份文件在本测试临时目录里的 backupStore。
func tempBackup(t *testing.T) backupStore {
	path := filepath.Join(t.TempDir(), "system-proxy.json")
	return backupStore{path: func() (string, error) { return path, nil }}
}

// winTakeOverReads 是 set、setPAC 写入前的读取：判断是否本程序设过的代理(未启用固定代理、没用本程序的 PAC)，
// 再记下原有的设置。
var winTakeOverReads = []registryCall{
	{"get", "AutoConfigURL", nil},
	{"integer", "ProxyEnable", nil},
	{"integer", "ProxyEnable", nil},
	{"get", "ProxyServer", nil},
	{"get", "ProxyOverride", nil},
}

func fakeWindowsProxy(t *testing.T, key *fakeProxyKey, openErr error) windowsProxy {
	return windowsProxy{
		backup: tempBackup(t),
		open: func(access uint32) (proxyKey, error) {
			*key.calls = append(*key.calls, registryCall{"open", "", access})
			if openErr != nil {
				return nil, openErr
			}
			return key, nil
		},
		refresh: func() { *key.calls = append(*key.calls, registryCall{"refresh", "", nil}) },
		connFlags: func() (uint32, error) {
			return key.flags, key.record("flags", "", nil)
		},
		setConnFlags: func(flags uint32) error {
			return key.record("setflags", "", flags)
		},
	}
}

func TestWindowsProxyWrites(t *testing.T) {
	t.Parallel()
	failure := errors.New("注册表访问失败")
	for _, tt := range []struct {
		name   string
		clear  bool
		writes []registryCall
		// autoDetect 是刷新之后处理「自动检测设置」的读取:设置时读连接标志,清除时找记号。
		autoDetect registryCall
	}{
		{"设置", false, []registryCall{
			{"string", "ProxyServer", "proxy.example:3128"},
			{"string", "ProxyOverride", "localhost;127.0.0.1;<local>"},
			{"dword", "ProxyEnable", uint32(1)},
		}, registryCall{"flags", "", nil}},
		{"清除", true, []registryCall{{"dword", "ProxyEnable", uint32(0)}}, registryCall{"integer", autoDetectMark, nil}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for fail := -2; fail < len(tt.writes); fail++ {
				name := "全部成功"
				if fail == -1 {
					name = "打开失败"
				} else if fail >= 0 {
					name = tt.writes[fail].name + "失败"
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					var calls []registryCall
					key := &fakeProxyKey{calls: &calls, err: failure}
					var openErr error
					if fail == -1 {
						openErr = failure
					}
					if fail >= 0 {
						key.failAt = tt.writes[fail].op + ":" + tt.writes[fail].name
					}
					proxy := fakeWindowsProxy(t, key, openErr)

					var err error
					if tt.clear {
						err = proxy.clear()
					} else {
						err = proxy.set("proxy.example", 3128)
					}

					want := []registryCall{{"open", "", uint32(registry.SET_VALUE | registry.QUERY_VALUE)}}
					if !tt.clear && fail != -1 {
						want = append(want, winTakeOverReads...)
					}
					switch {
					case fail == -2:
						require.NoError(t, err)
						want = append(want, tt.writes...)
						want = append(want, registryCall{"get", "AutoConfigURL", nil}, registryCall{"refresh", "", nil}, tt.autoDetect, registryCall{"close", "", nil})
					case fail == -1:
						require.ErrorIs(t, err, failure)
						assert.Contains(t, err.Error(), "打开注册表失败")
					default:
						require.ErrorIs(t, err, failure)
						want = append(want, tt.writes[:fail+1]...)
						want = append(want, registryCall{"close", "", nil})
					}
					assert.Equal(t, want, calls)
				})
			}
		})
	}
}

func TestWindowsProxyPointsTo(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name      string
		enabled   uint64
		server    string
		failAt    string
		openError bool
		reads     int
		want      bool
	}{
		{"匹配", 1, "localhost:8080", "", false, 2, true},
		{"已停用", 0, "localhost:8080", "", false, 1, false},
		{"异常启用值", 2, "localhost:8080", "", false, 1, false},
		{"主机不匹配", 1, "other:8080", "", false, 2, false},
		{"端口不匹配", 1, "localhost:8081", "", false, 2, false},
		{"空地址", 1, "", "", false, 2, false},
		{"逐协议配置不精确匹配", 1, "http=localhost:8080;https=localhost:8080", "", false, 2, false},
		{"打开失败", 1, "localhost:8080", "", true, 0, false},
		{"读取启用状态失败", 1, "localhost:8080", "integer:ProxyEnable", false, 1, false},
		{"读取地址失败", 1, "localhost:8080", "get:ProxyServer", false, 2, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls []registryCall
			failure := errors.New("读取失败")
			key := &fakeProxyKey{
				calls:   &calls,
				failAt:  tt.failAt,
				err:     failure,
				enabled: tt.enabled,
				server:  tt.server,
			}
			var openErr error
			if tt.openError {
				openErr = failure
			}
			proxy := fakeWindowsProxy(t, key, openErr)
			assert.Equal(t, tt.want, proxy.pointsTo("localhost", 8080))
			want := []registryCall{{"open", "", uint32(registry.QUERY_VALUE)}}
			if !tt.openError {
				want = append(want, registryCall{"get", "AutoConfigURL", nil})
			}
			if tt.reads > 0 {
				want = append(want, registryCall{"integer", "ProxyEnable", nil})
			}
			if tt.reads > 1 {
				want = append(want, registryCall{"get", "ProxyServer", nil})
			}
			if !tt.openError {
				want = append(want, registryCall{"close", "", nil})
			}
			assert.Equal(t, want, calls)
		})
	}
}

// 清除时只撤销本程序设过的 AutoConfigURL：记着用户原有的 PAC 就还原它，没有就删掉。设固定代理时系统里在用的
// PAC 会盖过手动代理，故换成本程序不带版本的 PAC 并记下用户原有的；只剩本程序没记着用户 PAC 的地址时删掉。
// 设 PAC 时把用户原有的 AutoConfigURL 记进写入的地址。指向本端口的 PAC 也算指向本程序。
func TestWindowsProxyPAC(t *testing.T) {
	t.Parallel()
	const corp = "http://wpad.corp/proxy.pac"
	own := PACURL("127.0.0.1", 8080, "v1")
	ownWithCorp := withUserPAC(own, corp)
	require.Equal(t, "http://127.0.0.1:8080/sniffy.pac?prev=http%3A%2F%2Fwpad.corp%2Fproxy.pac&v=v1", ownWithCorp)
	takenOver := &registryCall{"string", "AutoConfigURL", withUserPAC(PACURL("127.0.0.1", 8080, ""), corp)}
	for _, tt := range []struct {
		name, pac  string
		set, clear *registryCall
	}{
		{"本程序的 PAC", own, &registryCall{"delete", "AutoConfigURL", nil}, &registryCall{"delete", "AutoConfigURL", nil}},
		{"本程序的 PAC 记着用户的", ownWithCorp, takenOver, &registryCall{"string", "AutoConfigURL", corp}},
		{"用户的 PAC", corp, takenOver, nil},
		{"未设置", "", nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			for _, clear := range []bool{false, true} {
				var calls []registryCall
				key := &fakeProxyKey{calls: &calls, pac: tt.pac}
				proxy := fakeWindowsProxy(t, key, nil)
				want := tt.set
				if clear {
					want = tt.clear
					require.NoError(t, proxy.clear())
				} else {
					require.NoError(t, proxy.set("127.0.0.1", 8080))
				}
				var writes []registryCall
				for _, c := range calls {
					if c.name == "AutoConfigURL" && c.op != "get" {
						writes = append(writes, c)
					}
				}
				if want == nil {
					assert.Empty(t, writes, "clear=%v", clear)
				} else {
					assert.Equal(t, []registryCall{*want}, writes, "clear=%v", clear)
				}
			}
		})
	}

	for _, tt := range []struct {
		name, current, want string
		// owned 为真时系统已在用本程序的 PAC，没有备份可沿用，不读原有设置。
		owned bool
	}{
		{"未设置", "", own, false},
		{"用户的 PAC", corp, ownWithCorp, false},
		{"本程序的 PAC 沿用记下的", withUserPAC(PACURL("127.0.0.1", 8080, "v0"), corp), ownWithCorp, true},
	} {
		t.Run("SetPAC/"+tt.name, func(t *testing.T) {
			t.Parallel()
			var calls []registryCall
			key := &fakeProxyKey{calls: &calls, pac: tt.current}
			require.NoError(t, fakeWindowsProxy(t, key, nil).setPAC(own))
			reads := winTakeOverReads
			if tt.owned {
				reads = reads[:2]
			}
			assert.Equal(t, slices.Concat([]registryCall{{"open", "", uint32(registry.SET_VALUE | registry.QUERY_VALUE)}}, reads, []registryCall{
				{"get", "AutoConfigURL", nil},
				{"string", "AutoConfigURL", tt.want},
				{"dword", "ProxyEnable", uint32(0)},
				{"refresh", "", nil},
				{"flags", "", nil},
				{"close", "", nil},
			}), calls)
		})
	}

	var calls []registryCall
	key := &fakeProxyKey{calls: &calls, pac: ownWithCorp}
	assert.True(t, fakeWindowsProxy(t, key, nil).pointsTo("127.0.0.1", 8080))
	assert.False(t, fakeWindowsProxy(t, key, nil).pointsTo("127.0.0.1", 8081))
}

// 设置时「自动检测设置」开着就留记号再关掉，清除时按记号恢复；先留记号，关掉之后才崩溃也能恢复。
func TestWindowsAutoDetect(t *testing.T) {
	t.Parallel()
	failure := errors.New("WinINet 调用失败")
	for _, tt := range []struct {
		name    string
		clear   bool
		flags   uint32
		marked  bool
		failAt  string
		wantErr bool
		tail    []registryCall
	}{
		{name: "设置时开着就关掉", flags: 0xb, tail: []registryCall{
			{"flags", "", nil}, {"dword", autoDetectMark, uint32(1)}, {"setflags", "", uint32(0x3)}, {"refresh", "", nil},
		}},
		{name: "设置时关着不动", flags: 0x3, tail: []registryCall{{"flags", "", nil}}},
		{name: "读不到连接标志就跳过", flags: 0xb, failAt: "flags:", tail: []registryCall{{"flags", "", nil}}},
		{name: "关不掉就报错，记号留给撤销", flags: 0xb, failAt: "setflags:", wantErr: true, tail: []registryCall{
			{"flags", "", nil}, {"dword", autoDetectMark, uint32(1)}, {"setflags", "", uint32(0x3)},
		}},
		{name: "清除时按记号恢复", clear: true, flags: 0x1, marked: true, tail: []registryCall{
			{"integer", autoDetectMark, nil}, {"flags", "", nil}, {"setflags", "", uint32(0x9)}, {"delete", autoDetectMark, nil}, {"refresh", "", nil},
		}},
		{name: "清除时没有记号不动", clear: true, flags: 0x1, tail: []registryCall{{"integer", autoDetectMark, nil}}},
		{name: "恢复失败保留记号", clear: true, flags: 0x1, marked: true, failAt: "setflags:", wantErr: true, tail: []registryCall{
			{"integer", autoDetectMark, nil}, {"flags", "", nil}, {"setflags", "", uint32(0x9)},
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var calls []registryCall
			key := &fakeProxyKey{calls: &calls, flags: tt.flags, marked: tt.marked, failAt: tt.failAt, err: failure}
			proxy := fakeWindowsProxy(t, key, nil)
			var err error
			if tt.clear {
				err = proxy.clear()
			} else {
				err = proxy.set("127.0.0.1", 8080)
			}
			if tt.wantErr {
				require.ErrorIs(t, err, failure)
			} else {
				require.NoError(t, err)
			}
			refresh := slices.Index(calls, registryCall{"refresh", "", nil})
			require.GreaterOrEqual(t, refresh, 0)
			assert.Equal(t, append(tt.tail, registryCall{"close", "", nil}), calls[refresh+1:])
		})
	}
}

func TestWindowsProxyRegistryLifecycle(t *testing.T) {
	t.Parallel()

	// 临时注册表项与刷新替身共同隔离测试，避免影响当前用户的代理及桌面应用。
	path := `Software\SniffySysproxyTest-` + rand.Text()
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, key.Close())
		assert.NoError(t, registry.DeleteKey(registry.CURRENT_USER, path))
	})
	refreshes := 0
	proxy := windowsProxy{
		open: func(access uint32) (proxyKey, error) {
			return registry.OpenKey(registry.CURRENT_USER, path, access)
		},
		refresh:      func() { refreshes++ },
		connFlags:    func() (uint32, error) { return 0x3, nil },
		setConnFlags: func(uint32) error { return errors.New("自动检测本来就关着，不应改写连接标志") },
		backup:       tempBackup(t),
	}
	assert.False(t, proxy.pointsTo("127.0.0.1", 8080))
	for _, address := range []struct {
		host string
		port int
	}{
		{"127.0.0.1", 8080},
		{"proxy.example", 65535},
	} {
		require.NoError(t, proxy.set(address.host, address.port))
		assert.True(t, proxy.pointsTo(address.host, address.port))
		assert.False(t, proxy.pointsTo(address.host, address.port-1))
		server, kind, err := key.GetStringValue("ProxyServer")
		require.NoError(t, err)
		assert.Equal(t, uint32(registry.SZ), kind)
		assert.Equal(t, fmt.Sprintf("%s:%d", address.host, address.port), server)
		bypass, _, err := key.GetStringValue("ProxyOverride")
		require.NoError(t, err)
		assert.Equal(t, "localhost;127.0.0.1;<local>", bypass)
		require.NoError(t, proxy.clear())
		assert.False(t, proxy.pointsTo(address.host, address.port))
		// 设置前这几个值都不存在，撤销时删掉。
		for _, name := range []string{"ProxyEnable", "ProxyServer", "ProxyOverride"} {
			_, _, err := key.GetStringValue(name)
			assert.ErrorIs(t, err, registry.ErrNotExist, name)
		}
	}
	require.NoError(t, proxy.clear())
	assert.Equal(t, 5, refreshes)
	require.NoError(t, key.SetStringValue("ProxyEnable", "1"))
	assert.False(t, proxy.pointsTo("proxy.example", 65535))
	require.NoError(t, key.SetDWordValue("ProxyEnable", 1))
	require.NoError(t, key.SetDWordValue("ProxyServer", 8080))
	assert.False(t, proxy.pointsTo("proxy.example", 65535))
}

// 关闭系统代理时还原用户原有的设置，场景同 Linux 的 TestClearRestoresManualProxy，在临时注册表项上运行。
func TestClearRestoresManualProxy(t *testing.T) {
	t.Parallel()
	const corpPAC = "http://wpad.corp/proxy.pac"
	manual := map[string]any{"ProxyEnable": uint64(1), "ProxyServer": "corp-proxy.example:3128", "ProxyOverride": "*.corp.example;<local>"}
	userChange := map[string]any{"ProxyServer": "other-proxy.example:8888"}
	for _, tt := range []struct {
		name    string
		initial map[string]any
		steps   []string
	}{
		{"固定代理", manual, []string{"set 8080", "clear"}},
		{"原来停用着固定代理", map[string]any{"ProxyEnable": uint64(0), "ProxyServer": "old-proxy.example:3128", "ProxyOverride": "<local>"}, []string{"set 8080", "clear"}},
		{"原来用着 PAC", map[string]any{"ProxyEnable": uint64(1), "ProxyServer": "corp-proxy.example:3128", "AutoConfigURL": corpPAC}, []string{"set 8080", "clear"}},
		{"固定代理改用 PAC", manual, []string{"pac", "clear"}},
		{"接管期间换端口、切换 PAC", manual, []string{"set 8080", "set 8081", "pac", "set 8082", "clear"}},
		{"崩溃后下次运行撤销", manual, []string{"set 8080", "restart", "clear"}},
		{"接管期间用户自己改了", manual, []string{"set 8080", "user", "clear"}},
		{"用户改过之后再次接管", manual, []string{"set 8080", "user", "set 8080", "clear"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := `Software\SniffySysproxyTest-` + rand.Text()
			key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
			require.NoError(t, err)
			t.Cleanup(func() {
				assert.NoError(t, key.Close())
				assert.NoError(t, registry.DeleteKey(registry.CURRENT_USER, path))
			})
			write := func(values map[string]any) {
				for name, value := range values {
					if v, ok := value.(uint64); ok {
						require.NoError(t, key.SetDWordValue(name, uint32(v)))
					} else {
						require.NoError(t, key.SetStringValue(name, value.(string)))
					}
				}
			}
			snapshot := func() map[string]any {
				values := map[string]any{}
				if v, _, err := key.GetIntegerValue("ProxyEnable"); err == nil {
					values["ProxyEnable"] = v
				}
				for _, name := range []string{"ProxyServer", "ProxyOverride", "AutoConfigURL"} {
					if v, _, err := key.GetStringValue(name); err == nil {
						values[name] = v
					}
				}
				return values
			}
			write(tt.initial)
			want := snapshot()
			backup := tempBackup(t)
			backupPath, _ := backup.path()
			proxy := windowsProxy{
				open: func(access uint32) (proxyKey, error) {
					return registry.OpenKey(registry.CURRENT_USER, path, access)
				},
				refresh:      func() {},
				connFlags:    func() (uint32, error) { return 0x3, nil },
				setConnFlags: func(uint32) error { return errors.New("自动检测本来就关着，不应改写连接标志") },
				backup:       backup,
			}
			for _, step := range tt.steps {
				switch step {
				case "set 8080", "set 8081", "set 8082":
					var port int
					fmt.Sscanf(step, "set %d", &port)
					require.NoError(t, proxy.set("127.0.0.1", port))
					assert.True(t, proxy.pointsTo("127.0.0.1", port), step)
				case "pac":
					require.NoError(t, proxy.setPAC(PACURL("127.0.0.1", 8080, "v1")))
					assert.True(t, proxy.pointsTo("127.0.0.1", 8080), step)
				case "restart":
					assert.FileExists(t, backupPath, "崩溃后备份应仍在配置区")
				case "user":
					write(userChange)
					want = snapshot()
				case "clear":
					require.NoError(t, proxy.clear())
				}
			}
			assert.Equal(t, want, snapshot())
			assert.NoFileExists(t, backupPath)
		})
	}
}
