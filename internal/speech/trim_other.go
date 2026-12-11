//go:build !linux

package speech

// releaseMemory does nothing: the allocators of Windows and macOS give
// freed memory back themselves.
func releaseMemory() {}
