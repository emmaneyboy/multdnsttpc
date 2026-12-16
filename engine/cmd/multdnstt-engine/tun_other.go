//go:build !windows

package main

import "errors"

func (m *tunManager) startPlatform(req tunRequest) error {
	return errors.New("TUN mode is only implemented on Windows")
}

func (m *tunManager) stopPlatform() error { return nil }
