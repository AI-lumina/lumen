package update

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	StepDownload        = "download"
	StepRetry           = "retry"
	StepVerify          = "verify"
	StepUnpack          = "unpack"
	maxExtractedExeSize = 256 << 20
)

var (
	stallAfter = 30 * time.Second
	retryWaits = []time.Duration{
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		30 * time.Second,
	}
	errStalled = errors.New("下载长时间无响应")
)

type (
	progressKey struct{}
	stepKey     struct{}
)

// WithProgress 在 ctx 中注册下载进度回调（done 为已完成字节，total 为总字节数，未知时 <= 0）。
func WithProgress(ctx context.Context, fn func(done, total int64)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, fn)
}

func progressOf(ctx context.Context) func(done, total int64) {
	if ctx == nil {
		return nil
	}
	fn, _ := ctx.Value(progressKey{}).(func(done, total int64))
	return fn
}

// WithStep 在 ctx 中注册更新阶段回调。
func WithStep(ctx context.Context, fn func(step string)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, stepKey{}, fn)
}

func emitStep(ctx context.Context, step string) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(stepKey{}).(func(string)); ok && fn != nil {
		fn(step)
	}
}

// NetError 表示下载过程中遇到的网络/传输/临时服务端错误，可触发重试。
type NetError struct {
	File string
	Err  error
}

func (e *NetError) Error() string {
	if e == nil {
		return ""
	}
	switch {
	case e.File != "" && e.Err != nil:
		return fmt.Sprintf("下载 %s 失败：%v", e.File, e.Err)
	case e.Err != nil:
		return "下载失败：" + e.Err.Error()
	case e.File != "":
		return fmt.Sprintf("下载 %s 失败", e.File)
	default:
		return "下载失败"
	}
}

