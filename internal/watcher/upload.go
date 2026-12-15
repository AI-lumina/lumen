package watcher

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"lumen/internal/transcript"
)

const (
	// uploadTimeout 是上传请求的基础超时，也是 blob HEAD 探测的超时；
	// 上传的实际超时按请求体体积放宽，见 uploadTimeoutFor。
	uploadTimeout = 10 * time.Second
	// maxUploadTimeout 是按体积放宽后的上限。
	maxUploadTimeout = 120 * time.Second
	// uploadTimeoutFreeBytes 以内的体积不额外加时。
	uploadTimeoutFreeBytes = 5 << 20
)

// UploadResult 是 /api/ingest 的响应体（三态幂等：created/updated/unchanged）。
type UploadResult struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

// uploadTimeoutFor 按请求体体积给出上传超时：基础 uploadTimeout，超过
// uploadTimeoutFreeBytes 的部分每 MB 加 1s，封顶 maxUploadTimeout。
// 小请求与原先的固定 10s 一致；大体积（zcode 会话映射后可达 ~23MB）在较慢
// 链路上不再因固定超时而永远传不上去。
func uploadTimeoutFor(bodyBytes int) time.Duration {
	d := uploadTimeout
	if over := bodyBytes - uploadTimeoutFreeBytes; over > 0 {
		d += time.Duration(over>>20) * time.Second
	}
	if d > maxUploadTimeout {
		d = maxUploadTimeout
	}
	return d
}

// Upload 把 UnifiedTranscript 以 multipart POST 到服务端 /api/ingest：
// sha256 字段 = transcript JSON 的 sha256（服务端校验一致性），
// unifiedTranscript 字段 = JSON 字符串，blob:<sha> 文件字段 = 内容寻址字节。
// 上传前对每个 blob 做 HEAD /api/blobs/<sha> 探测，服务端已有的跳过（去重）。
// tr.Git.Repo 为空时按 tr.Cwd 的 .git/config origin 归一化填充（无 git/origin
// 保持私有会话语义）。超时按请求体体积放宽（uploadTimeoutFor）；Bearer 认证。
func Upload(ctx context.Context, serverURL, token string, tr *transcript.UnifiedTranscript, blobs map[string][]byte) (UploadResult, error) {
	fillGitRepo(tr)
	blobs = filterExistingBlobs(ctx, serverURL, token, blobs)

	body, err := json.Marshal(tr)
	if err != nil {
		return UploadResult{}, fmt.Errorf("marshal transcript: %w", err)
	}
	sum := sha256.Sum256(body)
	shaHex := hex.EncodeToString(sum[:])

	// mediaTypes：transcript 里引用的 sha → mediaType（服务端按 part CT 归一化入库，
	// 丢失会导致 blob 回放成 attachment 而非内联图片）。
	mediaTypes := map[string]string{}
	for _, msg := range tr.Messages {
		for _, img := range msg.Images {
			mediaTypes[strings.ToLower(img.Sha256)] = img.MediaType
		}
	}

	// 用 io.MultiReader 零拷贝拼装 multipart 请求体：不再将几十 MB 的 transcript body
	// 和全部 blobs 二次拷贝进 bytes.Buffer，上传期峰值内存直接降低 ~50%。
	boundary := multipart.NewWriter(io.Discard).Boundary()
	var parts []io.Reader
	var totalLen int64
	addBytes := func(b []byte) {
		parts = append(parts, bytes.NewReader(b))
		totalLen += int64(len(b))
	}
	addStr := func(s string) {
		parts = append(parts, strings.NewReader(s))
		totalLen += int64(len(s))
	}

	addStr("--" + boundary + "\r\nContent-Disposition: form-data; name=\"sha256\"\r\n\r\n" + shaHex + "\r\n")
	addStr("--" + boundary + "\r\nContent-Disposition: form-data; name=\"unifiedTranscript\"\r\n\r\n")
	addBytes(body)
	addStr("\r\n")
	for sha, data := range blobs {
		key := "blob:" + strings.ToLower(sha)
		ct := "application/octet-stream"
		if mt, ok := mediaTypes[strings.ToLower(sha)]; ok && mt != "" {
			ct = mt
		}
		addStr(fmt.Sprintf("--%s\r\nContent-Disposition: form-data; name=%q; filename=%q\r\nContent-Type: %s\r\n\r\n",
			boundary, key, key, ct))
		addBytes(data)
		addStr("\r\n")
	}
	addStr("--" + boundary + "--\r\n")

	ctx, cancel := context.WithTimeout(ctx, uploadTimeoutFor(int(totalLen)))
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(serverURL, "/")+"/api/ingest", io.MultiReader(parts...))
	if err != nil {
		return UploadResult{}, err
	}
	req.ContentLength = totalLen
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "multipart/form-data; boundary="+boundary)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return UploadResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return UploadResult{}, &statusError{label: "ingest", code: resp.StatusCode, body: strings.TrimSpace(string(snippet))}
	}
	var res UploadResult
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return UploadResult{}, fmt.Errorf("decode ingest response: %w", err)
	}
	return res, nil
}

