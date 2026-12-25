package patcher

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"os"
	"time"
)

const (
	// StateFileName 是实例内的版本记录文件，与用户偏好配置分开存放。
	StateFileName = ".yagp-state.json"
)

// InstanceState 保存在具体 .minecraft（或隔离实例）目录下，记录该整合包已应用的补丁版本快照。
// 它不是文件备份或实例锁；完整清单同步仍须核对本地文件内容，不能只信任版本记录。
type InstanceState struct {
	TranslationTag       string    `json:"translation_tag,omitempty"`
	TranslationAsset     string    `json:"translation_asset,omitempty"`
	TranslationDigest    string    `json:"translation_digest,omitempty"`
	TranslationUpdatedAt time.Time `json:"translation_updated_at,omitempty"`
	TranslationPending   bool      `json:"translation_pending,omitempty"` // 已通过预检，尚未成功写完汉化

	ModPatchRepo      string    `json:"mod_patch_repo,omitempty"`
	ModPatchVersion   string    `json:"mod_patch_version,omitempty"`
	ModPatchUpdatedAt time.Time `json:"mod_patch_updated_at,omitempty"`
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
	return root.loadState()
}

func (root *instanceRoot) loadState() (InstanceState, error) {
	var st InstanceState
	if err := checkStateTarget(root); err != nil {
		return st, err
	}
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
	if jsontext.Value(data).Kind() != '{' || !jsontext.Value(data).IsValid() {
		return st, errors.New(".yagp-state.json 必须是有效的 UTF-8 JSON 对象，且字段不能重复")
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return InstanceState{}, err
	}
	return st, nil
}

// SaveState 先写入同目录临时文件，再重命名替换 .yagp-state.json。
// 调用方负责串行写入同一实例；保存状态不回滚此前已应用的补丁文件。
func SaveState(gameDir string, st InstanceState) error {
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return err
	}
	defer root.root.Close()
	return root.saveState(st)
}

func (root *instanceRoot) saveState(st InstanceState) error {
	if err := root.checkInstance(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	if err = checkStateTarget(root); err != nil {
		return err
	}
	_, err = root.writeStream(context.Background(), StateFileName, bytes.NewReader(data), true)
	return err
}

// 状态文件独占自己的目录项，不能通过链接覆盖游戏内容或备份。
func checkStateTarget(root *instanceRoot) error {
	info, err := root.root.Lstat(StateFileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("实例状态文件不能是符号链接")
	}
	if !info.Mode().IsRegular() {
		return errors.New("实例状态文件必须是普通文件")
	}
	return nil
}