func (e *NetError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Network 报告 err 是否属于网络层错误（*NetError）。
func Network(err error) bool {
	var ne *NetError
	return errors.As(err, &ne) && ne != nil
}

// saidError 携带直接面向用户的中文提示，同时保留底层错误以便 errors.Is/As 判断。
type saidError struct {
	said string
	err  error
}

func (e *saidError) Error() string {
	if e == nil {
		return ""
	}
	if e.said != "" {
		return e.said
	}
	if e.err != nil {
		return e.err.Error()
	}
	return ""
}

func (e *saidError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// localIOError 标记本地磁盘读写错误，不当作网络错误也不触发重试或切换路线。
type localIOError struct {
	err error
}

func (e *localIOError) Error() string {
	if e == nil || e.err == nil {
		return ""
	}
	return e.err.Error()
}

func (e *localIOError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func isLocalError(err error) bool {
	var le *localIOError
	var se *saidError
	return errors.As(err, &le) || errors.As(err, &se)
}

// redactedError 包装脱敏后的错误展示文本，同时保留底层错误链供 errors.Is/As 穿透。
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string {
	if e == nil {
		return ""
	}
	return e.msg
}

func (e *redactedError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

func sanitizeString(s string, secrets ...string) string {
	for _, raw := range secrets {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		redacted := RedactProxy(raw)
		if redacted == raw {
			continue
		}
		s = strings.ReplaceAll(s, raw, redacted)
		rawTrim := strings.TrimRight(raw, "/")
		redactedTrim := strings.TrimRight(redacted, "/")
		if rawTrim != "" && rawTrim != redactedTrim {
			s = strings.ReplaceAll(s, rawTrim, redactedTrim)
		}
		if u, err := url.Parse(raw); err == nil && u.User != nil {
			if userInfo := u.User.String(); userInfo != "" {
				s = strings.ReplaceAll(s, userInfo+"@", "***@")
			}
			if pass, ok := u.User.Password(); ok && pass != "" {
				s = strings.ReplaceAll(s, u.User.Username()+":"+pass+"@", "***@")
			}
		}
	}
	return s
}

func sanitizeErr(ctx context.Context, mirror string, err error) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	clean := sanitizeString(orig, ProxyOfContext(ctx), mirror)
	if clean == orig {
		return err
	}
	return &redactedError{msg: clean, err: err}
}

type stallWatch struct {
	start   time.Time
	timeout time.Duration
	cancel  context.CancelCauseFunc
	last    atomic.Int64 // 相对 start 的纳秒偏移

	mu      sync.Mutex
	stopped bool
	timer   *time.Timer
}

func newStallWatch(timeout time.Duration, cancel context.CancelCauseFunc) *stallWatch {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	w := &stallWatch{
		start:   time.Now(),
		timeout: timeout,
		cancel:  cancel,
	}
	w.mu.Lock()
	w.timer = time.AfterFunc(timeout, w.onFire)
	w.mu.Unlock()
	return w
}

func (w *stallWatch) touch() {
	w.last.Store(int64(time.Since(w.start)))
}

func (w *stallWatch) onFire() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	elapsed := time.Since(w.start) - time.Duration(w.last.Load())
	if elapsed < w.timeout {
		rem := w.timeout - elapsed
		if rem <= 0 {
			rem = time.Millisecond
		}
		w.timer.Reset(rem)
		return
	}
	w.stopped = true
	w.cancel(errStalled)
}

func (w *stallWatch) stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.stopped {
		return
	}
	w.stopped = true
	if w.timer != nil {
		w.timer.Stop()
	}
}

func clearDownloadFile(filePath string) error {
	err := os.Remove(filePath)
	if err == nil || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if heldOpen(err) {
		return &saidError{
			said: fmt.Sprintf("无法清理旧下载文件 %s：文件正被杀毒软件或其他程序占用，请稍后重试", filepath.Base(filePath)),
			err:  err,
		}
	}
	return &localIOError{err: err}
}

type downloadRoute struct {
	url    string
	mirror string
	api    bool
}

func downloadFile(ctx context.Context, a Asset, dstPath string) error {
	wantSHA := strings.ToLower(strings.TrimSpace(a.SHA256))
	fileName := a.Name
	if fileName == "" {
		fileName = filepath.Base(dstPath)
	}
	if !validSHA256(wantSHA) {
		return fmt.Errorf("资产 %s 缺少合法 SHA-256 校验值", fileName)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	a.SHA256 = wantSHA
	if a.Name == "" {
		a.Name = fileName
	}

	if err := clearDownloadFile(dstPath); err != nil {
		return err
	}

	var routes []downloadRoute
	mirror := MirrorOfContext(ctx)
	if mirror != "" {
		if mURL := mirrored(mirror, a.URL); mURL != a.URL {
			routes = append(routes, downloadRoute{url: mURL, mirror: mirror})
		}
	}
	routes = append(routes, downloadRoute{url: a.URL})
	if apiURL := strings.TrimSpace(a.API); apiURL != "" && apiURL != a.URL {
		routes = append(routes, downloadRoute{url: apiURL, api: true})
	}

	client := fileClient()
	var lastErr error
	for i, rt := range routes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if i > 0 {
			if err := clearDownloadFile(dstPath); err != nil {
				return err
			}
		}
		routeCtx := ctx
		if rt.api {
			routeCtx = withAPIRoute(routeCtx)
		}
		err := downloadWithRetry(routeCtx, client, rt.url, a, dstPath, rt.mirror)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if isLocalError(err) {
			return err
		}
		if lastErr != nil {
			lastErr = fmt.Errorf("%w；回退路线失败：%w", lastErr, err)
		} else {
			lastErr = err
		}
	}
	return sanitizeErr(ctx, mirror, lastErr)
}

func downloadWithRetry(ctx context.Context, client *http.Client, rawURL string, a Asset, dstPath, mirror string) error {
	var lastErr error
	maxAttempts := 1 + len(retryWaits)
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attemptCtx := ctx
		if attempt > 0 {
			emitStep(ctx, StepRetry)
			timer := time.NewTimer(retryWaits[attempt-1])
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
			attemptCtx = withHTTP1(attemptCtx)
		}
		emitStep(ctx, StepDownload)
		err := fetchOnce(attemptCtx, client, rawURL, a, dstPath, mirror)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		lastErr = err
		if !Network(err) {
			break
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if lastErr != nil && mirror != "" && MirrorOf(lastErr) == "" && !isLocalError(lastErr) {
		return wrapMirrorIf(ctx, mirror, lastErr)
	}
	return sanitizeErr(ctx, mirror, lastErr)
}

type progressReader struct {
	r      io.Reader
	done   int64
	total  int64
	onRead func()
	onProg func(done, total int64)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.done += int64(n)
		if p.onRead != nil {
			p.onRead()
		}
		if p.onProg != nil {
			p.onProg(p.done, p.total)
		}
	}
	return n, err
}

func fetchOnce(ctx context.Context, client *http.Client, rawURL string, a Asset, dstPath, mirror string) error {
	fileName := a.Name
	if fileName == "" {
		fileName = filepath.Base(dstPath)
	}
	wantSHA := strings.ToLower(strings.TrimSpace(a.SHA256))

	var have int64
	if info, err := os.Stat(dstPath); err == nil {
		have = info.Size()
	}
	if a.Size > 0 && have >= a.Size {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		emitStep(ctx, StepVerify)
		gotSHA := fileSHA256(dstPath)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if strings.EqualFold(gotSHA, wantSHA) {
			if cb := progressOf(ctx); cb != nil {
				cb(have, a.Size)
			}
			return nil
		}
		if err := clearDownloadFile(dstPath); err != nil {
			return err
		}
		have = 0
	}

	for restarted := false; ; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err, restart := fetchAttempt(ctx, client, rawURL, fileName, a, dstPath, mirror, have, restarted)
		if restart {
			if cerr := clearDownloadFile(dstPath); cerr != nil {
				return cerr
			}
			have = 0
			restarted = true
			continue
		}
		return err
	}
}

