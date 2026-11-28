// MCP 密钥槽值（主设计 §7.8）：OS keyring service "lumen"，键名
// secret:<shareID>:<槽名>，与 token 的 user=host 键互不冲突。keyring 取不到
// 时查进程环境变量 LUMEN_SECRET_<槽名>（CI 与无 keyring 环境的兜底）。
// 卸载保留已录值；lumen secret rm 走 DeleteSecret。
package client

import (
	"fmt"
	"os"
	"strings"
)

// SecretKeyringName 是一条槽值在 keyring 里的 user 键。
func SecretKeyringName(shareID, slot string) string {
	return fmt.Sprintf("secret:%s:%s", shareID, slot)
}

// SecretEnvName 是槽值的环境变量名。
func SecretEnvName(slot string) string {
	return "LUMEN_SECRET_" + slot
}

// LoadSecret 按 keyring → 环境变量的顺序取槽值；都没有返回 ("", nil)，调用方
// 据此把安装记成 needs_secret。keyring 取不到条目（KeyringStore.Load 把
// go-keyring 的 ErrNotFound 映射成 ErrNoToken）与 keyring 服务整体不可用都落
// 环境变量：前者是常规路径；后者静默兜底——本包没有 logger，取值路径也不该
// 因 keyring 故障而报错（缺值最终以 needs_secret 状态显形，录入时的
// SaveSecret 会把 keyring 故障如实上抛），不在安装循环里吞掉整轮 tick。
func LoadSecret(shareID, slot string) (string, error) {
	if v, err := (KeyringStore{}).Load(SecretKeyringName(shareID, slot)); err == nil && v != "" {
		return v, nil
	}
	if v := strings.TrimSpace(os.Getenv(SecretEnvName(slot))); v != "" {
		return v, nil
	}
	return "", nil
}

// SaveSecret 存槽值进 keyring。
func SaveSecret(shareID, slot, value string) error {
	return (KeyringStore{}).Save(SecretKeyringName(shareID, slot), value)
}

// DeleteSecret 删槽值。不存在不报错（KeyringStore.Delete 幂等）。
func DeleteSecret(shareID, slot string) error {
	return (KeyringStore{}).Delete(SecretKeyringName(shareID, slot))
}
