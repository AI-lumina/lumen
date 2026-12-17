package client

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"

	"lumen/internal/share"
	"lumen/internal/version"
)

const (
	deviceKeyringService = "lumen-device"
	deviceStateFileName  = "device.json"
)

// deviceStateMu 保护进程内对 device.json 的并发读写。
var deviceStateMu sync.Mutex

// enrollLocks 按归一化 host 串行化进程内冷启动 enroll，避免多个并发请求同时向服务端注册。
var (
	enrollLocksMu sync.Mutex
	enrollLocks   = map[string]chan struct{}{}
)

func acquireEnrollLock(ctx context.Context, host string) (func(), error) {
	enrollLocksMu.Lock()
	ch, ok := enrollLocks[host]
	if !ok {
		ch = make(chan struct{}, 1)
		enrollLocks[host] = ch
	}
	enrollLocksMu.Unlock()

	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// DeviceKeyringStore 把设备令牌存进 OS keyring 的独立命名空间（service = "lumen-device"，
// user = host），与用户会话令牌（service = "lumen"）完全隔离。
type DeviceKeyringStore struct{}

func (DeviceKeyringStore) Save(host, token string) error {
	return keyring.Set(deviceKeyringService, host, token)
}

func (DeviceKeyringStore) Load(host string) (string, error) {
	v, err := keyring.Get(deviceKeyringService, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNoToken
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// Delete 删除 host 的设备令牌；条目不存在视为成功（幂等）。
func (DeviceKeyringStore) Delete(host string) error {
	err := keyring.Delete(deviceKeyringService, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// DeviceState 是 <configDir>/device.json 的持久化结构。
type DeviceState struct {
	DeviceKey string                       `json:"deviceKey"`
	Hosts     map[string]DeviceHostBinding `json:"hosts,omitempty"`
}

// DeviceHostBinding 记录某个服务器下本机的服务端 deviceId。
type DeviceHostBinding struct {
	DeviceID string `json:"deviceId"`
}

func deviceStatePath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, deviceStateFileName), nil
}

func loadDeviceStateLocked() (DeviceState, error) {
	path, err := deviceStatePath()
	if err != nil {
		return DeviceState{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DeviceState{}, nil
	}
	if err != nil {
		return DeviceState{}, err
	}
	var st DeviceState
	if err := json.Unmarshal(data, &st); err != nil {
		return DeviceState{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return st, nil
}

func saveDeviceStateLocked(st DeviceState) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, deviceStateFileName+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmpPath)
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	path := filepath.Join(dir, deviceStateFileName)
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func generateDeviceKey() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate device key: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

// LoadOrCreateDeviceKey 读取 <configDir>/device.json 中的持久 deviceKey；
// 若不存在或为空，则原子生成 32 字节随机 hex 并以 0600 权限落盘返回。
func LoadOrCreateDeviceKey() (string, error) {
	deviceStateMu.Lock()
	defer deviceStateMu.Unlock()

	st, err := loadDeviceStateLocked()
	if err != nil {
		return "", err
	}
	if key := strings.TrimSpace(st.DeviceKey); key != "" {
		return key, nil
	}
	key, err := generateDeviceKey()
	if err != nil {
		return "", err
	}
	st.DeviceKey = key
	if err := saveDeviceStateLocked(st); err != nil {
		return "", err
	}
	return key, nil
}

// ResetDeviceKey 重新生成 32 字节随机 hex deviceKey 并原子写回 device.json。
// 若传入一个或多个 host，则保留其他 host 的映射、仅删除这些失效 host 的绑定记录；
// 若未传 host，则清空全部 Hosts 映射。
func ResetDeviceKey(hosts ...string) (string, error) {
	deviceStateMu.Lock()
	defer deviceStateMu.Unlock()

	st, err := loadDeviceStateLocked()
	if err != nil {
		// 若 device.json 内容损坏，重置时允许用空态重建自愈；I/O 或目录解析错误仍返回。
		var synErr *json.SyntaxError
		var typeErr *json.UnmarshalTypeError
		if !errors.As(err, &synErr) && !errors.As(err, &typeErr) {
			return "", err
		}
		st = DeviceState{}
	}
	key, err := generateDeviceKey()
	if err != nil {
		return "", err
	}
	st.DeviceKey = key
	if len(hosts) == 0 {
		st.Hosts = nil
	} else if st.Hosts != nil {
		for _, h := range hosts {
			if nh := normalizeHost(h); nh != "" {
				delete(st.Hosts, nh)
			}
		}
	}
	if err := saveDeviceStateLocked(st); err != nil {
		return "", err
	}
	return key, nil
}

// ResolveTargetHost 按优先级解析归一化后的目标服务器地址：
// 1. server.json 中的 Host；
// 2. 环境变量 LUMEN_UI_DEFAULT_HOST；
// 3. DefaultServerURL()（LUMEN_DEFAULT_HOST / defaults.json）。
// 全部为空时返回空串。
func ResolveTargetHost() string {
	if sc, err := LoadServerConfig(); err == nil {
		if h := normalizeHost(sc.Host); h != "" {
			return h
		}
	}
	if h := normalizeHost(os.Getenv("LUMEN_UI_DEFAULT_HOST")); h != "" {
		return h
	}
	return normalizeHost(DefaultServerURL())
}

// LoadDeviceAuthWith 从指定 SecretStore 读取 host 对应的设备令牌，并从 device.json
// 补充读取 deviceId（deviceId 缺失不报错）。host 为空或无令牌返回 ErrNoToken。
func LoadDeviceAuthWith(store SecretStore, host string) (deviceID, token string, err error) {
	host = normalizeHost(host)
	if host == "" {
		return "", "", ErrNoToken
	}
	token, err = store.Load(host)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(token) == "" {
		return "", "", ErrNoToken
	}
	deviceStateMu.Lock()
	st, serr := loadDeviceStateLocked()
	deviceStateMu.Unlock()
	if serr == nil && st.Hosts != nil {
		deviceID = st.Hosts[host].DeviceID
	}
	return deviceID, token, nil
}

// LoadDeviceAuth 是 LoadDeviceAuthWith(DeviceKeyringStore{}, host) 的便捷封装（生产路径）。
func LoadDeviceAuth(host string) (deviceID, token string, err error) {
	return LoadDeviceAuthWith(DeviceKeyringStore{}, host)
}

// SaveDeviceAuthWith 将 host 的设备令牌存入 SecretStore，并更新 device.json 中该 host
// 的 deviceId 映射（保留既有 deviceKey 与其他 host 条目）。
func SaveDeviceAuthWith(store SecretStore, host, deviceID, token string) error {
	host = normalizeHost(host)
	if host == "" {
		return errors.New("client: empty host")
	}
	if err := store.Save(host, token); err != nil {
		return err
	}
	deviceStateMu.Lock()
	defer deviceStateMu.Unlock()

	st, err := loadDeviceStateLocked()
	if err != nil {
		return err
	}
	if st.Hosts == nil {
		st.Hosts = map[string]DeviceHostBinding{}
	}
	st.Hosts[host] = DeviceHostBinding{DeviceID: deviceID}
	return saveDeviceStateLocked(st)
}

// SaveDeviceAuth 是 SaveDeviceAuthWith(DeviceKeyringStore{}, ...) 的便捷封装（生产路径）。
func SaveDeviceAuth(host, deviceID, token string) error {
	return SaveDeviceAuthWith(DeviceKeyringStore{}, host, deviceID, token)
}

// ClearUserTokenWith 仅删除用户会话令牌（退出登录时调用），绝不清空 server.json 的 Host，
// 也绝不触碰 device.json 和 lumen-device keyring。
func ClearUserTokenWith(store SecretStore, host string) error {
	return store.Delete(host)
}

// ClearUserToken 是 ClearUserTokenWith(KeyringStore{}, host) 的便捷封装（生产路径）。
func ClearUserToken(host string) error {
	return ClearUserTokenWith(KeyringStore{}, host)
}

// DefaultDeviceInfo 构造本机的默认设备信息，供 watcher / 桌面壳统一复用。
func DefaultDeviceInfo(agents []string, catalogEnabled bool) share.DeviceInfo {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		name = "unknown"
	}
	if agents == nil {
		agents = []string{}
	}
	return share.DeviceInfo{
		Name:           name,
		Platform:       runtime.GOOS + "/" + runtime.GOARCH,
		Version:        version.Version,
		Agents:         agents,
		CatalogEnabled: catalogEnabled,
	}
}

// DeviceEnroll 免登录注册或刷新本机持久设备（POST /api/device/enroll）。
// existingToken 非空时作为 Bearer 传入以刷新既有设备；若服务端响应省略 deviceToken
// 且 existingToken 非空，则回退返回 existingToken。
func DeviceEnroll(ctx context.Context, host, deviceKey, existingToken string, info share.DeviceInfo) (deviceID, deviceToken string, err error) {
	body := struct {
		DeviceKey string `json:"deviceKey"`
		share.DeviceInfo
	}{
		DeviceKey:  deviceKey,
		DeviceInfo: info,
	}
	var res struct {
		Device struct {
			ID string `json:"id"`
		} `json:"device"`
		DeviceToken string `json:"deviceToken"`
	}
	if err := doJSON(ctx, http.MethodPost, host, "/api/device/enroll", body, existingToken, &res); err != nil {
		return "", "", err
	}
	token := res.DeviceToken
	if token == "" && existingToken != "" {
		token = existingToken
	}
	if token == "" {
		return "", "", fmt.Errorf("device/enroll: empty deviceToken in response")
	}
	return res.Device.ID, token, nil
}

// DeviceBind 将 deviceToken 对应的设备绑定到 userToken 所属用户，并返回认领/合并的会话数。
func DeviceBind(ctx context.Context, host, userToken, deviceToken string) (claimed int, err error) {
	var res struct {
		ClaimedTranscripts int `json:"claimedTranscripts"`
	}
	body := map[string]string{"deviceToken": deviceToken}
	if err := doJSON(ctx, http.MethodPost, host, "/api/device/bind", body, userToken, &res); err != nil {
		return 0, err
	}
	return res.ClaimedTranscripts, nil
}

// DeviceUnbind 解除 deviceToken 对应设备与用户的绑定（POST /api/device/unbind）。
func DeviceUnbind(ctx context.Context, host, authToken, deviceToken string) error {
	var res struct {
		OK bool `json:"ok"`
	}
	body := map[string]string{"deviceToken": deviceToken}
	return doJSON(ctx, http.MethodPost, host, "/api/device/unbind", body, authToken, &res)
}

// DevicePing 探测服务端连通性与当前令牌的认证形态（GET /api/device/ping）。
func DevicePing(ctx context.Context, host, token string) (mode string, bound bool, err error) {
	var res struct {
		OK    bool   `json:"ok"`
		Mode  string `json:"mode"`
		Bound bool   `json:"bound"`
	}
	if err := doJSON(ctx, http.MethodGet, host, "/api/device/ping", nil, token, &res); err != nil {
		return "", false, err
	}
	return res.Mode, res.Bound, nil
}

// EnsureDeviceEnrolledWith 确保本机在指定 host 上已完成设备注册并持有持久 deviceToken：
//  1. 本地已有该 host 的 deviceToken 时直接返回缓存；
//  2. 未命中时按 host 加进程内串行锁并二次检查缓存，避免并发冷启动重复 enroll；
//  3. 读取或生成 deviceKey 并调用 POST /api/device/enroll；
//  4. 若遇 409 device_already_enrolled：先复查 devStore 是否已被并发进程写入有效令牌，
//     命中则直接复用且不重置 deviceKey；仍未命中时才更换 deviceKey 重试 1 次；
//  5. 落盘后若 userStore 中已有老用户会话令牌，尽力静默调用一次 DeviceBind 完成老客户端平滑升级。
func EnsureDeviceEnrolledWith(ctx context.Context, userStore, devStore SecretStore, host string, info share.DeviceInfo) (deviceID, deviceToken string, err error) {
	host = normalizeHost(host)
	if host == "" {
		return "", "", errors.New("client: empty host")
	}
	if devStore == nil {
		devStore = DeviceKeyringStore{}
	}

	if existingID, existingTok, lerr := LoadDeviceAuthWith(devStore, host); lerr == nil && strings.TrimSpace(existingTok) != "" {
		return existingID, existingTok, nil
	} else if lerr != nil && !errors.Is(lerr, ErrNoToken) {
		return "", "", lerr
	}

	release, err := acquireEnrollLock(ctx, host)
	if err != nil {
		return "", "", err
	}
	defer release()

	// 拿锁后二次检查：可能已被同进程内刚刚完成 enroll 的并发调用方落盘。
	if existingID, existingTok, lerr := LoadDeviceAuthWith(devStore, host); lerr == nil && strings.TrimSpace(existingTok) != "" {
		return existingID, existingTok, nil
	} else if lerr != nil && !errors.Is(lerr, ErrNoToken) {
		return "", "", lerr
	}

	deviceKey, err := LoadOrCreateDeviceKey()
	if err != nil {
		return "", "", err
	}

	deviceID, deviceToken, err = DeviceEnroll(ctx, host, deviceKey, "", info)
	if err != nil {
		if status, code, ok := APIErrorStatus(err); ok && status == http.StatusConflict && code == "device_already_enrolled" {
			// 先复查是否已被并发进程（如 watcher / lumen ui）写入了有效令牌，命中则直接复用、绝不重置 deviceKey。
			if existingID, existingTok, lerr := LoadDeviceAuthWith(devStore, host); lerr == nil && strings.TrimSpace(existingTok) != "" {
				return existingID, existingTok, nil
			}
			newKey, rerr := ResetDeviceKey(host)
			if rerr != nil {
				return "", "", rerr
			}
			deviceID, deviceToken, err = DeviceEnroll(ctx, host, newKey, "", info)
		}
	}
	if err != nil {
		return "", "", err
	}

	if err := SaveDeviceAuthWith(devStore, host, deviceID, deviceToken); err != nil {
		return "", "", err
	}

	if userStore != nil {
		userToken, uerr := loadLegacyUserToken(userStore, host)
		if uerr == nil && strings.TrimSpace(userToken) != "" {
			_, _ = DeviceBind(ctx, host, userToken, deviceToken)
		}
	}

	return deviceID, deviceToken, nil
}

func loadLegacyUserToken(userStore SecretStore, normalizedHost string) (string, error) {
	tok, err := userStore.Load(normalizedHost)
	if err == nil && strings.TrimSpace(tok) != "" {
		return tok, nil
	}
	if err != nil && !errors.Is(err, ErrNoToken) {
		return "", err
	}
	// 兼容老版 server.json 中可能存有未归一化（如缺 scheme 或带尾斜杠）的 host key。
	if sc, serr := LoadServerConfig(); serr == nil && sc.Host != "" && sc.Host != normalizedHost && normalizeHost(sc.Host) == normalizedHost {
		return userStore.Load(sc.Host)
	}
	return "", ErrNoToken
}

// EnsureDeviceEnrolled 是 EnsureDeviceEnrolledWith(ctx, KeyringStore{}, DeviceKeyringStore{}, ...)
// 的便捷封装（生产路径）。
func EnsureDeviceEnrolled(ctx context.Context, host string, info share.DeviceInfo) (deviceID, deviceToken string, err error) {
	return EnsureDeviceEnrolledWith(ctx, KeyringStore{}, DeviceKeyringStore{}, host, info)
}