func fetchAttempt(
	ctx context.Context,
	client *http.Client,
	rawURL, fileName string,
	a Asset,
	dstPath, mirror string,
	have int64,
	restarted bool,
) (err error, restartWhole bool) {
	if ctx.Err() != nil {
		return ctx.Err(), false
	}
	reqCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return sanitizeErr(ctx, mirror, err), false
	}
	req.Header.Set("User-Agent", "lumen-updater")
	if onAPIRoute(ctx) {
		req.Header.Set("Accept", "application/octet-stream")
	}
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}

	stall := newStallWatch(stallAfter, cancel)
	defer stall.stop()

	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err(), false
		}
		if errors.Is(context.Cause(reqCtx), errStalled) {
			return &NetError{File: fileName, Err: errStalled}, false
		}
		return &NetError{File: fileName, Err: sanitizeErr(ctx, mirror, err)}, false
	}
	defer res.Body.Close()
	stall.touch()

	if ctx.Err() != nil {
		return ctx.Err(), false
	}

	var appendMode bool
	var total int64

	switch res.StatusCode {
	case http.StatusRequestedRangeNotSatisfiable:
		if ctx.Err() != nil {
			return ctx.Err(), false
		}
		if have > 0 && !restarted {
			return nil, true
		}
		return wrapMirrorIf(ctx, mirror, fmt.Errorf("下载 %s 失败：服务器返回 %s", fileName, res.Status)), false

	case http.StatusPartialContent:
		wantPrefix := fmt.Sprintf("bytes %d-", have)
		cr := strings.TrimSpace(res.Header.Get("Content-Range"))
		if have <= 0 || !strings.HasPrefix(cr, wantPrefix) {
			if ctx.Err() != nil {
				return ctx.Err(), false
			}
			if !restarted {
				return nil, true
			}
			return wrapMirrorIf(ctx, mirror, fmt.Errorf("下载 %s 失败：服务器返回异常的 Content-Range %q", fileName, cr)), false
		}
		appendMode = true
		total = a.Size
		if total <= 0 {
			total = parseContentRangeTotal(cr)
		}
		if total <= 0 && res.ContentLength >= 0 {
			total = have + res.ContentLength
		}

	case http.StatusOK:
		have = 0
		appendMode = false
		if res.ContentLength > 0 {
			total = res.ContentLength
		} else {
			total = a.Size
		}

	case http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		if ctx.Err() != nil {
			return ctx.Err(), false
		}
		return &NetError{File: fileName, Err: fmt.Errorf("服务器返回 %s", res.Status)}, false

	default:
		if ctx.Err() != nil {
			return ctx.Err(), false
		}
		return wrapMirrorIf(ctx, mirror, fmt.Errorf("下载 %s 失败：服务器返回 %s", fileName, res.Status)), false
	}

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return &localIOError{err: fmt.Errorf("创建下载目录失败：%w", err)}, false
	}

	flags := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendMode {
		flags = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(dstPath, flags, 0o644)
	if err != nil {
		if heldOpen(err) {
			return &saidError{
				said: fmt.Sprintf("无法写入下载文件 %s：文件正被杀毒软件或其他程序占用，请稍后重试", filepath.Base(dstPath)),
				err:  err,
			}, false
		}
		return &localIOError{err: fmt.Errorf("打开下载文件失败：%w", err)}, false
	}

	pr := &progressReader{
		r:      res.Body,
		done:   have,
		total:  total,
		onRead: stall.touch,
		onProg: progressOf(ctx),
	}

	buf := make([]byte, 32*1024)
	for {
		nr, rerr := pr.Read(buf)
		if nr > 0 {
			nw, werr := f.Write(buf[:nr])
			if werr != nil {
				_ = f.Close()
				return &localIOError{err: fmt.Errorf("写入下载文件失败：%w", werr)}, false
			}
			if nw != nr {
				_ = f.Close()
				return &localIOError{err: fmt.Errorf("写入下载文件失败：%w", io.ErrShortWrite)}, false
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				stall.stop()
				break
			}
			_ = f.Close()
			if ctx.Err() != nil {
				return ctx.Err(), false
			}
			if errors.Is(context.Cause(reqCtx), errStalled) {
				return &NetError{File: fileName, Err: errStalled}, false
			}
			return &NetError{File: fileName, Err: sanitizeErr(ctx, mirror, rerr)}, false
		}
	}

	if err := f.Close(); err != nil {
		return &localIOError{err: fmt.Errorf("关闭下载文件失败：%w", err)}, false
	}

	if ctx.Err() != nil {
		return ctx.Err(), false
	}

	// 未定长响应流提前断开且未达到声明大小时，保留半截文件交由重试续传。
	if res.ContentLength < 0 && a.Size > 0 && pr.done < a.Size {
		return &NetError{File: fileName, Err: io.ErrUnexpectedEOF}, false
	}

	emitStep(ctx, StepVerify)
	if ctx.Err() != nil {
		return ctx.Err(), false
	}
	gotSHA := fileSHA256(dstPath)
	if ctx.Err() != nil {
		return ctx.Err(), false
	}
	wantSHA := strings.ToLower(strings.TrimSpace(a.SHA256))
	if !strings.EqualFold(gotSHA, wantSHA) {
		_ = os.Remove(dstPath)
		return wrapMirrorIf(ctx, mirror, fmt.Errorf("文件 %s SHA-256 校验失败：期望 %s，实际 %s", fileName, wantSHA, gotSHA)), false
	}
	return nil, false
}

