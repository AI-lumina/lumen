// 专家目录与专家包的设备侧调用（供 lumen mcp、lumen expert CLI 与桌面壳 uiconsole 共用）。
package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"

	"lumen/internal/task"
)

// ExpertListOptions 是 GET /api/experts 的过滤参数；零值表示不过滤。
type ExpertListOptions struct {
	Category string
	Project  string
	Query    string
}

// ListExperts 列出可用的专家目录（内置专家 + 审核通过的团队专家 + 可见项目启用专家，不含完整正文）。
func ListExperts(ctx context.Context, host, token string, opts ExpertListOptions) ([]task.CatalogExpert, error) {
	q := url.Values{}
	if s := strings.TrimSpace(opts.Category); s != "" {
		q.Set("category", s)
	}
	if s := strings.TrimSpace(opts.Project); s != "" {
		q.Set("project", s)
	}
	if s := strings.TrimSpace(opts.Query); s != "" {
		q.Set("q", s)
	}
	path := "/api/experts"
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var res struct {
		Experts []task.CatalogExpert `json:"experts"`
	}
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &res); err != nil {
		return nil, err
	}
	return res.Experts, nil
}

// GetExpert 按 id / slug / 名称获取单个专家的完整设定（含完整 prompt 正文）。
func GetExpert(ctx context.Context, host, token, slug, projectID string) (*task.CatalogExpert, error) {
	path := "/api/experts/" + url.PathEscape(strings.TrimSpace(slug))
	if s := strings.TrimSpace(projectID); s != "" {
		path += "?project=" + url.QueryEscape(s)
	}
	var out task.CatalogExpert
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReadExpertFile 按相对路径从服务端读取专家包内的单个文本文件（skills/、rules/、references/、agents/）。
func ReadExpertFile(ctx context.Context, host, token, idOrSlug, relPath string) (string, error) {
	path := "/api/experts/" + url.PathEscape(strings.TrimSpace(idOrSlug)) +
		"/files?path=" + url.QueryEscape(strings.TrimSpace(relPath))
	var out struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &out); err != nil {
		return "", err
	}
	return out.Content, nil
}

// DownloadExpertBundle 下载专家 .tar.gz 归档并校验 X-Content-SHA256。
func DownloadExpertBundle(ctx context.Context, host, token, idOrSlug string) ([]byte, error) {
	base, err := ValidateHost(host)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		base+"/api/experts/"+url.PathEscape(strings.TrimSpace(idOrSlug))+"/bundle", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, &apiError{Status: resp.StatusCode, Code: strings.TrimSpace(string(body))}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (64<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > 64<<20 {
		return nil, fmt.Errorf("专家归档超过 64 MiB 上限")
	}
	if wantSHA := strings.ToLower(strings.TrimSpace(resp.Header.Get("X-Content-SHA256"))); wantSHA != "" {
		sum := sha256.Sum256(data)
		gotSHA := hex.EncodeToString(sum[:])
		if gotSHA != wantSHA {
			return nil, fmt.Errorf("专家归档校验失败（sha256 不匹配）")
		}
	}
	return data, nil
}

// UploadExpertBundle 上传 .tar.gz 专家压缩包到服务端（用于客户端导入时同步提交发布审核）。
func UploadExpertBundle(ctx context.Context, host, token, filename string, tgz []byte, submit bool) (*task.CatalogExpert, error) {
	base, err := ValidateHost(host)
	if err != nil {
		return nil, err
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		return nil, err
	}
	if _, err := fw.Write(tgz); err != nil {
		return nil, err
	}
	if submit {
		_ = mw.WriteField("submit", "1")
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/experts/upload-bundle", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, &apiError{Status: resp.StatusCode, Code: strings.TrimSpace(string(raw))}
	}
	var out task.CatalogExpert
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
