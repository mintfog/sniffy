// Copyright 2026 The mintfog Authors
// SPDX-License-Identifier: Apache-2.0
// Use of this source code is governed by an Apache 2.0
// license that can be found in the LICENSE file.

package flow

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"sync/atomic"
)

// 这些转换函数是 Flow 契约与 net/http 之间的桥,集中处理 MITM 改写 body 的正确性。
//
// 策略(v1,最简且正确):进入 Flow 时把 body 解码成 identity 字节;出站时一律
// 以 identity 重建——重算 Content-Length、删除 Content-Encoding 与逐跳头。
// 这样无论插件是否改了 body,客户端/上游收到的长度与编码都自洽。

const (
	metaReqEncoding  = "reqContentEncoding"
	metaRespEncoding = "respContentEncoding"
	// metaRequestPassthrough 标记请求体边读边发、不在 Flow 里，界面据此禁止编辑请求体。
	metaRequestPassthrough = "requestPassthrough"
)

// streamedBody 是边读边发的请求体：先放出缓冲上限内已读的前段，再接着读客户端连接。
// 它只挂在出站的 req.Body 上；会话里的 Request 只引用 progress，没转发完的前段不会随会话常驻。
type streamedBody struct {
	r        io.Reader
	src      io.Closer
	progress *bodyProgress
}

// bodyProgress 由转发 goroutine 写、会话展示与处理 goroutine 读。
type bodyProgress struct {
	declared int64 // 客户端声明的长度，未声明时为 -1
	n        atomic.Int64
}

func (b *streamedBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.progress.n.Add(int64(n))
	return n, err
}

func (b *streamedBody) Close() error { return b.src.Close() }

const maxBufferedBodyBytes int64 = 16 << 20

// BuildRequestFlow 从一个客户端 *http.Request 构造 Flow。
// 它会读尽并(按 Content-Encoding)解码请求体,然后用解码后的 body 重置 req.Body,
// 使调用方仍可正常转发。
//
// 传输正文或解压结果超过 16 MiB 时改为边读边发:req.Body 换成已读前段接回连接上剩余部分的线上字节,
// Flow.Request.Body 留空、BodyUnbuffered 置位,插件与规则只能改头部,已转发的字节数见 Request.BodyLen。
//
// 请求体读取失败时仍返回已填好的 Flow(便于调用方记录一条 errored 流),同时返回该错误:
// 此时 Flow.Request.Body 是截断的,调用方绝不能把它当完整请求转发上游 —— 否则会按截断
// 长度重算 Content-Length,让上游把残缺请求当成完整请求接受。
func BuildRequestFlow(req *http.Request, protocol string) (*Flow, error) {
	f := New(protocol)

	var raw []byte
	var readErr error
	if req.Body != nil {
		raw, readErr = io.ReadAll(io.LimitReader(req.Body, maxBufferedBodyBytes+1))
	}
	ce := req.Header.Get("Content-Encoding")
	var decoded []byte
	var was bool
	tooLarge := readErr == nil && int64(len(raw)) > maxBufferedBodyBytes
	if !tooLarge {
		var decErr error
		decoded, was, decErr = DecodeBodyLimit(raw, ce, maxBufferedBodyBytes)
		tooLarge = errors.Is(decErr, ErrBodyTooLarge)
	}

	f.Request = &Request{
		Method:   req.Method,
		URL:      req.URL.String(),
		Host:     req.Host,
		Path:     req.URL.Path,
		Proto:    req.Proto,
		Header:   FromHTTPHeader(req.Header),
		ClientIP: req.RemoteAddr,
	}
	// 读取侧抓到的原始头序列(顺序+大小写),供出站时按原样回放。h2/超大头时为空。
	if rawHdr, ok := RawHeadersFrom(req.Context()); ok {
		f.Request.RawHeaders = rawHdr
	}
	if tooLarge {
		progress := &bodyProgress{declared: req.ContentLength}
		req.Body = &streamedBody{r: io.MultiReader(bytes.NewReader(raw), req.Body), src: req.Body, progress: progress}
		f.Request.stream = progress
		f.Request.BodyUnbuffered = true
		f.Metadata[metaRequestPassthrough] = true
		return f, nil
	}

	if req.Body != nil {
		_ = req.Body.Close()
	}
	if was {
		f.Metadata[metaReqEncoding] = ce
	}
	// 复位 req.Body,内容为 identity 字节(供未修改时直接转发)。
	req.Body = io.NopCloser(bytes.NewReader(decoded))
	f.Request.Body = decoded
	// 记录请求体原始线缆形态:仅当客户端确实带了 Content-Encoding 时,出站可在 body
	// 未被改动的前提下按原样回放编码字节(保真),避免重编码成 identity 破坏 body 指纹。
	if ce != "" && len(raw) > 0 {
		f.Request.SetOriginalBody(raw, decoded, ce)
	}
	return f, readErr
}

