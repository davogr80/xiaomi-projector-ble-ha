//go:build !linux

package main

// This package is a no-op on development hosts; the production binary runs on Linux.
func main() {}
