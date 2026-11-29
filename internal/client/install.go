// 设备侧的安装调用（主设计 §8）：取版本定义、下载 skill 包、全量上报安装状态。
package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"lumen/internal/share"
)

// GetShareVersion 取一个分享版本的完整定义（装 MCP 用；skill 用它核对
// archive_sha 与槽清单）。分享不可见时服务端 404。
func GetShareVersion(ctx context.Context, host, token, kind, shareID string, version int) (*share.ShareVersion, error) {
	var out share.ShareVersion
	path := fmt.Sprintf("/api/shares/%s/%s/versions/%d", kind, shareID, version)
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DownloadArchive 下载 skill 包并按期望的 sha256 校验。读端用 LimitReader 卡
// 20MB 上限 +1 字节（超出必然是服务端问题，拒绝）。
func DownloadArchive(ctx context.Context, host, token, shareID string, version int, wantSHA string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	url := fmt.Sprintf("%s/api/shares/skill/%s/versions/%d/archive", normalizeHost(host), shareID, version)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, &apiError{Status: resp.StatusCode, Code: strings.TrimSpace(string(b))}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, share.MaxArchiveBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > share.MaxArchiveBytes {
		return nil, fmt.Errorf("归档超过 %d 字节上限", share.MaxArchiveBytes)
	}
	if got := sha256Hex(data); got != wantSHA {
		return nil, fmt.Errorf("归档指纹不符：期望 %s，实际 %s", wantSHA, got)
	}
	return data, nil
}

// PutInstalls 全量上报本机安装状态（重复调用无副作用：服务端整表替换）。
func PutInstalls(ctx context.Context, host, token string, reports []share.InstallReport) error {
	if reports == nil {
		reports = []share.InstallReport{}
	}
	return doJSON(ctx, http.MethodPut, host, "/api/device/installs", reports, token, nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ListShares 拉当前用户的分享列表（kind 过滤；Bearer 或网页 cookie 皆可，
// 服务端在 prot 组）。CLI 的 secret/library 子命令按名字解析分享 ID 用。
func ListShares(ctx context.Context, host, token, kind string) ([]share.ShareRow, error) {
	var out struct {
		Shares []share.ShareRow `json:"shares"`
	}
	path := "/api/shares"
	if kind != "" {
		path += "?kind=" + url.QueryEscape(kind)
	}
	if err := doJSON(ctx, http.MethodGet, host, path, nil, token, &out); err != nil {
		return nil, err
	}
	return out.Shares, nil
}
