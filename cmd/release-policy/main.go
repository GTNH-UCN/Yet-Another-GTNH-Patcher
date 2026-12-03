// release-policy 校验发布后的升级策略候选，只向标准输出写入 JSON。
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/GTNH-UCN/Yet-Another-GTNH-Patcher/internal/version"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("release-policy", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	manifestPath := flags.String("manifest", "", "当前 main 的 version.json")
	changelogPath := flags.String("changelog", "", "发布变更条目的 JSON 数组")
	candidate := flags.String("version", "", "候选版本")
	policy := flags.String("policy", "", "optional、prompt 或 force")
	releaseURL := flags.String("release-url", "", "公开 Release 地址")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *manifestPath == "" || *changelogPath == "" {
		return errors.New("必须提供 manifest、changelog，且不能有额外参数")
	}
	var current version.RemoteManifest
	if err := readJSON(*manifestPath, &current); err != nil {
		return fmt.Errorf("读取当前策略失败: %w", err)
	}
	var changes []string
	if err := readJSON(*changelogPath, &changes); err != nil {
		return fmt.Errorf("读取发布变更失败: %w", err)
	}
	next, err := buildPolicy(current, *candidate, *policy, *releaseURL, changes)
	if err != nil {
		return err
	}
	body, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	_, err = out.Write(append(body, '\n'))
	return err
}

func readJSON(path string, dest any) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(dest); err != nil {
		return err
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return errors.New("JSON 包含多余内容")
	}
	return nil
}

func buildPolicy(current version.RemoteManifest, candidate, policy, releaseURL string, changes []string) (version.RemoteManifest, error) {
	if err := version.ValidateManifest(current); err != nil {
		return version.RemoteManifest{}, fmt.Errorf("当前策略无效: %w", err)
	}
	nextVersion, err := version.ParseSemVer(candidate)
	if err != nil {
		return version.RemoteManifest{}, err
	}
	latest, err := version.ParseSemVer(current.LatestVersion)
	if err != nil {
		return version.RemoteManifest{}, err
	}
	if nextVersion.Compare(latest) < 0 {
		return version.RemoteManifest{}, fmt.Errorf("拒绝将 latest_version 从 %s 降至 %s", current.LatestVersion, candidate)
	}
	if err = version.ValidateReleaseURL(releaseURL); err != nil {
		return version.RemoteManifest{}, err
	}
	if len(changes) == 0 {
		return version.RemoteManifest{}, errors.New("发布变更不能为空")
	}
	for _, change := range changes {
		if len(bytes.TrimSpace([]byte(change))) == 0 {
			return version.RemoteManifest{}, errors.New("发布变更条目不能为空")
		}
	}
	next := current
	next.LatestVersion, next.ReleaseURL, next.Changelog = candidate, releaseURL, changes
	switch policy {
	case "optional":
	case "prompt":
		next.PromptVersion = candidate
	case "force":
		next.PromptVersion, next.ForceVersion = candidate, candidate
	default:
		return version.RemoteManifest{}, fmt.Errorf("无效的升级策略: %s", policy)
	}
	if err = version.ValidateManifest(next); err != nil {
		return version.RemoteManifest{}, err
	}
	return next, nil
}
