// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

//go:build windows

package sysproxy

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// internetSettingsPath 是 WinINet 代理配置所在的注册表项(当前用户)。
const internetSettingsPath = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// proxyOverride 本地直连排除项;<local> 覆盖不含点号的内网主机名。
const proxyOverride = "localhost;127.0.0.1;<local>"

// autoDetectMark 是本程序关掉「自动检测设置」时在 internetSettingsPath 下留的记号,撤销时据此恢复。记号存在
// 注册表里,程序崩溃退出后,下次撤销照样能恢复。
const autoDetectMark = "SniffyAutoDetect"

// proxyTypeAutoDetect 是 WinINet 连接标志里的「自动检测设置」(PROXY_TYPE_AUTO_DETECT)。
const proxyTypeAutoDetect = 0x8

// 注册表句柄与刷新通知按实例注入，测试可隔离系统配置及 WinINet 副作用。
type proxyKey interface {
	SetStringValue(string, string) error
	SetDWordValue(string, uint32) error
	GetIntegerValue(string) (uint64, uint32, error)
	GetStringValue(string) (string, uint32, error)
	DeleteValue(string) error
	Close() error
}

type windowsProxy struct {
	open    func(access uint32) (proxyKey, error)
	refresh func()
	// connFlags/setConnFlags 读写局域网连接的 WinINet 标志,见 suspendAutoDetect。
	connFlags    func() (uint32, error)
	setConnFlags func(uint32) error
}

var systemProxy = windowsProxy{
	open: func(access uint32) (proxyKey, error) {
		return registry.OpenKey(registry.CURRENT_USER, internetSettingsPath, access)
	},
	refresh:      refresh,
	connFlags:    connFlags,
	setConnFlags: setConnFlags,
}

// Set 写入 ProxyServer/ProxyOverride 并启用代理,接管系统在用的 PAC(见 takeOverPAC),通知 WinINet 立即重读,
// 再关掉「自动检测设置」(见 suspendAutoDetect)。
func Set(host string, port int) error { return systemProxy.set(host, port) }

func (p windowsProxy) set(host string, port int) error {
	k, err := p.open(registry.SET_VALUE | registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表失败: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue("ProxyServer", fmt.Sprintf("%s:%d", host, port)); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyOverride", proxyOverride); err != nil {
		return err
	}
	if err := k.SetDWordValue("ProxyEnable", 1); err != nil {
		return err
	}
	if err := takeOverPAC(k, host, port); err != nil {
		return err
	}
	p.refresh()
	return p.suspendAutoDetect(k)
}

// SetPAC 写入 AutoConfigURL 并关掉固定代理(ProxyEnable=0),通知 WinINet 立即重读,再关掉「自动检测设置」。
// 用户原有的 AutoConfigURL 记进写入的地址,撤销时还原。
func SetPAC(pacURL string) error { return systemProxy.setPAC(pacURL) }

func (p windowsProxy) setPAC(pacURL string) error {
	k, err := p.open(registry.SET_VALUE | registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表失败: %w", err)
	}
	defer k.Close()
	// 读不到即未设置:AutoConfigURL 存在就是启用。
	current, _, _ := k.GetStringValue("AutoConfigURL")
	if err := k.SetStringValue("AutoConfigURL", withUserPAC(pacURL, current)); err != nil {
		return err
	}
	if err := k.SetDWordValue("ProxyEnable", 0); err != nil {
		return err
	}
	p.refresh()
	return p.suspendAutoDetect(k)
}

// Clear 关闭代理(ProxyEnable=0)、撤销本程序设过的 PAC,通知 WinINet 立即重读,再恢复本程序关掉的「自动检测设置」。
func Clear() error { return systemProxy.clear() }

func (p windowsProxy) clear() error {
	k, err := p.open(registry.SET_VALUE | registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表失败: %w", err)
	}
	defer k.Close()
	if err := k.SetDWordValue("ProxyEnable", 0); err != nil {
		return err
	}
	if err := removeOwnPAC(k); err != nil {
		return err
	}
	p.refresh()
	return p.resumeAutoDetect(k)
}

// suspendAutoDetect 关掉「自动检测设置」并留下记号,撤销时恢复。WinINet 先做自动检测(WPAD),检测到的配置优先于
// PAC 与手动代理;这个开关只存在二进制的连接设置里,写注册表值时原样保留,只能经 WinINet 接口改。须在写完注册表
// 并刷新之后调用:读到的标志已包含刚写入的代理与 PAC,去掉自动检测后原样写回。读不到标志时跳过。
func (p windowsProxy) suspendAutoDetect(k proxyKey) error {
	flags, err := p.connFlags()
	if err != nil || flags&proxyTypeAutoDetect == 0 {
		return nil
	}
	// 先留记号再关:关掉之后才崩溃也能恢复。
	if err := k.SetDWordValue(autoDetectMark, 1); err != nil {
		return err
	}
	if err := p.setConnFlags(flags &^ proxyTypeAutoDetect); err != nil {
		return fmt.Errorf("关闭自动检测设置失败: %w", err)
	}
	p.refresh()
	return nil
}

