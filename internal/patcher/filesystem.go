package patcher

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
)

// instanceRoot 将解析后的实例路径与受约束的文件操作绑定；内部链接允许，外部链接拒绝。
type instanceRoot struct {
	path     string
	root     *os.Root
	modPatch bool
}

func openInstanceRoot(gameDir string) (*instanceRoot, error) {
	absolute, err := filepath.Abs(gameDir)
	if err != nil {
		return nil, err
	}
	canonical, err := filepath.EvalSymlinks(absolute)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	return &instanceRoot{path: canonical, root: root}, nil
}

func (r *instanceRoot) resolve(rel string) (string, error) {
	resolved, err := gamedir.ResolveTarget(r.path, filepath.FromSlash(rel), true)
	if err != nil {
		return "", err
	}
	if r.modPatch {
		top := strings.ToLower(strings.SplitN(filepath.ToSlash(resolved), "/", 2)[0])
		if top == "saves" || top == "journeymap" || top == "schematics" {
			return "", fmt.Errorf("补丁目标 %s 的链接指向禁止修改的目录 %s", rel, top)
		}
	}
	return resolved, nil
}

func (r *instanceRoot) stat(rel string) (os.FileInfo, error) {
	resolved, err := r.resolve(rel)
	if err != nil {
		return nil, err
	}
	return r.root.Stat(resolved)
}

func (r *instanceRoot) open(rel string) (*os.File, error) {
	resolved, err := r.resolve(rel)
	if err != nil {
		return nil, err
	}
	return r.root.Open(resolved)
}

func (r *instanceRoot) digest(rel string, git bool) (string, error) {
	f, err := r.open(rel)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("目标不是普通文件: %s", rel)
	}
	var h hash.Hash = sha256.New()
	if git {
		h = sha1.New()
		_, _ = fmt.Fprintf(h, "blob %d\x00", info.Size())
	}
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (r *instanceRoot) matches(rel, sha, gitSHA string) (bool, bool, error) {
	info, err := r.stat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	if !info.Mode().IsRegular() {
		return false, true, fmt.Errorf("目标不是普通文件: %s", rel)
	}
	expected := sha
	git := false
	if expected == "" {
		expected = gitSHA
		git = true
	}
	if expected == "" {
		return false, true, nil
	}
	actual, err := r.digest(rel, git)
	if err != nil {
		return false, true, err
	}
	return strings.EqualFold(actual, strings.TrimPrefix(strings.ToLower(expected), "sha256:")), true, nil
}

// checkWritableTarget 只检查将要变化的文件；未变化的只读文件仍可正常跳过。
func (r *instanceRoot) checkWritableTarget(rel string) error {
	info, err := r.stat(rel)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("检查目标 %s 失败: %w", rel, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("目标不是普通文件: %s", rel)
	}
	if info.Mode().Perm()&0222 == 0 {
		return fmt.Errorf("目标文件为只读，请先自行调整权限: %s", rel)
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// writeStream 在目标同目录完成临时写入后替换；失败不删除原目标，也不修改其权限。
func (r *instanceRoot) writeStream(ctx context.Context, rel string, source io.Reader, incremental bool) (fileWriteOutcome, error) {
	resolved, err := r.resolve(rel)
	if err != nil {
		return 0, err
	}
	localSHA := ""
	existed := false
	if info, statErr := r.root.Stat(resolved); statErr == nil {
		if !info.Mode().IsRegular() {
			return 0, fmt.Errorf("目标不是普通文件: %s", rel)
		}
		existed = true
		if incremental {
			localSHA, err = r.digest(rel, false)
			if err != nil {
				return 0, err
			}
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return 0, statErr
	}
	if err = r.root.MkdirAll(filepath.Dir(resolved), 0755); err != nil {
		return 0, err
	}
	tempRel := filepath.Join(filepath.Dir(resolved), ".yagp-extract-"+rand.Text())
	tmp, err := r.root.OpenFile(tempRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return 0, err
	}
	defer r.root.Remove(tempRel)
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(tmp, h), contextReader{ctx, source})
	closeErr := tmp.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if incremental && existed && strings.EqualFold(localSHA, hex.EncodeToString(h.Sum(nil))) {
		return fileUnchanged, nil
	}
	if err = r.checkWritableTarget(rel); err != nil {
		return 0, err
	}
	if err = ctx.Err(); err != nil {
		return 0, err
	}
	if err = r.root.Rename(tempRel, resolved); err != nil {
		return 0, fmt.Errorf("替换文件 %s 失败: %w", rel, err)
	}
	if existed {
		return fileUpdated, nil
	}
	return fileAdded, nil
}

func (r *instanceRoot) remove(rel string) error {
	// 验证最终链接的目标边界，但删除的是链接本身，不能误删其内部目标。
	if _, err := r.resolve(rel); err != nil {
		return err
	}
	resolved, err := gamedir.ResolveTarget(r.path, filepath.FromSlash(rel), false)
	if err != nil {
		return err
	}
	return r.root.Remove(resolved)
}

// removalEntries 记录将被移除的目录项；不能跟随最后一层链接，否则会把删链接误作删目标。
func (r *instanceRoot) removalEntries(names []string) (map[string]string, error) {
	entries := make(map[string]string, len(names))
	for _, name := range names {
		rel := "mods/" + name
		resolved, err := gamedir.ResolveTarget(r.path, filepath.FromSlash(rel), false)
		if err != nil {
			return nil, err
		}
		entries[instancePathKey(resolved)] = rel
	}
	return entries, nil
}

func instancePathKey(rel string) string {
	rel = filepath.Clean(rel)
	if runtime.GOOS == "windows" {
		return strings.ToLower(rel)
	}
	return rel
}

// checkRemovalDependency 检查保留文件及其文件链接链，不允许清理使它成为断链。
// 只比较本次固定删除项，不尝试推导任意文件依赖或自动改写用户链接。
func (r *instanceRoot) checkRemovalDependency(rel string, removals map[string]string) error {
	if len(removals) == 0 {
		return nil
	}
	if _, err := r.resolve(rel); err != nil {
		return err
	}
	current, err := gamedir.ResolveTarget(r.path, filepath.FromSlash(rel), false)
	if err != nil {
		return err
	}
	visited := make(map[string]bool)
	for {
		key := instancePathKey(current)
		if removed, exists := removals[key]; exists {
			return fmt.Errorf("保留文件 %s 依赖待删除文件 %s，请先调整实例内链接", rel, removed)
		}
		if visited[key] {
			return fmt.Errorf("文件 %s 的链接链在检查期间形成循环", rel)
		}
		visited[key] = true
		info, err := r.root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return nil
		}
		target, err := r.root.Readlink(current)
		if err != nil {
			return err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(r.path, filepath.Dir(current), target)
		}
		// 先规整父目录的链接及 Windows 短路径别名；保留最终链接项，才能识别删除依赖。
		parent, err := filepath.EvalSymlinks(filepath.Dir(target))
		if err != nil {
			return err
		}
		target = filepath.Join(parent, filepath.Base(target))
		relative, err := filepath.Rel(r.path, target)
		if err != nil {
			return err
		}
		current, err = gamedir.ResolveTarget(r.path, relative, false)
		if err != nil {
			return err
		}
	}
}
