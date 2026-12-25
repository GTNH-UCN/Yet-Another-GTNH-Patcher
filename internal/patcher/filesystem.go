package patcher

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
)

// instanceRoot 将解析后的实例路径与受约束的文件操作绑定；内部链接允许，外部链接拒绝。
type instanceRoot struct {
	path    string
	root    *os.Root
	aliases map[string]string // 受保护目录名 → 实例内的真实目录
}

func openInstanceRoot(gameDir string) (*instanceRoot, error) {
	absolute, err := filepath.Abs(gameDir)
	if err != nil {
		return nil, err
	}
	canonical, err := gamedir.ResolveExistingPath(absolute)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(canonical)
	if err != nil {
		return nil, err
	}
	return &instanceRoot{path: canonical, root: root}, nil
}

// 目录句柄仍可能指向已被移走的实例。重新按路径解析链接或保存状态前先核对身份。
func (r *instanceRoot) checkInstance() error {
	held, err := r.root.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Stat(r.path)
	if err != nil {
		return err
	}
	if !os.SameFile(held, current) {
		return fmt.Errorf("实例目录已被替换，请重新选择游戏目录: %s", r.path)
	}
	return nil
}

// 两个入口可能同时指向 shared 等普通目录，单看目标路径的第一段无法识别。
// 每轮预检重新解析这些根链接，避免对每个资源重复打开目录句柄。
func (r *instanceRoot) checkLayout() error {
	if err := r.checkInstance(); err != nil {
		return err
	}
	r.aliases = make(map[string]string)
	for _, name := range []string{"saves", "journeymap", "schematics", "config", "scripts", "resources", "resourcepacks", "shaderpacks"} {
		path := filepath.Join(r.path, name)
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		// Windows 的 Junction 可表现为 ModeIrregular。
		if info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
			continue
		}
		target, err := gamedir.ResolveExistingPath(path)
		if err != nil {
			return fmt.Errorf("无法确认目录链接 %s 的实际位置: %w", name, err)
		}
		// 实例外的存档不参与扫描；访问它的资源路径仍会被 ResolveTarget 拒绝。
		if !strings.EqualFold(filepath.VolumeName(target), filepath.VolumeName(r.path)) {
			continue
		}
		rel, err := filepath.Rel(r.path, target)
		if err != nil {
			return err
		}
		if filepath.IsLocal(rel) {
			r.aliases[name] = instancePathKey(rel)
		}
	}
	return nil
}

func protectedRoot(name string) bool {
	return name == "saves" || name == "journeymap" || name == "schematics"
}

func (r *instanceRoot) checkLocation(rel, resolved string, removal bool) error {
	top := strings.ToLower(strings.SplitN(filepath.ToSlash(resolved), "/", 2)[0])
	if protectedRoot(top) {
		return fmt.Errorf("拒绝修改存档、地图或蓝图: %s → %s", rel, resolved)
	}
	if _, payload := patchRoots[top]; removal && payload && top != "mods" {
		return fmt.Errorf("拒绝通过目录链接清理其他资源目录: %s → %s", rel, resolved)
	}
	key := instancePathKey(resolved)
	for name, prefix := range r.aliases {
		if !removal && !protectedRoot(name) {
			continue
		}
		if prefix == "." || key == prefix || strings.HasPrefix(key, prefix+string(filepath.Separator)) {
			return fmt.Errorf("路径 %s 与 %s 目录共享目标，拒绝修改: %s", rel, name, resolved)
		}
	}
	return nil
}

