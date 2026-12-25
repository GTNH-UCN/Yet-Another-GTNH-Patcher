package patcher

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type backupEntry struct {
	Path           string `json:"path"`
	Action         string `json:"action"`
	OriginalSHA256 string `json:"original_sha256,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	OriginalLink   string `json:"original_link,omitempty"`
	ResolvedPath   string `json:"resolved_path,omitempty"`
	OriginalMode   uint32 `json:"original_mode,omitempty"`
	Status         string `json:"status"`
}

type backupJournal struct {
	SchemaVersion int           `json:"schema_version"`
	Revision      string        `json:"revision"`
	Status        string        `json:"status"`
	Error         string        `json:"error,omitempty"`
	Entries       []backupEntry `json:"entries"`
	root          *instanceRoot
	rel           string
	absolutePath  string
}

func (j *backupJournal) save() error {
	if j.rel == "" {
		return nil
	}
	body, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	// 操作日志必须在取消后仍可记录失败状态，因此使用独立上下文。
	_, err = j.root.writeStream(context.Background(), j.rel+"/journal.json", strings.NewReader(string(body)+"\n"), false)
	return err
}
func (j *backupJournal) before(rel string) error {
	for i := range j.Entries {
		if j.Entries[i].Path == rel {
			j.Entries[i].Status = "applying"
			return j.save()
		}
	}
	return nil
}
func (j *backupJournal) after(rel string) error {
	for i := range j.Entries {
		if j.Entries[i].Path == rel {
			j.Entries[i].Status = "applied"
			return j.save()
		}
	}
	return nil
}
func (j *backupJournal) finish(status, message string) error {
	j.Status, j.Error = status, message
	return j.save()
}

// backup 在任何游戏文件写入前复制原内容；链接保持不动，日志记录人工恢复所需的链接目标。
func (p *PreparedModPatch) backup(ctx context.Context, pending []stagedFile, deleted []string, ignoreChanged bool) (*backupJournal, error) {
	journal := &backupJournal{SchemaVersion: 1, Revision: p.check.RemoteVersion, Status: "prepared", root: p.root}
	originals := map[string]fileIdentity{}
	for _, file := range pending {
		id := p.targets[file.entry.Path]
		action := "add"
		if id.info != nil {
			action = "replace"
		}
		journal.Entries = append(journal.Entries, backupEntry{Path: file.entry.Path, Action: action, ExpectedSHA256: file.entry.SHA256, Status: "pending"})
		originals[file.entry.Path] = id
	}
	for _, name := range deleted {
		rel := "mods/" + name
		journal.Entries = append(journal.Entries, backupEntry{Path: rel, Action: "delete", Status: "pending"})
		originals[rel] = p.local[name]
	}
	if ignoreChanged {
		journal.Entries = append(journal.Entries, backupEntry{Path: IgnorePath, Action: "ignore", Status: "pending"})
		originals[IgnorePath] = p.ignoreIdentity
	}
	if len(journal.Entries) == 0 {
		return journal, nil
	}
	// 备份根不允许链接，避免人工恢复资料写到游戏加载目录或其他实例。
	info, err := p.root.root.Lstat(".yagp-backups")
	if err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return nil, errors.New(".yagp-backups 必须是实例内的普通目录")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err = p.root.root.MkdirAll(".yagp-backups", 0755); err != nil {
		return nil, err
	}
	journal.rel = ".yagp-backups/" + time.Now().UTC().Format("20060102T150405Z") + "-" + rand.Text()
	if err = p.root.root.Mkdir(journal.rel, 0755); err != nil {
		return nil, err
	}
	journal.absolutePath = filepath.Join(p.root.path, filepath.FromSlash(journal.rel))
	for i := range journal.Entries {
		if err = ctx.Err(); err != nil {
			return journal, err
		}
		entry := &journal.Entries[i]
		id := originals[entry.Path]
		if id.info == nil {
			continue
		}
		entry.OriginalSHA256, entry.OriginalLink, entry.ResolvedPath, entry.OriginalMode = id.digest, id.link, filepath.ToSlash(id.resolved), uint32(id.info.Mode())
		original, e := p.root.open(entry.Path)
		if e != nil {
			return journal, e
		}
		backupRel := journal.rel + "/files/" + entry.Path
		_, e = p.root.writeStream(ctx, backupRel, original, false)
		e = errors.Join(e, original.Close())
		if e != nil {
			return journal, fmt.Errorf("备份文件 %s 失败: %w", entry.Path, e)
		}
		digest, e := p.root.digest(ctx, backupRel)
		if e != nil {
			return journal, e
		}
		if digest != id.digest {
			return journal, fmt.Errorf("备份期间文件 %s 已变化", entry.Path)
		}
	}
	if err = journal.save(); err != nil {
		return journal, err
	}
	instructions := "此目录由 YAGP 在同步前创建。请先关闭游戏并阅读 journal.json。\nfiles/ 中保存覆盖或删除前的内容，路径相对游戏实例根目录。\n人工恢复：根据日志逐项核对现状，恢复原文件；add 操作原先没有文件，不可直接覆盖用户后来新增的内容。\noriginal_link 非空时原文件是符号链接，resolved_path 是其原目标；不要把备份内容误写成链接本身。\n状态 applying 表示操作可能已经完成但日志尚未更新，必须核对实际文件。\n此备份不包含世界存档，也不自动回滚或自动清理。\n"
	_, err = p.root.writeStream(ctx, journal.rel+"/恢复说明.txt", strings.NewReader(instructions), false)
	return journal, err
}
