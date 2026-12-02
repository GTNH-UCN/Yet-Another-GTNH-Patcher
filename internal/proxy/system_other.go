//go:build !windows

package proxy

import "net/url"

func readOSProxy(_ *url.URL) (string, string) {
	return "", ""
}
