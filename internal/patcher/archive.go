package patcher

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bodgit/sevenzip"
)

// ExtractOptions 控制压缩包解压与增量写入行为。
type ExtractOptions struct {
	ExcludeRootDocs bool // 过滤压缩包根目录下的说明文件（如 看我.md、GTNH介绍.txt）
	IncrementalHash bool // 写入前先比对本地 SHA-256，内容一致则跳过磁盘覆写
	OnProgress      func(processed, total int, currentRel string)
}

// SyncStats 统计一次解压或增量同步的文件变更明细。
type SyncStats struct {
	Added         int
	Updated       int
	Unchanged     int
	Removed       int
	LegacyRemoved int // 经本次确认后删除的手动安装附属 Mod 数量
	Skipped       int
	ModFiles      []string // 远端声明或包内携带的全部 mods/*__yagp__.jar 文件名（仅文件名）
}

var excludedRootDocNames = map[string]struct{}{
	"看我.md":       {},
	"gtnh介绍.txt":  {},
	"readme.md":   {},
	"readme.txt":  {},
	"license":     {},
	"license.txt": {},
}

var knownMCRootEntries = map[string]struct{}{
	"config":        {},
	"mods":          {},
	"scripts":       {},
	"resources":     {},
	"resourcepacks": {},
	"shaderpacks":   {},
	"saves":         {},
	"journeymap":    {},
	"schematics":    {},
}

type archiveEntry struct {
	relPath string
	isDir   bool
	skipped bool
	open    func() (io.ReadCloser, error)
}

// ExtractArchive 校验归档目录后解压；每个文件替换失败时保留该文件原内容。
func ExtractArchive(ctx context.Context, archivePath, destDir string, opts ExtractOptions) (SyncStats, error) {
	entries, closer, err := readArchiveEntries(archivePath)
	if err != nil {
		return SyncStats{}, err
	}
	defer closer.Close()
	entries, err = prepareArchiveEntries(entries, opts, false)
	if err != nil {
		return SyncStats{}, err
	}
	if err = os.MkdirAll(destDir, 0755); err != nil {
		return SyncStats{}, err
	}
	root, err := openInstanceRoot(destDir)
	if err != nil {
		return SyncStats{}, err
	}
	defer root.root.Close()
	if err = preflightArchiveTargets(ctx, root, entries, opts.IncrementalHash); err != nil {
		return SyncStats{}, err
	}
	return applyPreparedArchiveEntries(ctx, root, entries, opts)
}

