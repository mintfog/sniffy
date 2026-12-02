// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package outboundtls

import (
	"context"
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestCertificateRequestProbe：经 net/http 拨号握手时，探针如实记下源站是否索要了客户端证书。
func TestCertificateRequestProbe(t *testing.T) {
	for _, tc := range []struct {
		name      string
		auth      tls.ClientAuthType
		version   uint16
		requested bool
	}{
		{name: "不索要", auth: tls.NoClientCert, version: tls.VersionTLS13},
		{name: "可选索要", auth: tls.RequestClientCert, version: tls.VersionTLS13, requested: true},
		{name: "TLS 1.3 必须出示", auth: tls.RequireAnyClientCert, version: tls.VersionTLS13, requested: true},
		{name: "TLS 1.2 必须出示", auth: tls.RequireAnyClientCert, version: tls.VersionTLS12, requested: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			origin.TLS = &tls.Config{ClientAuth: tc.auth, MinVersion: tc.version, MaxVersion: tc.version}
			origin.StartTLS()
			defer origin.Close()
			tr := &http.Transport{TLSClientConfig: ReportCertificateRequests(&tls.Config{InsecureSkipVerify: true})}
			defer tr.CloseIdleConnections()

			ctx := WithCertificateRequestProbe(context.Background())
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, origin.URL, nil)
			if resp, err := tr.RoundTrip(req); err == nil {
				_ = resp.Body.Close()
			}
			if got := CertificateRequested(ctx); got != tc.requested {
				t.Fatalf("CertificateRequested = %v，期望 %v", got, tc.requested)
			}
		})
	}
}

// TestCertificateRequestWithoutProbe：ctx 没有探针时，被索要证书的握手照常完成。
func TestCertificateRequestWithoutProbe(t *testing.T) {
	origin := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	origin.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	origin.StartTLS()
	defer origin.Close()
	tr := &http.Transport{TLSClientConfig: ReportCertificateRequests(&tls.Config{InsecureSkipVerify: true})}
	defer tr.CloseIdleConnections()

	resp, err := (&http.Client{Transport: tr}).Get(origin.URL)
	if err != nil {
		t.Fatalf("请求: %v", err)
	}
	_ = resp.Body.Close()
}
