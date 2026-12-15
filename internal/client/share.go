package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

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

// IsRejected 判断 err 是否为服务端的明确拒绝（4xx）：判定语义在服务端，重试
// 不会变好（草稿已被消费、名字不匹配、被 redact 阻断等），调用方应按终态回报
// 而不是重试。ok 为 true 时 status 是 HTTP 状态码；false 表示网络错误或 5xx，
// 可以下一轮再试。
func IsRejected(err error) (status int, ok bool) {
	var apiErr *apiError
	if errors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500 {
		return apiErr.Status, true
	}
	return 0, false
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

// SimilarDevice 探测同名同平台的旧设备登记（登录接管提示用）。没有匹配时
// 返回 (nil, nil)——服务端回 device=null；旧服务端没有这个接口时返回错误，
// 调用方按「没有提示」处理即可。
func SimilarDevice(ctx context.Context, host, token, name, platform string) (*share.Device, error) {
	var res struct {
		Device *share.Device `json:"device"`
	}
	q := url.Values{"name": {name}, "platform": {platform}}.Encode()
	if err := doJSON(ctx, http.MethodGet, host, "/api/device/similar?"+q, nil, token, &res); err != nil {
		return nil, err
	}
	return res.Device, nil
}

// TakeoverDevice 接管旧设备：服务端把 deviceId 的旧登记改绑到本次登录的
// token（保留登记时间与网页侧设置）。名字与平台必须与目标一致，不一致 409。
func TakeoverDevice(ctx context.Context, host, token, deviceID string, in share.DeviceInfo) (*share.Device, error) {
	body := struct {
		DeviceID string `json:"deviceId"`
		share.DeviceInfo
	}{DeviceID: deviceID, DeviceInfo: in}
	var res struct {
		Device *share.Device `json:"device"`
	}
	if err := doJSON(ctx, http.MethodPost, host, "/api/device/takeover", body, token, &res); err != nil {
		return nil, err
	}
	return res.Device, nil
}

// PullJobs 取待执行的指令，顺带刷新设备的最近在线时间。
func PullJobs(ctx context.Context, host, token string) (*share.JobsResponse, error) {
	var res share.JobsResponse
	if err := doJSON(ctx, http.MethodGet, host, "/api/device/jobs", nil, token, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// PullJobsWait 取指令；没有指令时服务端最多挂起 wait 再回空，有指令立刻返回。
// 返回的 held 报告服务端是否认等待式（响应头里有 share.LongPollHeader）：旧
// 服务端忽略 wait、立刻返回，调用方据此退回每轮取一次。wait 按整秒报，
// 不足一秒按一秒。
func PullJobsWait(ctx context.Context, host, token string, wait time.Duration) (*share.JobsResponse, bool, error) {
	seconds := int(math.Ceil(wait.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	// 请求要等得住：时限 = 服务端最多挂起的时长 + 普通请求的余量。
	var res share.JobsResponse
	held, err := doJSONHeader(ctx, time.Duration(seconds)*time.Second+requestTimeout,
		http.MethodGet, host, fmt.Sprintf("/api/device/jobs?wait=%d", seconds), nil, token, &res,
		share.LongPollHeader)
	if err != nil {
		return nil, false, err
	}
	return &res, held, nil
}

// PutCatalog 整体替换本机的清单。
func PutCatalog(ctx context.Context, host, token string, rep share.CatalogReport) error {
	return doJSON(ctx, http.MethodPut, host, "/api/device/catalog", rep, token, nil)
}

// UploadDraft 上传打包好的草稿（multipart；字段名与服务端 handleDraftUpload 对齐）。
// archive 是 skill 包字节。
func UploadDraft(ctx context.Context, host, token, draftID string, fields map[string]string, archive []byte) error {
	// 与 client 其他调用一致的单请求硬超时。
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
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