func wrapMirrorIf(ctx context.Context, mirror string, err error) error {
	if mirror == "" || err == nil {
		return sanitizeErr(ctx, mirror, err)
	}
	return &MirrorError{
		Mirror: RedactProxy(mirror),
		Err:    sanitizeErr(ctx, mirror, err),
	}
}

func parseContentRangeTotal(cr string) int64 {
	_, rest, ok := strings.Cut(cr, "/")
	if !ok {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(rest), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func fileSHA256(filePath string) string {
	f, err := os.Open(filePath)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func isSafeZipEntryPath(name string) bool {
	if name == "" {
		return false
	}
	normalized := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return false
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return false
	}
	if strings.Contains(normalized, "..") {
		return false
	}
	return true
}

func extractExeFromZip(zipPath, wantName, dstPath string) error {
	wantName = strings.TrimSpace(wantName)
	if wantName == "" || wantName == "." || wantName == ".." || strings.ContainsAny(wantName, `/\`) {
		return fmt.Errorf("非法的目标文件名 %q", wantName)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开压缩包失败：%w", err)
	}
	defer zr.Close()

	var target *zip.File
	for _, f := range zr.File {
		if !isSafeZipEntryPath(f.Name) {
			return fmt.Errorf("压缩包包含非法路径 %q", f.Name)
		}
		normalized := strings.ReplaceAll(f.Name, "\\", "/")
		if f.FileInfo().IsDir() || strings.HasSuffix(normalized, "/") {
			continue
		}
		if !f.Mode().IsRegular() {
			continue
		}
		if target == nil && strings.EqualFold(path.Base(normalized), wantName) {
			target = f
		}
	}

	if target == nil {
		return fmt.Errorf("压缩包中未找到 %s", wantName)
	}
	if target.UncompressedSize64 > maxExtractedExeSize {
		return fmt.Errorf("解压 %s 超过大小上限（%d MiB）", wantName, maxExtractedExeSize>>20)
	}

	rc, err := target.Open()
	if err != nil {
		return fmt.Errorf("读取压缩包条目 %s 失败：%w", target.Name, err)
	}
	defer rc.Close()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return fmt.Errorf("创建解压目录失败：%w", err)
	}

	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		if heldOpen(err) {
			return &saidError{
				said: fmt.Sprintf("无法写入解压文件 %s：文件正被杀毒软件或其他程序占用，请稍后重试", filepath.Base(dstPath)),
				err:  err,
			}
		}
		return fmt.Errorf("创建解压文件失败：%w", err)
	}

	n, copyErr := io.Copy(out, io.LimitReader(rc, maxExtractedExeSize+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("解压 %s 失败：%w", wantName, copyErr)
	}
	if n > maxExtractedExeSize {
		_ = os.Remove(dstPath)
		return fmt.Errorf("解压 %s 超过大小上限（%d MiB）", wantName, maxExtractedExeSize>>20)
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("写入 %s 失败：%w", wantName, closeErr)
	}
	return nil
}
