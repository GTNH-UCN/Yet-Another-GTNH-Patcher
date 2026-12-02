package patcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"
)

const (
	// StateFileName 是实例内的版本记录文件，与用户偏好配置分开存放。
	StateFileName = ".yagp-state.json"
	// ManagedSuffix 是受管 jar 的固定结尾，__yagp__ 位于原 .jar 扩展名前。
	ManagedSuffix = "__yagp__.jar"
	// legacyManagedPrefix 仅用于清理历史受管文件，新的远端文件必须采用后缀规则。
	legacyManagedPrefix = "__yagp__"
)

// InstanceState 保存在具体 .minecraft（或隔离实例）目录下，记录该整合包已应用的补丁版本快照。
// 它不是文件备份或实例锁；Release 同步仍须核对本地文件内容，不能只信任版本记录。
type InstanceState struct {
	TranslationTag       string    `json:"translation_tag,omitempty"`
	TranslationAsset     string    `json:"translation_asset,omitempty"`
	TranslationDigest    string    `json:"translation_digest,omitempty"`
	TranslationUpdatedAt time.Time `json:"translation_updated_at,omitempty"`

	ModPatchRepo      string    `json:"mod_patch_repo,omitempty"`
	ModPatchVersion   string    `json:"mod_patch_version,omitempty"`
	ModPatchUpdatedAt time.Time `json:"mod_patch_updated_at,omitempty"`
	ManagedMods       []string  `json:"managed_mods,omitempty"`
}

// LoadState 读取目标游戏目录下的 .yagp-state.json；若尚未生成则返回空状态。
func LoadState(gameDir string) (InstanceState, error) {
	var st InstanceState
	root, err := openInstanceRoot(gameDir)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	defer root.root.Close()
	resolved, err := root.resolve(StateFileName)
	if err != nil {
		return st, err
	}
	data, err := root.root.ReadFile(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return InstanceState{}, err
	}
	return st, nil
}

// SaveState 先写入同目录临时文件，再重命名替换 .yagp-state.json。
// 调用方负责串行写入同一实例；保存状态不回滚此前已应用的补丁文件。
func SaveState(gameDir string, st InstanceState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return err
	}
	defer root.root.Close()
	_, err = root.writeStream(context.Background(), StateFileName, bytes.NewReader(data), true)
	return err
}