// resumeAutoDetect 恢复 suspendAutoDetect 关掉的「自动检测设置」,没有记号时什么都不做。
func (p windowsProxy) resumeAutoDetect(k proxyKey) error {
	if _, _, err := k.GetIntegerValue(autoDetectMark); err != nil {
		return nil
	}
	flags, err := p.connFlags()
	if err != nil {
		return fmt.Errorf("读取连接设置失败: %w", err)
	}
	if err := p.setConnFlags(flags | proxyTypeAutoDetect); err != nil {
		return fmt.Errorf("恢复自动检测设置失败: %w", err)
	}
	if err := k.DeleteValue(autoDetectMark); err != nil {
		return err
	}
	p.refresh()
	return nil
}

// takeOverPAC 让固定代理在系统用着 PAC 时也生效:WinINet 先用 PAC,手动代理只在没有 PAC 时起作用。系统里是
// 用户的 PAC,或本程序记着用户 PAC 的地址时,换成本程序 host:port 上的 PAC 并记下用户原有的,撤销时还原;
// 走固定代理时当前方案不带主机白名单,按它答复的 PAC 让所有主机经代理。只剩本程序没记着用户 PAC 的地址时直接删掉。
func takeOverPAC(k proxyKey, host string, port int) error {
	current, _, err := k.GetStringValue("AutoConfigURL")
	if err != nil || strings.TrimSpace(current) == "" {
		return nil
	}
	if isOwnPAC(current) && userPAC(current) == "" {
		return k.DeleteValue("AutoConfigURL")
	}
	return k.SetStringValue("AutoConfigURL", withUserPAC(PACURL(host, port, ""), current))
}

// removeOwnPAC 撤销本程序设过的 AutoConfigURL:还原它记下的用户原有 PAC,没有时删掉。用户自己的 PAC
// 不动;读不到(未设置)时什么都不做。
func removeOwnPAC(k proxyKey) error {
	pacURL, _, err := k.GetStringValue("AutoConfigURL")
	if err != nil || !isOwnPAC(pacURL) {
		return nil
	}
	if user := userPAC(pacURL); user != "" {
		return k.SetStringValue("AutoConfigURL", user)
	}
	return k.DeleteValue("AutoConfigURL")
}

// PointsTo 报告 WinINet 代理当前是否已启用且指向 host:port,或用的是 host:port 上本程序的 PAC。
func PointsTo(host string, port int) bool { return systemProxy.pointsTo(host, port) }

func (p windowsProxy) pointsTo(host string, port int) bool {
	k, err := p.open(registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	if pacURL, _, err := k.GetStringValue("AutoConfigURL"); err == nil && pacPointsTo(pacURL, host, port) {
		return true
	}
	if enabled, _, err := k.GetIntegerValue("ProxyEnable"); err != nil || enabled != 1 {
		return false
	}
	server, _, err := k.GetStringValue("ProxyServer")
	if err != nil {
		return false
	}
	return server == fmt.Sprintf("%s:%d", host, port)
}

// WinINet 每连接选项(INTERNET_OPTION_PER_CONNECTION_OPTION)的取值。连接名为空即局域网设置,与注册表里
// ProxyEnable 等值对应的是同一份。
const (
	internetOptionPerConnectionOption = 75
	internetPerConnFlags              = 1
	internetPerConnFlagsUI            = 10
)

// perConnOption 对应 INTERNET_PER_CONN_OPTIONW:DWORD 后接 8 字节的 union。uint64 在 386 上按 4 字节、64 位
// 平台上按 8 字节对齐,与 C 的布局一致。
type perConnOption struct {
	option uint32
	value  uint64
}

// perConnOptionList 对应 INTERNET_PER_CONN_OPTION_LISTW。
type perConnOptionList struct {
	size        uint32
	connection  *uint16
	optionCount uint32
	optionError uint32
	options     *perConnOption
}

var (
	wininet             = windows.NewLazySystemDLL("wininet.dll")
	internetSetOption   = wininet.NewProc("InternetSetOptionW")
	internetQueryOption = wininet.NewProc("InternetQueryOptionW")
)

// connFlags 读局域网连接的标志。用界面上的那份(FLAGS_UI):FLAGS 是 WinINet 按检测结果调整过的。
func connFlags() (uint32, error) {
	opt := perConnOption{option: internetPerConnFlagsUI}
	list := perConnOptionList{optionCount: 1, options: &opt}
	list.size = uint32(unsafe.Sizeof(list))
	size := list.size
	if r, _, err := internetQueryOption.Call(0, internetOptionPerConnectionOption, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&size))); r == 0 {
		return 0, err
	}
	return uint32(opt.value), nil
}

// setConnFlags 写局域网连接的标志,WinINet 一并写回注册表。
func setConnFlags(flags uint32) error {
	opt := perConnOption{option: internetPerConnFlags, value: uint64(flags)}
	list := perConnOptionList{optionCount: 1, options: &opt}
	list.size = uint32(unsafe.Sizeof(list))
	if r, _, err := internetSetOption.Call(0, internetOptionPerConnectionOption, uintptr(unsafe.Pointer(&list)), uintptr(list.size)); r == 0 {
		return err
	}
	return nil
}

// refresh 通知 WinINet 立即重读代理设置;否则已运行的应用不会感知本次变更。
// 调用失败不致命:设置已落注册表,新启动的应用仍会生效。
func refresh() {
	const (
		internetOptionSettingsChanged = 39
		internetOptionRefresh         = 37
	)
	internetSetOption.Call(0, internetOptionSettingsChanged, 0, 0)
	internetSetOption.Call(0, internetOptionRefresh, 0, 0)
}