func (r *instanceRoot) resolve(rel string) (string, error) {
	resolved, err := gamedir.ResolveTarget(r.path, filepath.FromSlash(rel), true)
	if err != nil {
		return "", err
	}
	if err := r.checkLocation(rel, resolved, false); err != nil {
		return "", err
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

func (r *instanceRoot) digest(ctx context.Context, rel string) (string, error) {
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
	h := sha256.New()
	if _, err := io.Copy(h, contextReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
			localSHA, err = r.digest(ctx, rel)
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
	if err = r.checkInstance(); err != nil {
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
	if err := r.checkInstance(); err != nil {
		return err
	}
	resolved, err := r.removalTarget(rel)
	if err != nil {
		return err
	}
	return r.root.Remove(resolved)
}

// removalTarget 保护实际被删除的目录项；文件链接仍只删除链接自身。
func (r *instanceRoot) removalTarget(rel string) (string, error) {
	// 验证最终链接的目标边界，但删除的是链接本身，不能误删其内部目标。
	if _, err := payloadTarget(r, rel); err != nil {
		return "", err
	}
	resolved, err := gamedir.ResolveTarget(r.path, filepath.FromSlash(rel), false)
	if err != nil {
		return "", err
	}
	if err := r.checkLocation(rel, resolved, true); err != nil {
		return "", err
	}
	if err := rejectManagementPath(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

func (r *instanceRoot) checkWritableRemoval(rel string) error {
	entry, err := r.removalTarget(rel)
	if err != nil {
		return err
	}
	info, err := r.root.Lstat(entry)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil
	}
	return r.checkWritableTarget(rel)
}

// removalEntries 记录将被移除的目录项；不能跟随最后一层链接，否则会把删链接误作删目标。
func (r *instanceRoot) removalEntries(names []string) (map[string]string, error) {
	entries := make(map[string]string, len(names))
	for _, name := range names {
		rel := "mods/" + name
		resolved, err := r.removalTarget(rel)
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
		// Linux 也可能使用不区分大小写的卷；不能仅按操作系统推断目录项。
		for removedKey, removed := range removals {
			if !strings.EqualFold(current, removedKey) {
				continue
			}
			same, e := r.sameDirectoryEntry(current, removedKey)
			if e != nil {
				return e
			}
			if same {
				return fmt.Errorf("保留文件 %s 与待删除文件 %s 存在大小写别名，请统一路径名称", rel, removed)
			}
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
		current, err = r.linkTargetEntry(current, target)
		if err != nil {
			return err
		}
	}
}

// linkTargetEntry 先按实际链接语义解析父路径，保留最终链接项以遍历完整依赖链。
func (r *instanceRoot) linkTargetEntry(entry, target string) (string, error) {
	if !filepath.IsAbs(target) {
		// Join/Dir 会提前折叠“目录链接/..”，因此这里必须保留 readlink 原文。
		target = filepath.Join(r.path, filepath.Dir(entry)) + string(filepath.Separator) + target
	}
	parent, name := filepath.Split(target)
	parent, err := gamedir.ResolveExistingPath(parent)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(r.path, filepath.Join(parent, name))
	if err != nil {
		return "", err
	}
	return gamedir.ResolveTarget(r.path, rel, false)
}

// sameDirectoryEntry 区分大小写别名与真实的两个硬链接目录项，不探测或改写文件系统。
func (r *instanceRoot) sameDirectoryEntry(left, right string) (bool, error) {
	left, right = filepath.Clean(left), filepath.Clean(right)
	leftInfo, err := r.root.Lstat(left)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rightInfo, err := r.root.Lstat(right)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !os.SameFile(leftInfo, rightInfo) {
		return false, err
	}
	lParent, err := r.root.Stat(filepath.Dir(left))
	if err != nil {
		return false, err
	}
	rParent, err := r.root.Stat(filepath.Dir(right))
	if err != nil || !os.SameFile(lParent, rParent) {
		return false, err
	}
	lName, rName := filepath.Base(left), filepath.Base(right)
	if lName == rName {
		return true, nil
	}
	dir, err := r.root.Open(filepath.Dir(left))
	if err != nil {
		return false, err
	}
	names, readErr := dir.Readdirnames(-1)
	if err = errors.Join(readErr, dir.Close()); err != nil {
		return false, err
	}
	var hasLeft, hasRight bool
	for _, name := range names {
		hasLeft = hasLeft || name == lName
		hasRight = hasRight || name == rName
	}
	return !(hasLeft && hasRight), nil
}
