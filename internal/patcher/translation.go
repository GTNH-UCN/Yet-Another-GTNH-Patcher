package patcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/netclient"
	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/proxy"
)

// TranslationCheck 汇总汉化包本地与远端状态。
type TranslationCheck struct {
	LocalTag      string
	LocalUpdated  time.Time
	RemoteRelease netclient.ReleaseInfo
	Asset         netclient.ReleaseAsset
	UpToDate      bool
	Incomplete    bool // 上次汉化安装未完成，即使标签相同也需重新安装
}

// StageProgress 向 TUI 汇报多阶段任务（下载 -> 解压 -> 收尾）实时状态。
type StageProgress struct {
	Stage       string  // download、extract、backup、install、cleanup、verify、complete 等
	Description string  // 当前动作或文件名说明
	Percent     float64 // 0.0 ~ 1.0
	BytesDone   int64
	BytesTotal  int64
	BytesPerSec float64
	Threads     int
}

// CheckTranslation 比对本地状态与最新 Release。远端查询失败时仍返回本地未完成标记。
func CheckTranslation(ctx context.Context, client *http.Client, repo, gameDir string) (TranslationCheck, error) {
	var check TranslationCheck
	var st InstanceState
	var err error
	if gameDir != "" {
		st, err = LoadState(gameDir)
		if err != nil {
			return check, fmt.Errorf("读取汉化状态失败: %w", err)
		}
		check.LocalTag = st.TranslationTag
		check.LocalUpdated = st.TranslationUpdatedAt
		check.Incomplete = st.TranslationPending
	}
	rel, err := netclient.FetchLatestRelease(ctx, client, repo)
	if err != nil {
		return check, err
	}
	asset, err := selectArchiveAsset(rel.Assets)
	if err != nil {
		return check, err
	}

	check.RemoteRelease = *rel
	check.Asset = asset

	if !check.Incomplete && st.TranslationTag != "" && st.TranslationTag == rel.TagName {
		if asset.Digest != "" {
			check.UpToDate = strings.EqualFold(st.TranslationDigest, asset.Digest)
		} else {
			check.UpToDate = st.TranslationAsset == asset.Name
		}
	}
	return check, nil
}

// InstallTranslation 多线程下载最新汉化压缩包并解压覆盖至目标 GTNH 目录。
func InstallTranslation(
	ctx context.Context,
	proxyState proxy.State,
	threads int,
	check TranslationCheck,
	gameDir string,
	excludeRootDocs bool,
	onProgress func(StageProgress),
) (stats SyncStats, err error) {
	if err := ctx.Err(); err != nil {
		return SyncStats{}, err
	}
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return SyncStats{}, err
	}
	defer func() { err = errors.Join(err, root.root.Close()) }()
	return root.installTranslation(ctx, proxyState, threads, check, excludeRootDocs, onProgress)
}

// InstallTranslation 在一键更新确认后复核计划，沿用预检时打开的实例目录。
func (p *PreparedModPatch) InstallTranslation(ctx context.Context, check TranslationCheck, excludeRootDocs bool, onProgress func(StageProgress)) (SyncStats, error) {
	if p == nil || p.closed {
		return SyncStats{}, errors.New("补丁计划已关闭或不存在")
	}
	if err := ctx.Err(); err != nil {
		return SyncStats{}, err
	}
	if err := p.recheck(ctx, true); err != nil {
		return SyncStats{}, err
	}
	return p.root.installTranslation(ctx, p.proxyState, p.threads, check, excludeRootDocs, onProgress)
}