// readArchiveEntries 保持归档句柄打开，调用方必须关闭返回的资源。
func readArchiveEntries(archivePath string) ([]archiveEntry, io.Closer, error) {
	lower := strings.ToLower(archivePath)
	if !strings.HasSuffix(lower, ".7z") && !strings.HasSuffix(lower, ".zip") {
		f, err := os.Open(archivePath)
		if err != nil {
			return nil, nil, err
		}
		magic := make([]byte, 6)
		_, _ = io.ReadFull(f, magic)
		f.Close()
		if bytes.HasPrefix(magic, []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}) {
			lower = ".7z"
		} else if bytes.HasPrefix(magic, []byte{'P', 'K'}) {
			lower = ".zip"
		}
	}
	var entries []archiveEntry
	var closer io.Closer
	if strings.HasSuffix(lower, ".7z") {
		r, err := sevenzip.OpenReader(archivePath)
		if err != nil {
			return nil, nil, err
		}
		closer = r
		for _, f := range r.File {
			entries = append(entries, archiveEntry{relPath: f.Name, isDir: f.FileInfo().IsDir(), open: f.Open})
		}
	} else if strings.HasSuffix(lower, ".zip") {
		r, err := zip.OpenReader(archivePath)
		if err != nil {
			return nil, nil, err
		}
		closer = r
		for _, f := range r.File {
			entries = append(entries, archiveEntry{relPath: f.Name, isDir: f.FileInfo().IsDir(), open: f.Open})
		}
	} else {
		return nil, nil, fmt.Errorf("不支持的压缩包格式: %s", filepath.Base(archivePath))
	}
	for i := range entries {
		raw := strings.ReplaceAll(entries[i].relPath, `\`, "/")
		if err := validateRelPath(raw); err != nil {
			closer.Close()
			return nil, nil, err
		}
		entries[i].relPath = normalizeArchivePath(raw)
	}
	return entries, closer, nil
}

func prepareArchiveEntries(entries []archiveEntry, opts ExtractOptions, modPatch bool) ([]archiveEntry, error) {
	prefix := detectSingleWrapperPrefix(entries)
	var prepared []archiveEntry
	for _, e := range entries {
		e.relPath = trimWrapper(e.relPath, prefix)
		if e.relPath == "" {
			continue
		}
		if err := validatePortablePath(e.relPath); err != nil {
			return nil, err
		}
		e.skipped = (modPatch && !isPatchPayload(e.relPath, e.isDir)) || (opts.ExcludeRootDocs && !e.isDir && isExcludedRootDoc(e.relPath))
		prepared = append(prepared, e)
	}
	if err := validateArchivePaths(prepared); err != nil {
		return nil, err
	}
	if modPatch {
		files := 0
		for _, e := range prepared {
			if !e.isDir && !e.skipped {
				files++
			}
		}
		if files == 0 {
			return nil, errors.New("补丁归档不包含可同步文件")
		}
	}
	return prepared, nil
}

func preflightArchiveTargets(ctx context.Context, root *instanceRoot, entries []archiveEntry, incremental bool) error {
	resolvedFiles := make(map[string]string)
	for _, e := range entries {
		if e.skipped {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		resolved, err := root.resolve(e.relPath)
		if err != nil {
			return fmt.Errorf("检查路径 %s 失败: %w", e.relPath, err)
		}
		if e.isDir {
			info, err := root.root.Stat(resolved)
			if err == nil && !info.IsDir() {
				return fmt.Errorf("目录目标已是文件: %s", e.relPath)
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			continue
		}
		key := strings.ToLower(resolved)
		if previous, ok := resolvedFiles[key]; ok {
			return fmt.Errorf("补丁路径指向同一目标: %s 与 %s", previous, e.relPath)
		}
		resolvedFiles[key] = e.relPath
		info, err := root.root.Stat(resolved)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("目标不是普通文件: %s", e.relPath)
		}
		if info.Mode().Perm()&0222 != 0 {
			continue
		}
		if !incremental {
			return fmt.Errorf("目标文件为只读，请先自行调整权限: %s", e.relPath)
		}
		// 只读且内容未变无需覆写；只对这一分支读取归档内容。
		local, err := root.digest(e.relPath, false)
		if err != nil {
			return err
		}
		reader, err := e.open()
		if err != nil {
			return err
		}
		h := sha256.New()
		_, err = io.Copy(h, contextReader{ctx, reader})
		closeErr := reader.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if local != hex.EncodeToString(h.Sum(nil)) {
			return fmt.Errorf("目标文件为只读，请先自行调整权限: %s", e.relPath)
		}
	}
	return nil
}

func applyPreparedArchiveEntries(ctx context.Context, root *instanceRoot, entries []archiveEntry, opts ExtractOptions) (SyncStats, error) {
	var stats SyncStats
	total := 0
	for _, e := range entries {
		if !e.isDir {
			total++
		}
	}
	processed := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		rel := e.relPath
		if e.isDir {
			if e.skipped {
				continue
			}
			resolved, err := root.resolve(rel)
			if err != nil {
				return stats, err
			}
			if err = root.root.MkdirAll(resolved, 0755); err != nil {
				return stats, err
			}
			continue
		}
		processed++
		if e.skipped || (opts.ExcludeRootDocs && isExcludedRootDoc(rel)) {
			stats.Skipped++
		} else {
			if name, ok := extractManagedModName(rel); ok {
				stats.ModFiles = append(stats.ModFiles, name)
			}
			reader, err := e.open()
			if err != nil {
				return stats, fmt.Errorf("读取归档文件 %s 失败: %w", rel, err)
			}
			action, err := root.writeStream(ctx, rel, reader, opts.IncrementalHash)
			closeErr := reader.Close()
			if err != nil {
				return stats, fmt.Errorf("写入文件 %s 失败: %w", rel, err)
			}
			if closeErr != nil {
				return stats, fmt.Errorf("关闭归档文件 %s 失败: %w", rel, closeErr)
			}
			switch action {
			case fileAdded:
				stats.Added++
			case fileUpdated:
				stats.Updated++
			case fileUnchanged:
				stats.Unchanged++
			}
		}
		if opts.OnProgress != nil {
			opts.OnProgress(processed, total, rel)
		}
	}
	return stats, nil
}

type fileWriteOutcome int

const (
	fileAdded fileWriteOutcome = iota
	fileUpdated
	fileUnchanged
)

// FileSHA256 计算本地文件的十六进制小写 SHA-256。
func FileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileGitBlobSHA1 计算本地文件对应的 Git Blob SHA-1（"blob <size>\x00<content>"），供 Git Tree 模式零流量比对。
func FileGitBlobSHA1(filePath string) (string, error) {
	st, err := os.Stat(filePath)
	if err != nil {
		return "", err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", st.Size())
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func normalizeArchivePath(raw string) string {
	s := strings.ReplaceAll(raw, "\\", "/")
	s = strings.TrimPrefix(s, "./")
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return ""
	}
	return path.Clean(s)
}

func validateRelPath(rel string) error {
	if rel == "" || rel == "." {
		return errors.New("空的相对路径")
	}
	if strings.HasPrefix(rel, "/") || strings.Contains(rel, ":") {
		return fmt.Errorf("拒绝非法绝对或盘符路径: %s", rel)
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." {
			return fmt.Errorf("拒绝越界路径条目: %s", rel)
		}
	}
	return nil
}

// detectSingleWrapperPrefix 检测压缩包是否被单层非游戏目录包裹（例如 patch-2026-12-01/config/...），若是则自动剥离外层目录。
func detectSingleWrapperPrefix(entries []archiveEntry) string {
	firstSeg := ""
	hasNested := false
	for _, e := range entries {
		if e.relPath == "" {
			continue
		}
		parts := strings.SplitN(e.relPath, "/", 2)
		seg := parts[0]
		if _, isKnown := knownMCRootEntries[strings.ToLower(seg)]; isKnown {
			return ""
		}
		if strings.HasSuffix(strings.ToLower(seg), ".lang") {
			return ""
		}
		if firstSeg == "" {
			firstSeg = seg
		} else if firstSeg != seg {
			return ""
		}
		if len(parts) == 2 && parts[1] != "" {
			hasNested = true
		} else if !e.isDir {
			// 顶层直接是单文件而非包裹目录
			return ""
		}
	}
	if firstSeg != "" && hasNested {
		for _, e := range entries {
			inner := strings.TrimPrefix(e.relPath, firstSeg+"/")
			child := strings.SplitN(inner, "/", 2)[0]
			if _, ok := knownMCRootEntries[strings.ToLower(child)]; ok {
				return firstSeg + "/"
			}
			if strings.HasSuffix(strings.ToLower(child), ".lang") {
				return firstSeg + "/"
			}
		}
	}
	return ""
}

func trimWrapper(rel, wrapperPrefix string) string {
	if wrapperPrefix == "" {
		return rel
	}
	if rel == strings.TrimSuffix(wrapperPrefix, "/") {
		return ""
	}
	return strings.TrimPrefix(rel, wrapperPrefix)
}

func isExcludedRootDoc(rel string) bool {
	if strings.Contains(rel, "/") {
		return false
	}
	_, blocked := excludedRootDocNames[strings.ToLower(rel)]
	return blocked
}

func extractManagedModName(rel string) (string, bool) {
	parts := strings.Split(rel, "/")
	if len(parts) != 2 || !strings.EqualFold(parts[0], "mods") {
		return "", false
	}
	name := parts[1]
	if len(name) > len(ManagedSuffix) && strings.HasSuffix(name, ManagedSuffix) && !strings.ContainsAny(name, `/\`) {
		return name, true
	}
	return "", false
}

// isLegacyManagedModName 仅识别旧版前缀 jar，用于同步成功后淘汰旧命名。
func isLegacyManagedModName(name string) bool {
	return strings.HasPrefix(name, legacyManagedPrefix) &&
		strings.HasSuffix(name, ".jar") &&
		len(name) > len(legacyManagedPrefix)+len(".jar") &&
		!strings.ContainsAny(name, `/\`)
}
