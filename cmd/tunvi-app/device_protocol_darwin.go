//go:build darwin && !ios

package main

// Launch Services installs the protocol from the app's Info.plist.
func registerOpenURL() error { return nil }