// ApplyRequestToHTTP 把(可能被插件改过的)Flow.Request 写回 *http.Request,
// 以 identity 方式重建 body 并修正长度/编码头,供转发上游。
//
// 返回最终要发送的 *http.Request:当读取侧抓到了原始头序列(HTTP/1.x)时,会把
// 「最终线缆头序列」经 ctx 附在请求上,供保真转发器(internal/forward)按原样写线
// (顺序+大小写保真);其余情形(h2 入站、合成请求)退化为标准 net/http 行为。
// 因 ctx 的写入会复制 *http.Request,调用方必须改用返回的请求。
func ApplyRequestToHTTP(f *Flow, req *http.Request) *http.Request {
	r := f.Request
	if r == nil {
		return req
	}

	// 装入响应头收集器:保真转发器读到上游响应头时回填原始状态行/头序列,
	// 供 CaptureResponseToFlow 取用、写回客户端时保真(顺序+大小写+状态行)。
	req = req.WithContext(WithResponseCapture(req.Context(), &ResponseCapture{}))

	req.Method = r.Method
	// URL 可能被改写。
	if r.URL != "" && r.URL != req.URL.String() {
		if u, err := req.URL.Parse(r.URL); err == nil {
			req.URL = u
		}
	}

	// 重写 header。gRPC 要求请求携带 `TE: trailers`(h2 下 TE 唯一合法值),否则严格的
	// gRPC 源站会拒绝。TE 是逐跳头、会被 StripHopByHop 删除,故先探测再删后按需补回,
	// 避免破坏 gRPC-over-h2 的转发(Go 的 h2 客户端不会自行补 te)。
	wireEncoding := req.Header.Values("Content-Encoding")
	req.Header = ToHTTPHeader(r.Header)
	keepTETrailers := hasToken(req.Header.Values("TE"), "trailers")
	StripHopByHop(req.Header)
	if keepTETrailers {
		req.Header.Set("TE", "trailers")
	}
	req.Host = r.Host
	req.RequestURI = "" // 出站请求必须清空

	// 边读边发的正文原样出线：长度沿用客户端的 req.ContentLength，编码头不随插件改动，与正文字节保持一致。
	if r.stream != nil {
		req.Header.Del("Content-Encoding")
		if len(wireEncoding) > 0 {
			req.Header["Content-Encoding"] = wireEncoding
		}
		return withWireHeaders(req, r.RawHeaders)
	}

	// 出站 body 与 Content-Encoding:插件未改动 body 且客户端原带编码 → 按原样回放编码后的
	// 线缆字节并保留 Content-Encoding(保真);否则以 identity 重建并删除 Content-Encoding。
	body := r.Body
	if enc := r.OriginalEncodedBody(r.Body); enc != nil {
		body = enc
		req.Header.Set("Content-Encoding", r.origEncoding)
	} else {
		req.Header.Del("Content-Encoding")
	}

	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))

	// 探测客户端原始是否带过 Content-Length(决定出站是否合成这个头)。
	clientHadCL := false
	for _, kv := range r.RawHeaders {
		if textproto.CanonicalMIMEHeaderKey(kv[0]) == "Content-Length" {
			clientHadCL = true
			break
		}
	}

	// 仅在确有 body 或客户端原本就带 Content-Length 时才发送它:
	// 避免给无 body 的 GET 等凭空加上 Content-Length: 0 这类侵入。
	if len(body) > 0 || clientHadCL {
		req.Header.Set("Content-Length", itoa(len(body)))
	} else {
		req.Header.Del("Content-Length")
	}

	return withWireHeaders(req, r.RawHeaders)
}

