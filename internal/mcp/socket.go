// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package mcp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/mintfog/sniffy/internal/platform"
)

const (
	// socketSessionLimit 是同时在线的 socket 会话上限，超出的连接直接关闭。
	socketSessionLimit = 32
	// socketCheckInterval 是检查 socket 文件是否还在的间隔：临时目录的定期清理（Windows 存储感知、
	// macOS 的定期清理）可能删掉它，中继按固定路径连接，文件没了就全部失败。
	socketCheckInterval = 10 * time.Second
)

// ErrSocketInUse 表示另一个 Sniffy 实例已在同一个 socket 上提供 MCP。
var ErrSocketInUse = errors.New("MCP 已由另一个 Sniffy 实例提供")

// SocketListener 在本机 socket 上监听，每个连接是一个 MCP 会话，按 stdio 的换行分隔 JSON 帧收发。
type SocketListener struct {
	srv  *Server
	path string
	done chan struct{}
	wg   sync.WaitGroup

	// onChange 在客户端连上、断开或报上名称时调用。
	onChange func()

	mu       sync.Mutex
	ln       *net.UnixListener
	file     os.FileInfo // 本实例创建的 socket 文件，关闭时只删它
	sessions map[*sdk.ServerSession]*socketSession
	nextID   uint64
	// repairFailed 表示上一次重建失败，失败持续期间只记一次日志。
	repairFailed bool
	closed       bool

	// settled 是处理完的连接数：没建会话就关掉的，以及会话结束、断开的通知已发出的。测试据此等一个连接的影响落定。
	settled atomic.Int64
}

// socketSession 是一个在线的 socket 会话。
type socketSession struct {
	id      uint64
	conn    *clientConn
	pid     int
	program string
	since   time.Time
}

