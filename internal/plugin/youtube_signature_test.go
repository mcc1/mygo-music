package plugin

import (
	"context"
	"crypto/sha3"
	"encoding/hex"
	"net/url"
	"os"
	"testing"
	"time"
)

// The embedded release files must match the published solver hashes.
func TestYouTubeSignatureSolverAssets(t *testing.T) {
	for _, asset := range []struct {
		source []byte
		hash   string
	}{
		{youtubeSolverCore, "cd871f794977551e678f0a4ab4be2200210ebdc6a577778c66ffc93b890ed95ace74f4c861d308e8624fd53330bb658ef2a593b2c84a636bab2bfa945ceb9ac2"},
		{youtubeSolverLib, "598d95a352b2dbdd2717ae55345ecb3518a1477dcec6793146871981c499bafe2febc192374db02084c9be17b6f79be63d77ce5bf891ea05a621b7f4c8a7fbbb"},
	} {
		sum := sha3.Sum512(asset.source)
		if got := hex.EncodeToString(sum[:]); got != asset.hash {
			t.Errorf("solver hash %s, want %s", got, asset.hash)
		}
	}
}

// A cipher for another host or endpoint is rejected before reading the player.
func TestYouTubeSignatureRejectsNonMediaURLs(t *testing.T) {
	for _, address := range []string{
		"https://googlevideo.com.example.com/videoplayback",
		"https://example.com/videoplayback",
		"http://rr.example.googlevideo.com/videoplayback",
		"https://somebody@rr.example.googlevideo.com/videoplayback",
		"https://rr.example.googlevideo.com:443/videoplayback",
		"https://rr.example.googlevideo.com/elsewhere",
	} {
		cipher := url.Values{"url": {address}, "s": {"challenge"}, "sp": {"sig"}}.Encode()
		if _, err := decipherYouTubeAudio(context.Background(), 1, cipher); err != errYouTubeSignature {
			t.Errorf("%s: got %v", address, err)
		}
	}
}

// The solver answers for the player YouTube serves today. Its release 0.8.0
// began to crash on one, and every track that needed the account failed. It
// asks YouTube and needs Deno, so it runs only with MM_YOUTUBE set: do so
// before a release and after updating the solver.
func TestYouTubeSignatureSolverOnTodaysPlayer(t *testing.T) {
	if os.Getenv("MM_YOUTUBE") == "" {
		t.Skip("MM_YOUTUBE isn't set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	player, err := loadYouTubePlayer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sig, n := "AJfQdSswRQIhAOabcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789", "kmZ3HgZ2b7Qx9WcT4"
	got, err := solveYouTubeChallenges(ctx, player.code, []youtubeChallenge{
		{Type: "sig", Challenges: []string{sig}}, {Type: "n", Challenges: []string{n}},
	})
	if err != nil {
		t.Fatalf("player %d: %v", player.stamp, err)
	}
	if got[0] == sig || got[1] == n {
		t.Errorf("player %d: a challenge came back as it was: %q", player.stamp, got)
	}
}
