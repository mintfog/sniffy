// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package outboundtls

import (
	"context"
	"crypto/tls"
	"sync/atomic"
)

type certRequestKey struct{}

// WithCertificateRequestProbe 让 ctx 上发出的请求记下源站在 TLS 握手中是否索要了客户端证书，
// 结果由 CertificateRequested 读取。握手所用的配置须经 ReportCertificateRequests。
func WithCertificateRequestProbe(ctx context.Context) context.Context {
	return context.WithValue(ctx, certRequestKey{}, new(atomic.Bool))
}

// CertificateRequested 报告 ctx 上的请求所做的 TLS 握手是否被源站索要过客户端证书。
func CertificateRequested(ctx context.Context) bool {
	seen, _ := ctx.Value(certRequestKey{}).(*atomic.Bool)
	return seen != nil && seen.Load()
}

// ReportCertificateRequests 让 cfg 的握手在源站索要客户端证书时记到握手 ctx 上的探针，
// 出示的仍是空证书。cfg 不能自带客户端证书：GetClientCertificate 优先于 Certificates。
func ReportCertificateRequests(cfg *tls.Config) *tls.Config {
	cfg.GetClientCertificate = func(cri *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		if seen, _ := cri.Context().Value(certRequestKey{}).(*atomic.Bool); seen != nil {
			seen.Store(true)
		}
		return &tls.Certificate{}, nil
	}
	return cfg
}
