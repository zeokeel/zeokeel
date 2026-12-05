//go:build !darwin

package main

// directoryAccountShell has no separate account directory to consult off
// macOS: /etc/passwd is the record getpwuid reads for local accounts.
func directoryAccountShell(int) string { return "" }
