//go:build !windows

package proxy

import "net/url"

func readOSProxy() (func(*url.URL) (*url.URL, error), string) {
	return nil, ""
}
