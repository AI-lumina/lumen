package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/zalando/go-keyring"
)

// ErrNoToken 表示未登录（无 host 或无 token）；调用方据此引导用户 login。
var ErrNoToken = errors.New("client: not logged in")

// SecretStore 抽象凭据存取，测试注入内存实现、生产用 OS keyring。
type SecretStore interface {
	Save(host, token string) error
	Load(host string) (string, error)
	Delete(host string) error
}

const keyringService = "lumen" // OS keyring 里的 service 名，user = host

// KeyringStore 把 token 存进 OS keyring（Windows Credential Manager /
// macOS Keychain / Linux Secret Service），service 固定 "lumen"，user = host。
type KeyringStore struct{}

func (KeyringStore) Save(host, token string) error {
	return keyring.Set(keyringService, host, token)
}

func (KeyringStore) Load(host string) (string, error) {
	v, err := keyring.Get(keyringService, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNoToken
	}
	if err != nil {
		return "", err
	}
	return v, nil
}

// Delete 删除 host 的 token；条目不存在视为成功（幂等）。
func (KeyringStore) Delete(host string) error {
	err := keyring.Delete(keyringService, host)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}

// MemoryStore 是进程内 SecretStore（并发安全），仅测试用——绝不落盘。
type MemoryStore struct {
	mu      sync.Mutex
	secrets map[string]string
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{secrets: map[string]string{}}
}

func (m *MemoryStore) Save(host, token string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.secrets[host] = token
	return nil
}

func (m *MemoryStore) Load(host string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.secrets[host]
	if !ok {
		return "", ErrNoToken
	}
	return v, nil
}

func (m *MemoryStore) Delete(host string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.secrets, host)
	return nil
}

// ServerConfig 记录登录过的服务器地址（token 在 keyring，host 在本地文件）。
type ServerConfig struct {
	Host string `json:"host"`
}

func serverConfigPath() (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "server.json"), nil
}

// LoadServerConfig 读取 server.json；文件不存在返回空 Host（未配置）。
func LoadServerConfig() (ServerConfig, error) {
	path, err := serverConfigPath()
	if err != nil {
		return ServerConfig{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ServerConfig{}, nil
	}
	if err != nil {
		return ServerConfig{}, err
	}
	var sc ServerConfig
	if err := json.Unmarshal(data, &sc); err != nil {
		return ServerConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	return sc, nil
}

// SaveServerConfig 写 server.json（自动创建目录）。
func SaveServerConfig(sc ServerConfig) error {
	dir, err := configDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(sc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "server.json"), data, 0o644)
}

// LoadAuthWith 用给定 SecretStore 读取登录态：host 来自 server.json。
// 任一缺失返回 ErrNoToken。keyring 无 token 时回退 LUMEN_TOKEN 环境变量
// （调试/CI 用；优先级低于 keyring）。
func LoadAuthWith(store SecretStore) (host, token string, err error) {
	sc, err := LoadServerConfig()
	if err != nil {
		return "", "", err
	}
	if sc.Host == "" {
		return "", "", ErrNoToken
	}
	token, err = store.Load(sc.Host)
	if errors.Is(err, ErrNoToken) {
		if env := os.Getenv("LUMEN_TOKEN"); env != "" {
			return sc.Host, env, nil
		}
	}
	if err != nil {
		return "", "", err
	}
	return sc.Host, token, nil
}

// LoadAuth 是 LoadAuthWith(KeyringStore{}) 的便捷封装（生产路径）。
func LoadAuth() (host, token string, err error) {
	return LoadAuthWith(KeyringStore{})
}

// ClearAuthWith 清除指定 host 的登录态：删 keyring 条目并把 server.json 的
// host 置空。幂等：条目不存在视为成功（与 Delete 语义一致）。
func ClearAuthWith(store SecretStore, host string) error {
	if err := store.Delete(host); err != nil {
		return err
	}
	return SaveServerConfig(ServerConfig{Host: ""})
}

// ClearAuth 是 ClearAuthWith(KeyringStore{}) 的便捷封装（生产路径）。
func ClearAuth(host string) error {
	return ClearAuthWith(KeyringStore{}, host)
}

// SaveToken 保存登录态：token 进 keyring，host 进 server.json。
func SaveToken(host, token string) error {
	if err := (KeyringStore{}).Save(host, token); err != nil {
		return fmt.Errorf("store token in keyring: %w", err)
	}
	return SaveServerConfig(ServerConfig{Host: host})
}
