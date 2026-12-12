package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// requestTimeout 是单次 API 请求的硬超时。
const requestTimeout = 10 * time.Second

// DevicePoll 的 sentinel 错误。ErrSlowDown 以 ErrPending 为根因
// （errors.Is 判定为可重试），错误文本自带退避提示。
var (
	ErrPending  = errors.New("client: authorization pending")
	ErrDenied   = errors.New("client: access denied by user")
	ErrExpired  = errors.New("client: device code expired")
	ErrSlowDown = fmt.Errorf("%w: server asked to slow down, back off", ErrPending)
)

// DeviceCodeResponse 是 POST /api/device/code 的响应。
type DeviceCodeResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"` // 轮询间隔（秒）；缺省 5
}

// UserInfo 是 GET /api/me 的用户对象。
type UserInfo struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Email       string `json:"email"`
	Role        string `json:"role"`
}

// normalizeHost 归一化服务器地址：补默认 http:// scheme、去结尾斜杠。
func normalizeHost(host string) string {
	host = strings.TrimSpace(host)
	host = strings.TrimRight(host, "/")
	if host != "" && !strings.Contains(host, "://") {
		host = "http://" + host
	}
	return host
}

// DeviceCode 向服务器申请设备码（device flow 第一步）。
func DeviceCode(ctx context.Context, host string) (*DeviceCodeResponse, error) {
	var res DeviceCodeResponse
	if err := postJSON(ctx, host, "/api/device/code", map[string]string{}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

// DevicePoll 轮询一次设备码授权结果：
// 200 → token；400 按 error 字段映射 sentinel（pending/slow_down/denied/expired）。
func DevicePoll(ctx context.Context, host, deviceCode string) (string, error) {
	var res struct {
		Token string `json:"token"`
		Error string `json:"error"`
	}
	err := postJSON(ctx, host, "/api/device/token", map[string]string{"device_code": deviceCode}, &res)
	if err == nil {
		if res.Token == "" {
			return "", fmt.Errorf("device/token: empty token in response")
		}
		return res.Token, nil
	}

	// 非 200：按 error 字段归类；无法归类时保留原始错误
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case "authorization_pending":
			return "", ErrPending
		case "slow_down":
			return "", ErrSlowDown
		case "access_denied":
			return "", ErrDenied
		case "expired_token":
			return "", ErrExpired
		}
	}
	return "", err
}

// Me 查询当前 token 对应的用户（GET /api/me，Bearer 认证）。
func Me(ctx context.Context, host, token string) (*UserInfo, error) {
	var res struct {
		User UserInfo `json:"user"`
	}
	if err := doJSON(ctx, http.MethodGet, host, "/api/me", nil, token, &res); err != nil {
		return nil, err
	}
	return &res.User, nil
}

// Logout 吊销服务端会话（POST /api/auth/logout，Bearer 认证）。服务器不可达
// 或会话已失效时返回错误——调用方按"尽力而为"处理，仍继续清本地凭据。
func Logout(ctx context.Context, host, token string) error {
	var res struct {
		OK bool `json:"ok"`
	}
	return doJSON(ctx, http.MethodPost, host, "/api/auth/logout", nil, token, &res)
}

// PasswordLogin 用用户名密码换取会话 token——网页登录走的同一个端点
// （POST /api/auth/password/login），供桌面壳（lumen ui）的登录页使用：壳里
// 登录成功后由调用方 SaveToken，与 `lumen login` 的设备码流程落到同一份凭据。
// 凭据错误返回 *apiError{401, "invalid_credentials"}。
func PasswordLogin(ctx context.Context, host, username, password string) (string, *UserInfo, error) {
	var res struct {
		Token string   `json:"token"`
		User  UserInfo `json:"user"`
	}
	body := map[string]string{"username": username, "password": password}
	if err := postJSON(ctx, host, "/api/auth/password/login", body, &res); err != nil {
		return "", nil, err
	}
	if res.Token == "" {
		return "", nil, fmt.Errorf("auth/password/login: empty token in response")
	}
	return res.Token, &res.User, nil
}

// ValidateHost 归一化并校验服务器地址：scheme 只能是 http / https（缺省补
// http://），必须有主机名，不能带路径、查询串或用户信息。桌面壳的登录页把用户
// 手填的地址交给它——密码会发往这个地址，形态不对要在发出去之前说清楚。
func ValidateHost(host string) (string, error) {
	raw := strings.TrimSpace(host)
	if raw == "" {
		return "", errors.New("服务器地址不能为空")
	}
	if i := strings.Index(raw, "://"); i >= 0 {
		if scheme := strings.ToLower(raw[:i]); scheme != "http" && scheme != "https" {
			return "", fmt.Errorf("服务器地址只支持 http / https，得到 %q", raw)
		}
		host = strings.ToLower(raw[:i]) + "://" + strings.TrimRight(raw[i+3:], "/")
	} else {
		host = "http://" + strings.TrimRight(raw, "/")
	}
	u, err := url.Parse(host)
	if err != nil {
		return "", fmt.Errorf("服务器地址无法解析：%q", raw)
	}
	if u.Hostname() == "" {
		return "", fmt.Errorf("服务器地址缺少主机名：%q", raw)
	}
	if u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("服务器地址只能到主机与端口，不要带路径或其它部分，得到 %q", raw)
	}
	return host, nil
}

// apiError 是服务器返回的 {"error":"code"} 形态。
type apiError struct {
	Status int
	Code   string
}

func (e *apiError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("server: %d %s", e.Status, e.Code)
	}
	return fmt.Sprintf("server: status %d", e.Status)
}

// APIErrorStatus 把 doJSON 一族返回的错误还原成服务端的状态码与 error 码；不是
// 服务端的 JSON 应答（网络错误、解码失败等）时 ok=false。桌面壳的登录入口靠它
// 区分「凭据错了」与「连不上」。
func APIErrorStatus(err error) (status int, code string, ok bool) {
	var e *apiError
	if errors.As(err, &e) {
		return e.Status, e.Code, true
	}
	return 0, "", false
}

// postJSON 发送 JSON POST（无认证）并把响应解码到 out；非 2xx 返回 *apiError。
func postJSON(ctx context.Context, host, path string, body any, out any) error {
	return doJSON(ctx, http.MethodPost, host, path, body, "", out)
}

func doJSON(ctx context.Context, method, host, path string, body any, token string, out any) error {
	_, err := doJSONHeader(ctx, requestTimeout, method, host, path, body, token, out, "")
	return err
}

// doJSONHeader 是 doJSON 的通用形态：timeout 是这次请求的时限（等待式取指令
// 要比默认的 10 秒长）；respHeader 非空时，返回值报告服务端的响应里有没有
// 这个头——用来判断服务端认不认某个可选参数。
func doJSONHeader(ctx context.Context, timeout time.Duration, method, host, path string,
	body any, token string, out any, respHeader string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return false, err
		}
		reader = strings.NewReader(string(data))
	}
	req, err := http.NewRequestWithContext(ctx, method, normalizeHost(host)+path, reader)
	if err != nil {
		return false, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e struct {
			Error string `json:"error"`
		}
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		_ = json.Unmarshal(data, &e)
		return false, &apiError{Status: resp.StatusCode, Code: e.Error}
	}
	if out == nil {
		return false, nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return false, fmt.Errorf("decode %s response: %w", path, err)
	}
	return respHeader != "" && resp.Header.Get(respHeader) != "", nil
}
