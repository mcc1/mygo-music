package app

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// MyGo is told to draw whole frames before its renderer reads whether to.
// Read before, as with a heavier import in package wholeframes, NVIDIA's
// vibrance filter turned the window pink.
func TestWholeFramesSetBeforeRenderer(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "GODEBUG=inittrace=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	set := strings.Index(string(out), "init mygo-music/internal/wholeframes ")
	read := strings.Index(string(out), "init github.com/egoist/mygo/internal/gpu/d3d11 ")
	if set < 0 || read < 0 || set > read {
		t.Fatalf("wholeframes initialized at %d, the renderer at %d, in:\n%s", set, read, out)
	}
}
