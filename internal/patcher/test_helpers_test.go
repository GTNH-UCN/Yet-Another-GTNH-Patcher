package patcher

import (
	"context"
	"errors"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

// runModPatchTest 让既有同步场景同时覆盖准备与执行两个阶段。
func runModPatchTest(ctx context.Context, state proxy.State, threads int, check ModPatchCheck, gameDir string, excludeDocs bool, approved []string, progress func(StageProgress)) (stats SyncStats, err error) {
	p, err := PrepareModPatch(ctx, state, threads, check, gameDir, excludeDocs, progress)
	if err != nil {
		return stats, err
	}
	defer func() { err = errors.Join(err, p.Close()) }()
	return ApplyPreparedModPatch(ctx, p, approved, nil, progress)
}

func reconcileManagedModsTest(ctx context.Context, gameDir string, remoteNames []string) ([]string, error) {
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return nil, err
	}
	defer root.root.Close()
	root.modPatch = true
	names, err := managedRemovalNames(root, remoteNames)
	if err != nil {
		return nil, err
	}
	return removeManagedNames(ctx, root, names)
}
