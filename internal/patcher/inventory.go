package patcher

import (
	"context"
	"errors"
	"fmt"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/gamedir"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

// IgnorePath 是仅由本机维护的精确忽略列表，相对游戏实例根目录。
const IgnorePath = "mods/.yagcignore"

type fileIdentity struct {
	info     os.FileInfo
	size     int64
	digest   string
	resolved string
	link     string
}

func identify(ctx context.Context, root *instanceRoot, rel string) (fileIdentity, error) {
	resolved, err := root.resolve(rel)
	if err != nil {
		return fileIdentity{}, err
	}
	entry, err := root.root.Lstat(filepath.FromSlash(rel))
	if errors.Is(err, os.ErrNotExist) {
		return fileIdentity{}, nil
	}
	if err != nil {
		return fileIdentity{}, err
	}
	target, err := root.root.Stat(resolved)
	if err != nil {
		return fileIdentity{}, err
	}
	if !target.Mode().IsRegular() {
		return fileIdentity{}, fmt.Errorf("目标不是普通文件: %s", rel)
	}
	digest, err := root.digest(ctx, rel)
	if err != nil {
		return fileIdentity{}, err
	}
	id := fileIdentity{info: entry, size: target.Size(), digest: digest, resolved: resolved}
	if entry.Mode()&os.ModeSymlink != 0 {
		id.link, err = root.root.Readlink(filepath.FromSlash(rel))
	}
	return id, err
}

func sameIdentity(left, right fileIdentity) bool {
	if left.info == nil || right.info == nil {
		return left.info == nil && right.info == nil
	}
	return os.SameFile(left.info, right.info) && left.info.Mode() == right.info.Mode() && left.digest == right.digest && left.resolved == right.resolved && left.link == right.link
}

// payloadTarget 防止实例内链接把补丁操作引到备份或本地管理文件。
func payloadTarget(root *instanceRoot, rel string) (string, error) {
	resolved, err := root.resolve(rel)
	if err != nil {
		return "", err
	}
	portable := filepath.ToSlash(resolved)
	if portable == "." || portable == "" {
		return "", fmt.Errorf("补丁路径不能指向实例根目录: %s", rel)
	}
	for _, part := range strings.Split(portable, "/") {
		if strings.EqualFold(part, ".yagp-backups") || strings.EqualFold(part, StateFileName) || strings.EqualFold(part, ".yagcignore") {
			return "", fmt.Errorf("补丁路径指向本地管理文件或备份: %s", rel)
		}
	}
	return resolved, nil
}

// scanMods 跟随实例内目录链接，但拒绝循环和同一目录的重复入口。
func scanMods(ctx context.Context, root *instanceRoot) (map[string]fileIdentity, error) {
	files := map[string]fileIdentity{}
	visited := map[string]bool{}
	var walk func(string) error
	walk = func(rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		resolved, err := payloadTarget(root, rel)
		if err != nil {
			return err
		}
		key := instancePathKey(resolved)
		if visited[key] {
			return fmt.Errorf("Mod 目录链接形成循环或别名: %s", rel)
		}
		visited[key] = true
		dir, err := root.root.Open(resolved)
		if errors.Is(err, os.ErrNotExist) && rel == "mods" {
			return nil
		}
		if err != nil {
			return err
		}
		entries, readErr := dir.ReadDir(-1)
		closeErr := dir.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			child := rel + "/" + entry.Name()
			if strings.EqualFold(child, IgnorePath) {
				continue
			}
			if err := validatePortablePath(child); err != nil {
				return err
			}
			if _, err := payloadTarget(root, child); err != nil {
				return err
			}
			info, err := root.stat(child)
			if err != nil {
				return err
			}
			if info.IsDir() {
				if err = walk(child); err != nil {
					return err
				}
				continue
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("Mod 路径不是普通文件: %s", child)
			}
			id, err := identify(ctx, root, child)
			if err != nil {
				return err
			}
			files[strings.TrimPrefix(child, "mods/")] = id
		}
		return nil
	}
	if err := walk("mods"); err != nil {
		return nil, err
	}
	return files, nil
}