// writeFieldBytes 是 multipart.Writer.WriteField 的字节版，线上的字节完全一样：
// WriteField 只收 string，传 []byte 得先拷一份 string——上传体有几十 MB，这一拷
// 纯浪费。
func writeFieldBytes(w *multipart.Writer, key string, value []byte) error {
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="%s"`, strings.ReplaceAll(key, `"`, `%22`))}
	part, err := w.CreatePart(h)
	if err != nil {
		return err
	}
	_, err = part.Write(value)
	return err
}

// filterExistingBlobs 问出服务端已有的 blob，返回需上传的子集。
//
// 两个以上时先用 POST /api/blobs/exists 一次问完（图片多的会话原先要按并发 4 逐个
// HEAD，串好几轮往返）；端点不可用（旧服务端）或请求失败就回退到逐个 HEAD。判定口径
// 两边一致：200 / 在 existing 里 → 已存在，跳过上传；其余一律保留——宁重传不丢引用：
// 重传在服务端按 sha 幂等，无副作用；而误判「不存在→跳过」会让 ingest 因引用校验
// 失败整体 403。
func filterExistingBlobs(ctx context.Context, serverURL, token string, blobs map[string][]byte) map[string][]byte {
	if len(blobs) == 0 {
		return blobs
	}
	if len(blobs) > 1 {
		shas := make([]string, 0, len(blobs))
		for sha := range blobs {
			shas = append(shas, strings.ToLower(sha))
		}
		if exists, ok := blobExistsBatch(ctx, serverURL, token, shas); ok {
			return withoutBlobs(blobs, exists)
		}
	}
	return filterExistingBlobsByHead(ctx, serverURL, token, blobs)
}

// withoutBlobs 返回 blobs 里不在 exists 中的条目。
func withoutBlobs(blobs map[string][]byte, exists map[string]bool) map[string][]byte {
	if len(exists) == 0 {
		return blobs
	}
	kept := make(map[string][]byte, len(blobs))
	for sha, data := range blobs {
		if !exists[strings.ToLower(sha)] {
			kept[sha] = data
		}
	}
	return kept
}

// blobExistsBatch 向服务端批量询问 blob 是否已存在。返回 (已存在集合, true)；端点
// 不可用（旧服务端的 404/405）、请求失败、响应读不出来一律 (nil, false)，由调用方
// 回退到逐个 HEAD。只认自己问过的 sha：服务端的回答不可能让客户端少传没问的东西。
func blobExistsBatch(ctx context.Context, serverURL, token string, shas []string) (map[string]bool, bool) {
	if len(shas) == 0 || len(shas) > transcript.BlobExistsMaxShas {
		return nil, false
	}
	payload, err := json.Marshal(transcript.BlobExistsRequest{Shas: shas})
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		strings.TrimRight(serverURL, "/")+"/api/blobs/exists", bytes.NewReader(payload))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<10))
		return nil, false
	}
	var res transcript.BlobExistsResponse
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return nil, false
	}
	asked := make(map[string]bool, len(shas))
	for _, sha := range shas {
		asked[sha] = true
	}
	exists := make(map[string]bool, len(res.Existing))
	for _, sha := range res.Existing {
		sha = strings.ToLower(sha)
		if asked[sha] {
			exists[sha] = true
		}
	}
	return exists, true
}

// headProbeConcurrency 是 HEAD 去重探测的并发数（plan Task 4：并发 4）。
const headProbeConcurrency = 4

// filterExistingBlobsByHead 用 HEAD /api/blobs/<sha> 逐个探测服务端已有的 blob：
// 200 → 已存在，跳过上传；404/其他状态/网络错误 → 一律保留。并发 headProbeConcurrency；
// 返回需上传的 blob 子集。批量端点不可用时（旧服务端）走这里。
func filterExistingBlobsByHead(ctx context.Context, serverURL, token string, blobs map[string][]byte) map[string][]byte {
	if len(blobs) == 0 {
		return blobs
	}

	var (
		mu     sync.Mutex
		exists = make(map[string]bool, len(blobs))
		wg     sync.WaitGroup
		sem    = make(chan struct{}, headProbeConcurrency)
	)
	for sha := range blobs {
		wg.Add(1)
		go func(sha string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if probeBlobExists(ctx, serverURL, token, sha) {
				mu.Lock()
				exists[sha] = true
				mu.Unlock()
			}
		}(sha)
	}
	wg.Wait()

	if len(exists) == 0 {
		return blobs
	}
	kept := make(map[string][]byte, len(blobs)-len(exists))
	for sha, data := range blobs {
		if !exists[sha] {
			kept[sha] = data
		}
	}
	return kept
}

