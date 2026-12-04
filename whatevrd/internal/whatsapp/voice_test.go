package whatsapp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A voice message goes out as whatsapp's own: audio with ptt set and the
// mime its clients look for, whatever the file was sniffed as.
func TestAVoiceMessageIsPushToTalk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "voice.ogg")
	if err := os.WriteFile(path, []byte("OggS"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{}
	a := c.mediaBody(context.Background(), sendVoice, path, "application/ogg", "voice.ogg", "", 4, false, nil).GetAudioMessage()
	if a == nil {
		t.Fatal("no audio message")
	}
	if !a.GetPTT() {
		t.Error("ptt not set")
	}
	if a.GetMimetype() != voiceMime {
		t.Errorf("mime %q, want %q", a.GetMimetype(), voiceMime)
	}
	if a.GetFileLength() != 4 {
		t.Errorf("length %d", a.GetFileLength())
	}
}

// With ffmpeg about, a real recording carries its 64 bars of 0-100.
func TestAVoiceMessageCarriesItsWaveform(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	path := filepath.Join(t.TempDir(), "voice.ogg")
	out, err := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:a", "libopus", "-b:a", "32k", path).CombinedOutput()
	if err != nil {
		t.Skipf("ffmpeg can't make opus here: %v %s", err, out)
	}
	c := &Client{}
	a := c.mediaBody(context.Background(), sendVoice, path, "application/ogg", "voice.ogg", "", 1, false, nil).GetAudioMessage()
	w := a.GetWaveform()
	if len(w) != waveformBuckets {
		t.Fatalf("waveform of %d bars, want %d", len(w), waveformBuckets)
	}
	for _, v := range w {
		if v > 100 {
			t.Fatalf("bar %d over 100", v)
		}
	}
	if a.GetSeconds() < 1 {
		t.Errorf("seconds %d", a.GetSeconds())
	}
}