func readIgnore(ctx context.Context, root *instanceRoot) ([]string, fileIdentity, error) {
	id, err := identify(ctx, root, IgnorePath)
	if err != nil {
		return nil, id, fmt.Errorf("读取忽略列表失败: %w", err)
	}
	if id.info == nil {
		return nil, id, nil
	}
	if id.link != "" {
		return nil, id, errors.New("忽略列表不能是符号链接")
	}
	if id.info.Size() > 1<<20 {
		return nil, id, errors.New("忽略列表超过 1 MiB")
	}
	data, err := root.root.ReadFile(id.resolved)
	if err != nil {
		return nil, id, err
	}
	if !utf8.Valid(data) {
		return nil, id, errors.New("忽略列表必须是有效 UTF-8")
	}
	content := strings.TrimPrefix(string(data), "\ufeff")
	set := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		if err := validatePortablePath(line); err != nil {
			return nil, id, fmt.Errorf("忽略路径无效: %w", err)
		}
		if strings.EqualFold(line, ".yagcignore") || strings.ContainsAny(line, "*?") {
			return nil, id, fmt.Errorf("忽略列表只允许精确文件路径: %s", line)
		}
		set[line] = true
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, id, nil
}

func removalCandidates(local map[string]fileIdentity, manifest *PatchManifest, ignored []string) []string {
	keep := map[string]bool{}
	for _, file := range manifest.Files {
		if name, ok := modRelativePath(file.Path); ok {
			keep[instancePathKey(name)] = true
		}
	}
	for _, name := range ignored {
		keep[instancePathKey(name)] = true
	}
	var names []string
	for name := range local {
		if !keep[instancePathKey(name)] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func sameNames(left, right []string) bool {
	left, right = slices.Clone(left), slices.Clone(right)
	sort.Strings(left)
	sort.Strings(right)
	return slices.Equal(left, right)
}

// orderDeletions 先移除链接再移除其目标，保证后续文件身份检查不会遇到本次造成的断链。
func (p *PreparedModPatch) orderDeletions(names []string) ([]string, error) {
	entries, err := p.root.removalEntries(names)
	if err != nil {
		return nil, err
	}
	byEntry := map[string]string{}
	indegree := map[string]int{}
	next := map[string][]string{}
	for _, name := range names {
		indegree[name] = 0
	}
	for key, rel := range entries {
		byEntry[key] = strings.TrimPrefix(rel, "mods/")
	}
	for _, name := range names {
		current := "mods/" + name
		visited := map[string]bool{}
		dependencies := map[string]bool{}
		for {
			entry, err := gamedir.ResolveTarget(p.root.path, filepath.FromSlash(current), false)
			if err != nil {
				return nil, err
			}
			key := instancePathKey(entry)
			if visited[key] {
				return nil, errors.New("待删除文件的链接形成循环")
			}
			visited[key] = true
			if dependency, ok := byEntry[key]; ok && dependency != name {
				dependencies[dependency] = true
			}
			info, err := p.root.root.Lstat(entry)
			if err != nil {
				return nil, err
			}
			if info.Mode()&os.ModeSymlink == 0 {
				break
			}
			target, err := p.root.root.Readlink(entry)
			if err != nil {
				return nil, err
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(p.root.path, filepath.Dir(entry), target)
			}
			relative, err := filepath.Rel(p.root.path, target)
			if err != nil {
				return nil, err
			}
			current = relative
		}
		for dependency := range dependencies {
			next[name] = append(next[name], dependency)
			indegree[dependency]++
		}
	}

	var ordered []string
	for len(ordered) < len(names) {
		var ready []string
		for name, count := range indegree {
			if count == 0 {
				ready = append(ready, name)
			}
		}
		if len(ready) == 0 {
			return nil, errors.New("待删除 Mod 的链接依赖形成循环")
		}
		sort.Strings(ready)
		for _, name := range ready {
			ordered = append(ordered, name)
			delete(indegree, name)
			for _, dependency := range next[name] {
				indegree[dependency]--
			}
		}
	}
	return ordered, nil
}