// PassthroughRequest 整理一个不经插件、不记录的转发请求:只去掉逐跳头(gRPC 要的 TE: trailers 保留),请求体与
// Content-Length、Content-Encoding 原样沿用,本函数不读请求体(转发时怎么读见 forward.Transport.RoundTrip);
// 头部按读取侧抓到的原始顺序与大小写回放。
// 因 ctx 的写入会复制 *http.Request,调用方必须改用返回的请求。
func PassthroughRequest(req *http.Request) *http.Request {
	keepTETrailers := hasToken(req.Header.Values("TE"), "trailers")
	StripHopByHop(req.Header)
	if keepTETrailers {
		req.Header.Set("TE", "trailers")
	}
	req.RequestURI = ""
	raw, _ := RawHeadersFrom(req.Context())
	return withWireHeaders(req, raw)
}

// withWireHeaders 以 raw(读取侧抓到的原始头序列)的顺序与大小写为骨架回填 req 当前的头值,经 ctx 附给保真
// 转发器;raw 为空时退化为标准 net/http 行为。
func withWireHeaders(req *http.Request, raw [][2]string) *http.Request {
	if len(raw) > 0 {
		vals := cloneHTTPHeader(req.Header)
		if req.Host != "" {
			// http.ReadRequest 把 Host 从 Header 挪到 req.Host;回放时需补回到原始位置。
			vals["Host"] = []string{req.Host}
		}
		req = req.WithContext(WithOrderedHeaders(req.Context(), reconcileOrderedHeaders(raw, vals)))
	}

	// 回退路径忠实性:出站头里根本没有 UA 时,用空值哨兵阻止 net/http 注入
	// Go-http-client/1.1(置空键会让 Request.write 整行省略)。保真路径不读此哨兵。
	//
	// 判据必须是「最终 req.Header 里有没有」而不是「RawHeaders 里有没有」:
	//   - 构造器发一个零头部请求时 RawHeaders 为 nil(见 app.splitComposedHeaders),
	//     挂在 len(RawHeaders)>0 里的哨兵根本设不上,线上就凭空多一个 UA;
	//   - 反过来 ResendFlow 也不带 RawHeaders,但 Header map 里存着抓到的真实 UA,
	//     无条件设哨兵会把它抹掉。
	if len(req.Header.Values("User-Agent")) == 0 {
		req.Header["User-Agent"] = []string{""}
	}
	return req
}

// CaptureResponseToFlow 捕获并解码响应正文，传输字节与解压结果各最多缓冲 16 MiB。
// 超限时清空 Flow.Response.Body，恢复 resp.Body 的完整线上字节并返回 ErrBodyTooLarge，
// 调用方须改用透传；成功时用解码后的正文复位 resp.Body。
//
// 与 BuildRequestFlow 同构:读取失败时仍填好 Flow.Response(便于调用方记录一条 errored 流),
// 并把读错误交回。此时 Flow.Response.Body 是截断的 —— 调用方绝不能把这条 flow 记成
// completed,否则界面上就是一条「成功但响应体少了一截」的记录,而且无从分辨。
func CaptureResponseToFlow(f *Flow, resp *http.Response) error {
	return captureResponseToFlow(f, resp, maxBufferedBodyBytes, true)
}

// CaptureResponseToFlowLimit 读取并解码响应正文，最多保留 limit 个解码后的字节：超出时
// Flow.Response.Body 是解压后的前 limit 字节，返回包装了 ErrBodyTooLarge 的错误；limit <= 0 不设限。
//
// 线上字节最多整块缓冲 limit+1 个：压缩正文的传输大小约束不了解压后的大小，超出后接着从连接上
// 边读边解码。
func CaptureResponseToFlowLimit(f *Flow, resp *http.Response, limit int64) error {
	return captureResponseToFlow(f, resp, limit, false)
}

