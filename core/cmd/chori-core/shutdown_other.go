//go:build !windows

package main

func registerShutdownHook(onShutdown func()) {}