func (root *instanceRoot) installTranslation(ctx context.Context, proxyState proxy.State, threads int, check TranslationCheck, excludeRootDocs bool, onProgress func(StageProgress)) (stats SyncStats, err error) {
	if _, err = root.loadState(); err != nil {
		return SyncStats{}, fmt.Errorf("读取汉化状态失败: %w", err)
	}
	if err = root.checkWritableTarget(StateFileName); err != nil {
		return SyncStats{}, fmt.Errorf("汉化状态不可写: %w", err)
	}
	tmpDir, err := os.MkdirTemp("", "yagp-translation-*")
	if err != nil {
		return SyncStats{}, fmt.Errorf("创建临时下载目录失败: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmpDir)) }()

	archivePath := filepath.Join(tmpDir, "translation"+filepath.Ext(check.Asset.Name))
	if onProgress != nil {
		onProgress(StageProgress{
			Stage:       "download",
			Description: fmt.Sprintf("正在请求汉化包 %s", check.Asset.Name),
			Percent:     0,
			BytesTotal:  check.Asset.Size,
		})
	}

	err = netclient.DownloadAsset(ctx, proxyState, threads, check.Asset, archivePath, func(p netclient.ProgressReport) {
		if onProgress == nil {
			return
		}
		var pct float64
		if p.Total > 0 {
			pct = float64(p.Downloaded) / float64(p.Total)
			if pct > 1 {
				pct = 1
			}
		}
		onProgress(StageProgress{
			Stage:       "download",
			Description: fmt.Sprintf("正在下载 %s", check.Asset.Name),
			Percent:     pct,
			BytesDone:   p.Downloaded,
			BytesTotal:  p.Total,
			BytesPerSec: p.BytesPerSec,
			Threads:     p.Threads,
		})
	})
	if err != nil {
		return SyncStats{}, err
	}

	return root.installTranslationArchive(ctx, archivePath, check, excludeRootDocs, onProgress)
}

func (root *instanceRoot) installTranslationArchive(ctx context.Context, archivePath string, check TranslationCheck, excludeRootDocs bool, onProgress func(StageProgress)) (SyncStats, error) {
	if err := root.checkInstance(); err != nil {
		return SyncStats{}, err
	}
	if onProgress != nil {
		onProgress(StageProgress{
			Stage:       "extract",
			Description: "正在解压并覆盖汉化文件...",
			Percent:     0,
		})
	}

	opts := ExtractOptions{
		ExcludeRootDocs: excludeRootDocs,
		IncrementalHash: true,
		OnProgress: func(processed, total int, currentRel string) {
			if onProgress == nil || total <= 0 {
				return
			}
			// 控制 UI 刷新频率，每 15 个文件或末尾触发一次回调
			if processed%15 != 0 && processed != total {
				return
			}
			onProgress(StageProgress{
				Stage:       "extract",
				Description: fmt.Sprintf("解压覆盖 (%d/%d): %s", processed, total, currentRel),
				Percent:     float64(processed) / float64(total),
			})
		},
	}
	entries, closer, err := readArchiveEntries(archivePath, opts)
	if err != nil {
		return SyncStats{}, err
	}
	defer closer.Close()
	if err = preflightArchiveTargets(ctx, root, entries, opts.IncrementalHash); err != nil {
		return SyncStats{}, err
	}
	if err = ctx.Err(); err != nil {
		return SyncStats{}, err
	}
	// 同标签重装中断时，旧标签及摘要仍可能与远端一致。预检成功后、首次写入前标记未完成。
	st, err := root.loadState()
	if err != nil {
		return SyncStats{}, err
	}
	st.TranslationPending = true
	if err = root.saveState(st); err != nil {
		return SyncStats{}, fmt.Errorf("无法记录汉化安装进度: %w", err)
	}
	stats, err := applyPreparedArchiveEntries(ctx, root, entries, opts)
	if err != nil {
		return stats, err
	}

	if err = ctx.Err(); err != nil {
		return stats, err
	}
	st, err = root.loadState()
	if err != nil {
		return stats, err
	}
	if !st.TranslationPending {
		return stats, errors.New("安装期间汉化状态已变化，请重新检查实例")
	}
	st.TranslationPending = false
	st.TranslationTag = check.RemoteRelease.TagName
	st.TranslationAsset = check.Asset.Name
	st.TranslationDigest = check.Asset.Digest
	st.TranslationUpdatedAt = time.Now()
	if err = root.saveState(st); err != nil {
		return stats, fmt.Errorf("保存汉化状态失败: %w", err)
	}

	return stats, nil
}

func selectArchiveAsset(assets []netclient.ReleaseAsset) (netclient.ReleaseAsset, error) {
	for _, ext := range []string{".7z", ".zip"} {
		for _, a := range assets {
			if strings.HasSuffix(strings.ToLower(a.Name), ext) {
				return a, nil
			}
		}
	}
	return netclient.ReleaseAsset{}, fmt.Errorf("Release 中未找到受支持的压缩包附件 (.7z / .zip)")
}