func captureResponseToFlow(f *Flow, resp *http.Response, limit int64, passthrough bool) error {
	var raw []byte
	var readErr error
	if resp.Body != nil {
		var source io.Reader = resp.Body
		if limit > 0 {
			source = io.LimitReader(source, limit+1)
		}
		raw, readErr = io.ReadAll(source)
	}
	ce := resp.Header.Get("Content-Encoding")
	wireOverLimit := limit > 0 && int64(len(raw)) > limit
	var decoded []byte
	var was bool
	var decErr error
	switch {
	case !wireOverLimit:
		decoded, was, decErr = DecodeBodyLimit(raw, ce, limit)
	case passthrough:
		decErr = ErrBodyTooLarge
	default:
		decoded, was, decErr = decodeOverLimit(raw, resp.Body, ce, limit)
	}
	if passthrough && errors.Is(decErr, ErrBodyTooLarge) {
		resp.Body = &responseReplayBody{prefix: bytes.NewReader(raw), source: resp.Body, readErr: readErr}
		f.Response = &Response{
			Status:     resp.StatusCode,
			StatusText: resp.Status,
			Header:     FromHTTPHeader(resp.Header),
		}
		return decErr
	}
	if resp.Body != nil {
		_ = resp.Body.Close()
	}
	if was {
		f.Metadata[metaRespEncoding] = ce
	}
	// 读错误先于解码错误:body 本身就没读全时,解码超限只是它的后果,原因得报最外层那个。
	if readErr == nil {
		readErr = decErr
	}
	resp.Body = io.NopCloser(bytes.NewReader(decoded))

	f.Response = &Response{
		Status:     resp.StatusCode,
		StatusText: resp.Status,
		Proto:      resp.Proto,
		Header:     FromHTTPHeader(resp.Header),
		Body:       decoded,
		// resp.Trailer 在 body 读尽后才被 net/http 填充;
		// 无尾部时为 nil,经 omitempty 省略。gRPC 的 grpc-status 即在此。
		Trailer: FromHTTPHeader(resp.Trailer),
		// 返回错误即 Body 不完整(读中断 / 解码失败 / 超限);在此统一标记,各调用方都会继续使用这份 Body。
		truncated: readErr != nil,
	}

	// 保真写回客户端所需:上游响应原始状态行/头序列(由转发器经 ctx 回填),
	// 以及原始编码体(供 body 未改动时原样回放)。回退 / h2 / mock 时收集器为空。
	if resp.Request != nil {
		if rc, ok := ResponseCaptureFrom(resp.Request.Context()); ok && len(rc.Headers) > 0 {
			f.Response.RawHeaders = rc.Headers
			f.Response.SetOriginalHead(rc.StatusLine)
			// 只登记读全、且完整解出的线上字节:OriginalEncodedBody 只比对解码后的字节,截断的正文或
			// 只读了一截的线上字节登记进去,body 未改动时回放出的压缩字节就与正文对不上。
			if ce != "" && len(raw) > 0 && readErr == nil && !wireOverLimit {
				f.Response.SetOriginalBody(raw, decoded, ce)
			}
		}
	}
	return readErr
}

// decodeOverLimit 解码线上字节已超过 limit 的正文：已读的 raw 与连接上剩余的字节接着解码，保留
// 解压后的前 limit 字节。解压结果仍在上限内（不可压缩的数据加上格式开销）时返回完整正文；编码
// 无法识别或数据无效时按原始字节截取；读连接出错时返回已解出的部分与该错误。
func decodeOverLimit(raw []byte, rest io.Reader, ce string, limit int64) ([]byte, bool, error) {
	newReader := decoderFor(ce, limit)
	if newReader == nil {
		return raw[:limit], false, ErrBodyTooLarge
	}
	src := &errorRecorder{r: io.MultiReader(bytes.NewReader(raw), rest)}
	decoded, ok, err := decodeReader(src, limit, newReader)
	if src.err != nil {
		return decoded, true, src.err
	}
	if !ok {
		return raw[:limit], false, ErrBodyTooLarge
	}
	return decoded, true, err
}

// errorRecorder 记下底层读取的第一个非 EOF 错误，用来区分连接中断与解码失败。
type errorRecorder struct {
	r   io.Reader
	err error
}

func (e *errorRecorder) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF && e.err == nil {
		e.err = err
	}
	return n, err
}

// responseReplayBody 先回放探测上限时已读的字节与同次读取遇到的错误，再接着读上游：上游不会再报
// 一次那个错误。
type responseReplayBody struct {
	prefix  *bytes.Reader
	source  io.ReadCloser
	readErr error
}

func (b *responseReplayBody) Read(p []byte) (int, error) {
	if b.prefix != nil {
		n, _ := b.prefix.Read(p)
		// 前缀发完即释放：没有 Content-Length 的长响应要转发很久，不能让最多 16 MiB 的缓冲陪到结束。
		if b.prefix.Len() == 0 {
			b.prefix = nil
		}
		if n > 0 {
			return n, nil
		}
	}
	if b.readErr != nil {
		return 0, b.readErr
	}
	return b.source.Read(p)
}

func (b *responseReplayBody) Close() error { return b.source.Close() }

