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
	open    func() (io.ReadCloser, error)
}

// ExtractArchive 自动识别 .7z 或 .zip 格式并安全解压覆盖至 destDir。
func ExtractArchive(ctx context.Context, archivePath, destDir string, opts ExtractOptions) (SyncStats, error) {
	lower := strings.ToLower(archivePath)
	switch {
	case strings.HasSuffix(lower, ".7z"):
		return extract7z(ctx, archivePath, destDir, opts)
	case strings.HasSuffix(lower, ".zip"):
		return extractZip(ctx, archivePath, destDir, opts)
	default:
		// 按文件魔数探测
		magic := make([]byte, 6)
		if f, err := os.Open(archivePath); err == nil {
			_, _ = io.ReadFull(f, magic)
			_ = f.Close()
		}
		if bytes.HasPrefix(magic, []byte{'7', 'z', 0xBC, 0xAF, 0x27, 0x1C}) {
			return extract7z(ctx, archivePath, destDir, opts)
		}
		if bytes.HasPrefix(magic, []byte{'P', 'K', 0x03, 0x04}) {
			return extractZip(ctx, archivePath, destDir, opts)
		}
		return SyncStats{}, fmt.Errorf("不支持的压缩包格式: %s", filepath.Base(archivePath))
	}
}

func extract7z(ctx context.Context, archivePath, destDir string, opts ExtractOptions) (SyncStats, error) {
	r, err := sevenzip.OpenReader(archivePath)
	if err != nil {
		return SyncStats{}, fmt.Errorf("打开 7z 压缩包失败: %w", err)
	}
	defer r.Close()

	entries := make([]archiveEntry, 0, len(r.File))
	for _, f := range r.File {
		fileRef := f
		entries = append(entries, archiveEntry{
			relPath: normalizeArchivePath(fileRef.Name),
			isDir:   fileRef.FileInfo().IsDir(),
			open:    fileRef.Open,
		})
	}
	return applyArchiveEntries(ctx, entries, destDir, opts)
}

func extractZip(ctx context.Context, archivePath, destDir string, opts ExtractOptions) (SyncStats, error) {
	r, err := zip.OpenReader(archivePath)
	if err != nil {
		return SyncStats{}, fmt.Errorf("打开 zip 压缩包失败: %w", err)
	}
	defer r.Close()

	entries := make([]archiveEntry, 0, len(r.File))
	for _, f := range r.File {
		fileRef := f
		entries = append(entries, archiveEntry{
			relPath: normalizeArchivePath(fileRef.Name),
			isDir:   fileRef.FileInfo().IsDir(),
			open:    fileRef.Open,
		})
	}
	return applyArchiveEntries(ctx, entries, destDir, opts)
}

func applyArchiveEntries(ctx context.Context, entries []archiveEntry, destDir string, opts ExtractOptions) (SyncStats, error) {
	var stats SyncStats
	destRootAbs, err := filepath.Abs(destDir)
	if err != nil {
		return stats, err
	}

	stripPrefix := detectSingleWrapperPrefix(entries)

	// 统计实际文件条目总数以报告准确进度
	fileTotal := 0
	for _, e := range entries {
		if !e.isDir && trimWrapper(e.relPath, stripPrefix) != "" {
			fileTotal++
		}
	}

	processed := 0
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return stats, err
		}

		rel := trimWrapper(e.relPath, stripPrefix)
		if rel == "" {
			continue
		}

		if err := validateRelPath(rel); err != nil {
			return stats, err
		}

		if e.isDir {
			targetDir, err := safeJoin(destRootAbs, rel)
			if err != nil {
				return stats, err
			}
			if err := os.MkdirAll(targetDir, 0o755); err != nil {
				return stats, err
			}
			continue
		}

		processed++
		if opts.ExcludeRootDocs && isExcludedRootDoc(rel) {
			stats.Skipped++
			if opts.OnProgress != nil {
				opts.OnProgress(processed, fileTotal, rel)
			}
			continue
		}

		// 记录压缩包中归属 __yagp__ 托管的模组文件名
		if modName, ok := extractManagedModName(rel); ok {
			stats.ModFiles = append(stats.ModFiles, modName)
		}

		targetPath, err := safeJoin(destRootAbs, rel)
		if err != nil {
			return stats, err
		}

		rc, err := e.open()
		if err != nil {
			return stats, fmt.Errorf("读取压缩条目 %s 失败: %w", rel, err)
		}
		action, werr := writeStreamAtomic(targetPath, rc, opts.IncrementalHash)
		_ = rc.Close()
		if werr != nil {
			return stats, fmt.Errorf("写入文件 %s 失败: %w", rel, werr)
		}

		switch action {
		case fileAdded:
			stats.Added++
		case fileUpdated:
			stats.Updated++
		case fileUnchanged:
			stats.Unchanged++
		}

		if opts.OnProgress != nil {
			opts.OnProgress(processed, fileTotal, rel)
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

// writeStreamAtomic 将数据流安全写入目标路径；若 incremental 为 true 且本地文件存在且 SHA-256 相同，则跳过覆写。
func writeStreamAtomic(targetPath string, r io.Reader, incremental bool) (fileWriteOutcome, error) {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return 0, err
	}

	localSHA, existed := "", false
	if st, err := os.Stat(targetPath); err == nil && !st.IsDir() {
		existed = true
		if incremental {
			if h, herr := FileSHA256(targetPath); herr == nil {
				localSHA = h
			}
		}
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".yagp-extract-*")
	if err != nil {
		return 0, err
	}
	tmpPath := tmpFile.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmpFile.Close()
		}
		_ = os.Remove(tmpPath)
	}()

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, hasher), r); err != nil {
		return 0, err
	}
	if err := tmpFile.Close(); err != nil {
		return 0, err
	}
	closed = true

	if incremental && existed && localSHA != "" {
		newSHA := hex.EncodeToString(hasher.Sum(nil))
		if strings.EqualFold(localSHA, newSHA) {
			return fileUnchanged, nil
		}
	}

	if err := os.Chmod(tmpPath, 0o644); err != nil && !os.IsPermission(err) {
		// Windows 上 Chmod 行为有限，忽略非致命权限差异
	}
	if err := replaceFile(tmpPath, targetPath); err != nil {
		return 0, err
	}

	if existed {
		return fileUpdated, nil
	}
	return fileAdded, nil
}

// replaceFile 在跨平台环境下覆盖目标文件（兼容 Windows 目标只读或已存在情形）。
func replaceFile(srcTmp, dst string) error {
	if err := os.Rename(srcTmp, dst); err == nil {
		return nil
	}
	_ = os.Chmod(dst, 0o644)
	_ = os.Remove(dst)
	return os.Rename(srcTmp, dst)
}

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

func safeJoin(destRootAbs, rel string) (string, error) {
	if err := validateRelPath(rel); err != nil {
		return "", err
	}
	joined := filepath.Join(destRootAbs, filepath.FromSlash(rel))
	joinedAbs, err := filepath.Abs(joined)
	if err != nil {
		return "", err
	}
	prefix := destRootAbs
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	if joinedAbs != destRootAbs && !strings.HasPrefix(joinedAbs, prefix) {
		return "", fmt.Errorf("安全拦截：目标路径越出游戏目录 (%s)", rel)
	}
	return joinedAbs, nil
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
		return firstSeg + "/"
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
