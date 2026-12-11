package speech

import (
	"sync"

	"github.com/ebitengine/purego"
)

// releaseMemory gives the memory freed while a segment was decoded back to
// the system. glibc keeps what onnxruntime frees, in pieces too scattered
// to reuse, and over an hour of a Podcast the 1.7B model grew by 1.5 GB;
// trimmed, it stays where the first minutes leave it. Without glibc, as
// with musl, it does nothing.
func releaseMemory() { trimHeap()() }

var trimHeap = sync.OnceValue(func() func() {
	h, err := purego.Dlopen("libc.so.6", purego.RTLD_NOW)
	if err != nil {
		return func() {}
	}
	sym, err := purego.Dlsym(h, "malloc_trim")
	if err != nil || sym == 0 {
		return func() {}
	}
	var trim func(pad uintptr) int32
	purego.RegisterFunc(&trim, sym)
	return func() { trim(0) }
})
