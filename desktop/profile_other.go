//go:build !windows

package main

const profileName = legacyProfileName

func prepareDesktopProfile() error { return nil }