// probeBlobExists HEAD /api/blobs/<sha>：200 表示服务端已有该 blob（且对当前
// 用户可见）。其他任何结果（404/403/5xx/网络错误）都按"不存在"处理。
func probeBlobExists(ctx context.Context, serverURL, token, sha string) bool {
	pctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(pctx, http.MethodHead,
		strings.TrimRight(serverURL, "/")+"/api/blobs/"+strings.ToLower(sha), nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// fillGitRepo 在 tr.Git.Repo 缺失时按 tr.Cwd 解析 origin 归一化 repo id。
// converter 已带的 repo 值统一小写（与服务端 UNIQUE BINARY 比较对齐，覆盖
// 未来 converter 路径）；tilde 折叠的 cwd 不参与归属（ResolveRepoID 拒绝，
// 否则 Abs 后相对进程 cwd 向上找 .git 会误命中 watcher 所在仓库）→ 保持
// 空 → 服务端按私有会话处理。
func fillGitRepo(tr *transcript.UnifiedTranscript) {
	if tr == nil {
		return
	}
	if tr.Git != nil && tr.Git.Repo != nil && *tr.Git.Repo != "" {
		lowered := strings.ToLower(*tr.Git.Repo)
		tr.Git.Repo = &lowered
		return
	}
	if tr.Cwd == nil || *tr.Cwd == "" {
		return
	}
	repo := ResolveRepoID(*tr.Cwd)
	if repo == nil {
		return
	}
	if tr.Git == nil {
		tr.Git = &transcript.GitContext{}
	}
	tr.Git.Repo = repo
}

var reGitdirLine = regexp.MustCompile(`(?m)^gitdir:\s*(.+)$`)

// ResolveRepoID 从 cwd（或其祖先目录）的 .git/config 读取 origin remote，
// 归一化为小写 host/owner/repo（如 "github.com/owner/repo"）。
// tilde 折叠路径（converter 展示格式）直接拒绝：Abs 后是相对进程 cwd 的
// 伪路径，向上定位会误命中 watcher 进程所在仓库 → 返回 nil（→ 私有会话）。
// 非 git 目录 / 无 origin / URL 无法识别时同样返回 nil。
func ResolveRepoID(cwd string) *string {
	if strings.HasPrefix(cwd, "~") {
		return nil
	}
	root := locateGitRoot(cwd)
	if root == "" {
		return nil
	}
	id := transcript.ParseRemoteURL(readOriginURL(root))
	if id == "" {
		return nil
	}
	return &id
}

// locateGitRoot 自 cwd 向上定位 .git 所在目录；.git 为目录或 worktree 指针
// 文件均成立。不可读的祖先按 fork 语义仍视为命中（由后续读取失败兜底）。
func locateGitRoot(start string) string {
	current, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for {
		_, statErr := os.Stat(filepath.Join(current, ".git"))
		if statErr == nil {
			return current
		}
		if !errors.Is(statErr, os.ErrNotExist) && !errors.Is(statErr, os.ErrPermission) {
			return current // 不可读的 .git 不作为"无仓库"处理（fork locateGitRoot）
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

// readOriginURL 解析 .git（含 worktree 指针 / commondir）定位共享 config，
// 返回 origin remote 的 URL；任何失败返回空串。
func readOriginURL(root string) string {
	gitPath := filepath.Join(root, ".git")
	gitDir := gitPath
	if info, err := os.Stat(gitPath); err == nil && !info.IsDir() {
		// worktree：.git 是文本指针文件（gitdir: <path>）
		pointer, err := os.ReadFile(gitPath)
		if err != nil {
			return ""
		}
		m := reGitdirLine.FindSubmatch(pointer)
		if m == nil {
			return ""
		}
		gitDir = filepath.Join(root, strings.TrimSpace(string(m[1])))
	}
	configDir := gitDir
	if common, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		if s := strings.TrimSpace(string(common)); s != "" {
			configDir = filepath.Join(gitDir, s)
		}
	}
	config, err := os.ReadFile(filepath.Join(configDir, "config"))
	if err != nil {
		return ""
	}
	return originRemoteURL(string(config))
}

// originRemoteURL 手写 INI 解析（fork readGitRemotes 语义）：逐行找
// [remote "origin"] 段（其他段头终止当前段），取该段第一个 url = 值。
func originRemoteURL(config string) string {
	var inOrigin, haveURL bool
	var url string
	for _, raw := range strings.Split(config, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			header := strings.TrimSpace(line[1 : len(line)-1])
			if strings.HasPrefix(strings.ToLower(header), `remote "`) && strings.HasSuffix(header, `"`) {
				name := strings.TrimSuffix(strings.TrimPrefix(header[len(`remote "`):], ""), `"`)
				inOrigin = strings.EqualFold(name, "origin")
			} else {
				inOrigin = false
			}
			continue
		}
		if inOrigin && !haveURL {
			eq := strings.Index(line, "=")
			if eq < 0 {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(line[:eq]), "url") {
				if v := strings.TrimSpace(line[eq+1:]); v != "" {
					url = v
					haveURL = true // fork：取到 url 后结束当前段的匹配
				}
			}
		}
	}
	return url
}