// BuildHTTPResponse 从 Flow.Response 构造一个可写回客户端的 *http.Response。
// 用于正常转发(应用插件修改)与 mock(无上游)两种场景,均以 identity 重建。
func BuildHTTPResponse(f *Flow, req *http.Request) *http.Response {
	r := f.Response
	if r == nil {
		r = &Response{Status: http.StatusOK, Header: map[string][]string{}}
	}
	header := ToHTTPHeader(r.Header)
	StripHopByHop(header)

	body := r.Body
	// HEAD 的 Content-Length / Content-Encoding 描述对应 GET 的资源，无正文可重算，沿用已声明的值。
	head := req != nil && req.Method == http.MethodHead && len(body) == 0
	if !head {
		header.Del("Content-Encoding")
	}
	length := r.wireContentLength(header, len(body))
	if n, err := strconv.ParseInt(strings.TrimSpace(header.Get("Content-Length")), 10, 64); head && err == nil && n > 0 {
		length = n
	}
	header.Set("Content-Length", strconv.FormatInt(length, 10))

	status := r.Status
	if status == 0 {
		status = http.StatusOK
	}
	statusText := r.StatusText
	if statusText == "" {
		statusText = http.StatusText(status)
	}

	return &http.Response{
		Status:        statusText,
		StatusCode:    status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: length,
		Request:       req,
	}
}

// wireContentLength 返回写回客户端时该宣告的 Content-Length。
//
// 正常响应据实际 body 长度重算(见文件头的 identity 策略);截断的响应改为沿用上游宣告的
// 长度,写出的字节比它少,客户端于是按短读报错 —— 这正是「不能把半截 body 发成一份自洽的
// 完整响应」的落点。上游没宣告(chunked / h2)或宣告得比手上的字节还短时仍按实际长度:
// 后者会让客户端提前截断读取,比察觉不到截断更糟。
func (r *Response) wireContentLength(header http.Header, bodyLen int) int64 {
	if r.truncated {
		if n, err := strconv.ParseInt(header.Get("Content-Length"), 10, 64); err == nil && n > int64(bodyLen) {
			return n
		}
	}
	return int64(bodyLen)
}

// WriteResponse 把 Flow.Response 写回客户端 w。
// 当转发器捕获到上游响应的原始头序列(HTTP/1.x)时,按原始状态行/顺序/大小写/编码逐字回放
// (响应保真);否则退化为标准 *http.Response.Write(identity 重建 + 字母序规范化头)。
// req 用于判定 HEAD 等无体响应。
func WriteResponse(w io.Writer, f *Flow, req *http.Request) error {
	method := ""
	if req != nil {
		method = req.Method
	}
	if r := f.Response; r != nil && len(r.RawHeaders) > 0 {
		err := writeFaithfulResponse(w, r, method)
		if !errors.Is(err, errUnsafeWireHeaders) {
			return err
		}
		// 头里带 CR/LF 时逐字回放会拼出额外的头(响应拆分)。退回标准 Write:
		// net/http 会把换行折成空格,保真在这里让位于报文完整 —— 此时还什么都没写出去。
	}
	return BuildHTTPResponse(f, req).Write(w)
}

// errUnsafeWireHeaders 表示这份响应头不能逐字回放,由 WriteResponse 转标准路径。
var errUnsafeWireHeaders = errors.New("flow: 响应头含 CR/LF/NUL,放弃逐字回放")

