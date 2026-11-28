package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"sort"
	"strings"

	"lumen/internal/share"
)

// 分享功能的设备侧调用（设计文档 §8）。都只走 Bearer，服务端不认 cookie。

// IsDeviceNotRegistered 判断 err 是否是服务端的 device_not_registered（404）：
// 设备在网页上被移除后，设备侧的调用都会得到它。apiError 是包内类型，这是
// 外部识别它的正规通道。
func IsDeviceNotRegistered(err error) bool {
	var apiErr *apiError
	return errors.As(err, &apiErr) && apiErr.Code == "device_not_registered"
}

// RegisterDevice 登记或更新设备，返回服务端的设备记录。幂等：同一个 token
// 永远对应同一台设备。
func RegisterDevice(ctx context.Context, host, token string, in share.DeviceInfo) (*share.Device, error) {
	var dev share.Device
	if err := doJSON(ctx, http.MethodPost, host, "/api/device/register", in, token, &dev); err != nil {
		return nil, err
	}
	return &dev, nil
}

// PullJobs 取待执行的指令，顺带刷新设备的最近在线时间。
func PullJobs(ctx context.Context, host, token string) (*share.JobsResponse, error) {
	var res share.JobsResponse
	if err := doJSON(ctx, http.MethodGet, host, "/api/device/jobs", nil, token, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// PutCatalog 整体替换本机的清单。
func PutCatalog(ctx context.Context, host, token string, rep share.CatalogReport) error {
	return doJSON(ctx, http.MethodPut, host, "/api/device/catalog", rep, token, nil)
}

// UploadDraft 上传打包好的草稿（multipart；字段名与服务端 handleDraftUpload 对齐）。
// archive 仅 skill 有；MCP 传 nil。
func UploadDraft(ctx context.Context, host, token, draftID string, fields map[string]string, archive []byte) error {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	names := make([]string, 0, len(fields))
	for k := range fields {
		names = append(names, k)
	}
	sort.Strings(names) // 稳定顺序，测试断言友好
	for _, k := range names {
		if err := mw.WriteField(k, fields[k]); err != nil {
			return err
		}
	}
	if archive != nil {
		fw, err := mw.CreateFormFile("archive", "archive.tar.gz")
		if err != nil {
			return err
		}
		if _, err := fw.Write(archive); err != nil {
			return err
		}
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		normalizeHost(host)+"/api/shares/drafts/"+draftID, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return &apiError{Status: resp.StatusCode, Code: strings.TrimSpace(string(b))}
	}
	return nil
}

// PostJobResult 回报指令结果（重复回报无副作用：服务端只接受 pending 的更新）。
func PostJobResult(ctx context.Context, host, token, jobID string, result share.JobResult) error {
	return doJSON(ctx, http.MethodPost, host, "/api/device/jobs/"+jobID+"/result", result, token, nil)
}
