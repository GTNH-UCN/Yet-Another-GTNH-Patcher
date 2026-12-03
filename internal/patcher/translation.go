package patcher

import (
	"context"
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
}

// StageProgress 向 TUI 汇报多阶段任务（下载 -> 解压 -> 收尾）实时状态。
type StageProgress struct {
	Stage       string  // "download" | "extract" | "sync" | "cleanup"
	Description string  // 当前动作或文件名说明
	Percent     float64 // 0.0 ~ 1.0
	BytesDone   int64
	BytesTotal  int64
	BytesPerSec float64
	Threads     int
}

// CheckTranslation 查询 Translation-of-GTNH 最新 Release 并与本地状态对比。
func CheckTranslation(ctx context.Context, client *http.Client, repo, gameDir string) (TranslationCheck, error) {
	rel, err := netclient.FetchLatestRelease(ctx, client, repo)
	if err != nil {
		return TranslationCheck{}, err
	}
	asset, err := selectArchiveAsset(rel.Assets)
	if err != nil {
		return TranslationCheck{}, err
	}

	var check TranslationCheck
	check.RemoteRelease = *rel
	check.Asset = asset

	if gameDir != "" {
		st, serr := LoadState(gameDir)
		if serr != nil {
			return check, fmt.Errorf("读取汉化状态失败: %w", serr)
		}
		check.LocalTag = st.TranslationTag
		check.LocalUpdated = st.TranslationUpdatedAt
		if st.TranslationTag != "" && st.TranslationTag == rel.TagName {
			check.UpToDate = asset.Digest == "" || (st.TranslationDigest != "" && strings.EqualFold(st.TranslationDigest, asset.Digest))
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
) (SyncStats, error) {
	st, err := LoadState(gameDir)
	if err != nil {
		return SyncStats{}, fmt.Errorf("读取汉化状态失败: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return SyncStats{}, err
	}
	root, err := openInstanceRoot(gameDir)
	if err != nil {
		return SyncStats{}, err
	}
	err = root.checkWritableTarget(StateFileName)
	closeErr := root.root.Close()
	if err != nil {
		return SyncStats{}, fmt.Errorf("汉化状态不可写: %w", err)
	}
	if closeErr != nil {
		return SyncStats{}, closeErr
	}
	tmpDir, err := os.MkdirTemp("", "yagp-translation-*")
	if err != nil {
		return SyncStats{}, fmt.Errorf("创建临时下载目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	archivePath := filepath.Join(tmpDir, filepath.Base(check.Asset.Name))
	if onProgress != nil {
		onProgress(StageProgress{
			Stage:       "download",
			Description: fmt.Sprintf("正在多线程下载 %s", check.Asset.Name),
			Percent:     0,
			BytesTotal:  check.Asset.Size,
			Threads:     threads,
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

	if onProgress != nil {
		onProgress(StageProgress{
			Stage:       "extract",
			Description: "正在解压并覆盖汉化文件...",
			Percent:     0,
		})
	}

	stats, err := ExtractArchive(ctx, archivePath, gameDir, ExtractOptions{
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
	})
	if err != nil {
		return stats, err
	}

	if err = ctx.Err(); err != nil {
		return stats, err
	}
	st.TranslationTag = check.RemoteRelease.TagName
	st.TranslationAsset = check.Asset.Name
	st.TranslationDigest = check.Asset.Digest
	st.TranslationUpdatedAt = time.Now()
	if err = SaveState(gameDir, st); err != nil {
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