// writeFaithfulResponse 按上游原始状态行/头序列/大小写写回响应。
// 帧头(Content-Encoding / Content-Length / Transfer-Encoding)据实际 body 自洽化:
// body 未改动且原带编码 → 原样回放编码字节并保留 Content-Encoding;否则 identity 重建。
// 逐跳头(Connection / Transfer-Encoding 等)按代理语义剔除。
func writeFaithfulResponse(w io.Writer, r *Response, method string) error {
	body := r.Body
	keepCE := false
	if enc := r.OriginalEncodedBody(r.Body); enc != nil {
		body = enc
		keepCE = true
	}

	vals := ToHTTPHeader(r.Header)
	StripHopByHop(vals) // 去 Connection / Transfer-Encoding / Keep-Alive 等逐跳头
	if keepCE {
		vals.Set("Content-Encoding", r.origEncoding)
	} else {
		vals.Del("Content-Encoding")
	}

	code := r.Status
	if code == 0 {
		code = http.StatusOK
	}
	bodyless := bodylessResponse(code, method)
	if bodyless {
		// 无体响应(HEAD / 204 / 304 / 1xx):不写 body,Content-Length 沿用上游原值(若有)。
		// 但仅限状态码没被改过时:把一个 200 改成 204 之后再宣告上游那份长度,客户端会
		// 一直等一份永远不会来的 body。
		if cl := rawHeaderValue(r.RawHeaders, "Content-Length"); cl != "" && statusCodeOf(r.origStatusLine) == code {
			vals.Set("Content-Length", cl)
		} else {
			vals.Del("Content-Length")
		}
	} else {
		vals.Set("Content-Length", strconv.FormatInt(r.wireContentLength(vals, len(body)), 10))
	}

	ordered := reconcileOrderedHeaders(r.RawHeaders, vals)
	if ValidateHeaderPairs(ordered) != nil {
		return errUnsafeWireHeaders
	}

	var head bytes.Buffer
	head.WriteString(responseStatusLine(r, code))
	head.WriteString("\r\n")
	for _, kv := range ordered {
		head.WriteString(kv[0])
		head.WriteString(": ")
		head.WriteString(kv[1])
		head.WriteString("\r\n")
	}
	head.WriteString("\r\n")
	if _, err := w.Write(head.Bytes()); err != nil {
		return err
	}
	if !bodyless && len(body) > 0 {
		if _, err := w.Write(body); err != nil {
			return err
		}
	}
	return nil
}

// responseStatusLine 生成写回客户端的状态行:状态码未被改动时逐字回放上游原始状态行,
// 否则以上游协议版本重建 "<proto> <code> <reason>"。
func responseStatusLine(r *Response, code int) string {
	reason := strings.TrimSpace(strings.TrimPrefix(r.StatusText, strconv.Itoa(code)))
	// 逐字回放原始状态行的前提是状态码与原因短语都没被改过。只比状态码不够:
	// 断点可以单独改原因短语(200 OK → 200 Totally Fine),那时回放原件等于把编辑吃掉。
	if r.origStatusLine != "" && statusCodeOf(r.origStatusLine) == code && reasonOf(r.origStatusLine) == reason {
		return r.origStatusLine
	}
	proto := protoOf(r.origStatusLine)
	if proto == "" {
		proto = "HTTP/1.1"
	}
	if reason == "" {
		reason = http.StatusText(code)
	}
	return proto + " " + strconv.Itoa(code) + " " + reason
}

// reasonOf 取状态行里的原因短语(第三个 token 起);没有则返回空串。
func reasonOf(statusLine string) string {
	parts := strings.SplitN(statusLine, " ", 3)
	if len(parts) < 3 {
		return ""
	}
	return strings.TrimSpace(parts[2])
}

// bodylessResponse 报告该响应按 RFC 不应携带 body(故不写 body、不据 body 重算长度)。
func bodylessResponse(status int, method string) bool {
	return method == http.MethodHead || status == http.StatusNoContent ||
		status == http.StatusNotModified || (status >= 100 && status < 200)
}

// rawHeaderValue 返回 raw 中首个匹配(规范名)的头值;无则空串。
func rawHeaderValue(raw [][2]string, name string) string {
	want := textproto.CanonicalMIMEHeaderKey(name)
	for _, kv := range raw {
		if textproto.CanonicalMIMEHeaderKey(kv[0]) == want {
			return kv[1]
		}
	}
	return ""
}

// protoOf 取状态行的协议版本(首个 token),如 "HTTP/1.1"。
func protoOf(statusLine string) string {
	if i := strings.IndexByte(statusLine, ' '); i > 0 {
		return statusLine[:i]
	}
	return ""
}

// StatusLineCode 取状态行里的状态码,取不到返回 0。
// 供保真写线的调用方判断「手里这行原始状态行还配不配得上当前的 Status」——
// 断点可以改状态码,而原始状态行是上游给的,两者对不上就不能再逐字回放。
func StatusLineCode(statusLine string) int { return statusCodeOf(statusLine) }

// statusCodeOf 取状态行的状态码(第二个 token);解析失败返回 0。
func statusCodeOf(statusLine string) int {
	parts := strings.SplitN(statusLine, " ", 3)
	if len(parts) < 2 {
		return 0
	}
	n, err := strconv.Atoi(parts[1])
	if err != nil {
		return 0
	}
	return n
}

// itoa 避免为单处转换引入 strconv。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