// Client 是 MCP 页列出的一个在线客户端。
type Client struct {
	ID      uint64 `json:"id"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	// Program 是连上来的程序；经中继连接时是拉起中继的程序。
	Program     string    `json:"program,omitempty"`
	PID         int       `json:"pid"`
	ConnectedAt time.Time `json:"connectedAt"`
	LastActive  time.Time `json:"lastActive"`
}

// ListenSocket 在 path 上为 MCP 客户端监听。
func (s *Server) ListenSocket(path string) (*SocketListener, error) {
	return s.listenSocket(path, func() {})
}

func (s *Server) listenSocket(path string, onChange func()) (*SocketListener, error) {
	ln, file, err := listenSocket(path)
	if err != nil {
		return nil, err
	}
	l := &SocketListener{
		srv:      s,
		path:     path,
		onChange: onChange,
		done:     make(chan struct{}),
		ln:       ln,
		file:     file,
		sessions: map[*sdk.ServerSession]*socketSession{},
	}
	l.wg.Add(2)
	go l.serve(ln)
	go l.watch()
	return l, nil
}

// listenSocket 在 path 上监听。path 上已有 socket 时先试连：有人应答说明另一个实例在服务，不抢占；
// 连不上的是残留，删掉重建。path 上是别的文件时不删，报错：路径可以经环境变量改到任意位置。
func listenSocket(path string) (*net.UnixListener, os.FileInfo, error) {
	if err := prepareSocketDir(filepath.Dir(path)); err != nil {
		return nil, nil, err
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, nil, fmt.Errorf("MCP socket 的位置 %s 上已有一个不是 socket 的文件", path)
		}
		if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
			_ = c.Close()
			return nil, nil, ErrSocketInUse
		}
		if err := os.Remove(path); err != nil {
			return nil, nil, fmt.Errorf("删除残留的 MCP socket: %w", err)
		}
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, nil, fmt.Errorf("监听 MCP socket: %w", err)
	}
	// 文件可能已被删掉、换成另一个实例的 socket，由 Close 核对后再删。
	ln.SetUnlinkOnClose(false)
	file, err := os.Lstat(path)
	if err != nil {
		_ = ln.Close()
		return nil, nil, fmt.Errorf("读取 MCP socket: %w", err)
	}
	return ln, file, nil
}

// prepareSocketDir 建好 socket 所在的目录并只让当前用户访问。临时目录可能是共享目录：
// 已存在的目录属主不是当前用户、或是链接时不在其中监听，否则别人能替换其中的 socket。
func prepareSocketDir(dir string) error {
	_, statErr := os.Lstat(dir)
	created := errors.Is(statErr, fs.ErrNotExist)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建 MCP socket 目录: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("读取 MCP socket 目录: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s 不是目录，不在其中监听 MCP socket", dir)
	}
	owned, err := platform.OwnedByCurrentUser(dir)
	if err != nil {
		return fmt.Errorf("读取 MCP socket 目录的属主: %w", err)
	}
	if !owned {
		return fmt.Errorf("目录 %s 的属主不是当前用户，不在其中监听 MCP socket", dir)
	}
	return restrictSocketDir(dir, created)
}

// restrictSocketDir 让目录只有当前用户能访问。Windows 不核对对端用户，靠的就是这道权限。本次新建的目录
// 继承父目录的权限（Windows 上 TEMP 可能指向共享目录），直接收紧；已存在的目录不替用户改，它可能是经
// SNIFFY_MCP_SOCKET 指定、另有用途的目录，权限过宽时不在其中监听。
func restrictSocketDir(dir string, created bool) error {
	if created {
		if err := platform.RestrictToOwner(dir); err != nil {
			return fmt.Errorf("收紧 MCP socket 目录的权限: %w", err)
		}
		return nil
	}
	only, err := platform.OwnerOnly(dir)
	if err != nil {
		return fmt.Errorf("读取 MCP socket 目录的权限: %w", err)
	}
	if !only {
		return fmt.Errorf("别的用户也能访问目录 %s，只允许当前用户访问后才在其中监听 MCP socket", dir)
	}
	return nil
}

func (l *SocketListener) serve(ln *net.UnixListener) {
	defer l.wg.Done()
	for {
		c, err := ln.AcceptUnix()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			log.Printf("MCP socket 接受连接失败: %v", err)
			// 描述符耗尽之类的错误会立刻重现，稍等再试，免得空转。
			select {
			case <-l.done:
				return
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		l.admit(c)
	}
}

// admit 核对对端后为连接建立 MCP 会话。
func (l *SocketListener) admit(c *net.UnixConn) {
	pid, err := checkPeer(c)
	if err != nil {
		// 另一个实例判断 socket 是否被占用时连上就断开，macOS 上随后取不到已断开对端的 PID；这种连接直接关掉，不记日志。
		if !errors.Is(err, syscall.ENOTCONN) {
			log.Printf("拒绝 MCP 连接: %v", err)
		}
		l.reject(c)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		l.reject(c)
		return
	}
	if len(l.sessions) >= socketSessionLimit {
		log.Printf("MCP 会话已达上限 %d，关闭进程 %d 的连接", socketSessionLimit, pid)
		l.reject(c)
		return
	}
	conn := newClientConn(c, l.onChange)
	ss, err := l.srv.sdk.Connect(context.Background(), &sdk.IOTransport{Reader: conn, Writer: conn}, nil)
	if err != nil {
		log.Printf("建立 MCP 会话失败: %v", err)
		l.reject(c)
		return
	}
	l.nextID++
	sess := &socketSession{id: l.nextID, conn: conn, pid: pid, since: time.Now()}
	l.sessions[ss] = sess
	l.srv.peers.Store(ss, pid)
	l.wg.Add(1)
	go l.track(ss, sess)
}

func (l *SocketListener) reject(c *net.UnixConn) {
	_ = c.Close()
	l.settled.Add(1)
}

func (l *SocketListener) track(ss *sdk.ServerSession, sess *socketSession) {
	defer l.wg.Done()
	// 查进程在 Windows 上要遍历进程快照，不放在接受连接的循环里。
	program := clientProgram(sess.pid)
	l.mu.Lock()
	sess.program = program
	l.mu.Unlock()
	log.Printf("MCP 客户端已连接（%s，进程 %d）", orUnknown(program), sess.pid)
	l.onChange()
	_ = ss.Wait()
	_ = sess.conn.Close()
	l.mu.Lock()
	delete(l.sessions, ss)
	l.mu.Unlock()
	l.srv.peers.Delete(ss)
	log.Printf("MCP 客户端已断开（%s，进程 %d）", orUnknown(program), sess.pid)
	l.onChange()
	l.settled.Add(1)
}

func orUnknown(program string) string {
	if program == "" {
		return "未知程序"
	}
	return program
}

// Clients 返回在线的客户端，按连上的先后排列。
func (l *SocketListener) Clients() []Client {
	l.mu.Lock()
	defer l.mu.Unlock()
	clients := make([]Client, 0, len(l.sessions))
	for _, s := range l.sessions {
		impl, last := s.conn.clientState()
		clients = append(clients, Client{
			ID: s.id, Name: impl.Name, Version: impl.Version, Program: s.program,
			PID: s.pid, ConnectedAt: s.since, LastActive: last,
		})
	}
	slices.SortFunc(clients, func(a, b Client) int { return cmp.Compare(a.ID, b.ID) })
	return clients
}

// DisconnectAll 断开全部会话，socket 照常监听。直接关闭连接：客户端看到的与 Sniffy 退出时一样，
// 进行中的调用随之取消，不必等它们答完。
func (l *SocketListener) DisconnectAll() {
	l.mu.Lock()
	sessions := slices.Collect(maps.Values(l.sessions))
	l.mu.Unlock()
	for _, s := range sessions {
		_ = s.conn.Close()
	}
}

func (l *SocketListener) watch() {
	defer l.wg.Done()
	t := time.NewTicker(socketCheckInterval)
	defer t.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-t.C:
			l.repair()
		}
	}
}

// repair 在 socket 文件不见了时原地重建，旧的监听随之关闭，已在的会话不受影响。
func (l *SocketListener) repair() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	if _, err := os.Lstat(l.path); err == nil {
		return
	}
	ln, file, err := listenSocket(l.path)
	if err != nil {
		if !l.repairFailed {
			log.Printf("重建 MCP socket 失败: %v", err)
		}
		l.repairFailed = true
		return
	}
	l.repairFailed = false
	_ = l.ln.Close()
	l.ln, l.file = ln, file
	l.wg.Add(1)
	go l.serve(ln)
}

// Close 停止监听并断开全部会话，可重复调用。
func (l *SocketListener) Close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	close(l.done)
	_ = l.ln.Close()
	if cur, err := os.Lstat(l.path); err == nil && os.SameFile(cur, l.file) {
		_ = os.Remove(l.path)
	}
	sessions := slices.Collect(maps.Keys(l.sessions))
	l.mu.Unlock()
	for _, ss := range sessions {
		_ = ss.Close()
	}
	l.wg.Wait()
}
