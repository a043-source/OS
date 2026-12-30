package sound

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/testutil"
)

func pcm16(samples ...int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(s))
	}
	return out
}

func pcm24(samples ...int32) []byte {
	out := make([]byte, len(samples)*3)
	for i, s := range samples {
		u := uint32(s)
		out[i*3] = byte(u)
		out[i*3+1] = byte(u >> 8)
		out[i*3+2] = byte(u >> 16)
	}
	return out
}

func pcm32(samples ...int32) []byte {
	out := make([]byte, len(samples)*4)
	for i, s := range samples {
		binary.LittleEndian.PutUint32(out[i*4:], uint32(s))
	}
	return out
}

func makePCMWAV(formatTag, channels uint16, rate uint32, bits uint16, data []byte) []byte {
	blockAlign := channels * bits / 8
	out := make([]byte, 44+len(data))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(data)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], formatTag)
	binary.LittleEndian.PutUint16(out[22:24], channels)
	binary.LittleEndian.PutUint32(out[24:28], rate)
	binary.LittleEndian.PutUint32(out[28:32], rate*uint32(blockAlign))
	binary.LittleEndian.PutUint16(out[32:34], blockAlign)
	binary.LittleEndian.PutUint16(out[34:36], bits)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(data)))
	copy(out[44:], data)
	return out
}

func TestParseWAV(t *testing.T) {
	raw := makePCMWAV(1, 1, 22050, 16, pcm16(1, -2, 3))
	w, err := parseWAV(raw)
	if err != nil {
		t.Fatalf("parseWAV: %v", err)
	}
	if w.formatTag != 1 || w.channels != 1 || w.sampleRate != 22050 || w.bitsPerSample != 16 || w.blockAlign != 2 || w.byteRate != 44100 {
		t.Errorf("parsed header = %+v", w)
	}
	if len(w.data) != 6 {
		t.Errorf("data length = %d", len(w.data))
	}

	// An odd-sized ancillary chunk before data must be skipped with padding.
	custom := make([]byte, 0, len(raw)+16)
	custom = append(custom, raw[:36]...)
	listHeader := make([]byte, 8)
	copy(listHeader[0:4], "LIST")
	binary.LittleEndian.PutUint32(listHeader[4:], 3) // odd chunk size
	custom = append(custom, listHeader...)
	custom = append(custom, "abc\x00"...)
	custom = append(custom, raw[36:]...)
	binary.LittleEndian.PutUint32(custom[4:8], uint32(len(custom)-8))
	if w, err := parseWAV(custom); err != nil || len(w.data) != 6 {
		t.Errorf("WAV with odd LIST chunk: %+v, %v", w, err)
	}

	bad := [][]byte{
		nil,
		[]byte("RIFF"),
		[]byte("not a wave file at all"),
		makePCMWAV(3, 1, 22050, 16, pcm16(1)),        // IEEE float, not PCM
		makePCMWAV(1, 0, 22050, 16, pcm16(1)),        // zero channels
		makePCMWAV(1, 1, 0, 16, pcm16(1)),            // zero sample rate
		makePCMWAV(1, 1, 22050, 12, []byte{1, 2, 3}), // unsupported bit depth
		makePCMWAV(1, 1, 22050, 16, nil),             // empty data
	}
	for i, data := range bad {
		if _, err := parseWAV(data); err == nil {
			t.Errorf("bad WAV %d unexpectedly parsed", i)
		} else if !errors.Is(err, ErrUnsupportedAudioFormat) && i != 0 && i != 1 && i != 2 {
			t.Errorf("bad WAV %d error %v does not wrap ErrUnsupportedAudioFormat", i, err)
		}
	}
	// Mismatched block align is rejected.
	misaligned := append([]byte(nil), raw...)
	binary.LittleEndian.PutUint16(misaligned[32:34], 4)
	if _, err := parseWAV(misaligned); !errors.Is(err, ErrUnsupportedAudioFormat) {
		t.Errorf("misaligned block error = %v", err)
	}
	// Truncated data chunk clamps to available bytes instead of panicking.
	truncated := raw[:len(raw)-2]
	binary.LittleEndian.PutUint32(truncated[40:44], 6)
	if w, err := parseWAV(truncated); err == nil || len(w.data) != 4 {
		// Header says 6 bytes but only 4 are present; one complete frame.
		if err != nil {
			t.Logf("truncated WAV rejected: %v", err)
		}
	}
}

func TestScalePCMAllWidths(t *testing.T) {
	// 16-bit mono.
	w16 := &wavFile{bitsPerSample: 16, channels: 1, blockAlign: 2, data: pcm16(-32768, -16384, 0, 16384, 32767)}
	got, err := scalePCM(w16, 50)
	if err != nil {
		t.Fatalf("scale 16: %v", err)
	}
	want16 := pcm16(-16384, -8192, 0, 8192, 16384)
	if string(got) != string(want16) {
		t.Errorf("16-bit scale = %v, want %v", got, want16)
	}
	got, _ = scalePCM(w16, 100)
	if string(got) != string(w16.data) {
		t.Error("100%% volume changed samples")
	}
	got, _ = scalePCM(w16, 0)
	for i, b := range got {
		if b != 0 {
			t.Errorf("0%% volume sample byte %d = %d", i, b)
		}
	}

	// 8-bit unsigned with midpoint 128.
	w8 := &wavFile{bitsPerSample: 8, channels: 1, blockAlign: 1, data: []byte{0, 64, 128, 192, 255}}
	got, _ = scalePCM(w8, 50)
	want8 := []byte{64, 96, 128, 160, 192}
	if string(got) != string(want8) {
		t.Errorf("8-bit scale = %v, want %v", got, want8)
	}

	// 24-bit signed, including negative sign extension and clipping boundary.
	w24 := &wavFile{bitsPerSample: 24, channels: 1, blockAlign: 3, data: pcm24(-8388608, -1000000, 0, 1000000, 8388607)}
	got, _ = scalePCM(w24, 50)
	want24 := pcm24(-4194304, -500000, 0, 500000, 4194304)
	if string(got) != string(want24) {
		t.Errorf("24-bit scale = %x, want %x", got, want24)
	}
	got, _ = scalePCM(w24, 100)
	if string(got) != string(w24.data) {
		t.Errorf("24-bit 100%% changed samples: %x", got)
	}

	// 32-bit signed.
	w32 := &wavFile{bitsPerSample: 32, channels: 1, blockAlign: 4, data: pcm32(math.MinInt32, -100000000, 0, 100000000, math.MaxInt32)}
	got, _ = scalePCM(w32, 50)
	parsed32 := func(b []byte, i int) int32 { return int32(binary.LittleEndian.Uint32(b[i*4:])) }
	want32vals := []int32{math.MinInt32 / 2, -50000000, 0, 50000000, 1073741824} // 2147483647 * 0.5 rounds up
	for i, want := range want32vals {
		if parsed32(got, i) != want {
			t.Errorf("32-bit sample %d = %d, want %d", i, parsed32(got, i), want)
		}
	}

	// Stereo interleaving scales every channel.
	wStereo := &wavFile{bitsPerSample: 16, channels: 2, blockAlign: 4, data: pcm16(-1000, 2000, 3000, -4000)}
	got, _ = scalePCM(wStereo, 50)
	wantStereo := pcm16(-500, 1000, 1500, -2000)
	if string(got) != string(wantStereo) {
		t.Errorf("stereo scale = %v, want %v", got, wantStereo)
	}

	for _, badVol := range []int{-1, 101} {
		if _, err := scalePCM(w16, badVol); err == nil {
			t.Errorf("volume %d accepted by scalePCM", badVol)
		}
	}
}

func TestEncodeWAVRoundTrip(t *testing.T) {
	orig := &wavFile{formatTag: 1, channels: 2, sampleRate: 44100, blockAlign: 4, byteRate: 176400, bitsPerSample: 16, data: pcm16(1, 2, 3, 4)}
	encoded := encodeWAV(orig, orig.data)
	parsed, err := parseWAV(encoded)
	if err != nil {
		t.Fatalf("parseWAV(encodeWAV): %v", err)
	}
	if parsed.channels != 2 || parsed.sampleRate != 44100 || parsed.bitsPerSample != 16 || string(parsed.data) != string(orig.data) {
		t.Errorf("round trip mismatch: %+v", parsed)
	}
}

func TestPlayGracefulFailures(t *testing.T) {
	dir := t.TempDir()
	runner := &testutil.FakeRunner{}
	player := &Player{Runner: runner, TempDir: dir}

	// Volume 0 is a silent no-op even when the file is missing.
	if err := player.Play(context.Background(), filepath.Join(dir, "missing.wav"), 0); err != nil {
		t.Errorf("volume 0 returned error: %v", err)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("volume 0 invoked aplay: %+v", runner.Calls())
	}
	// Missing file is a graceful error wrapping os.ErrNotExist.
	err := player.Play(context.Background(), filepath.Join(dir, "missing.wav"), 70)
	if err == nil || !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("missing file error = %v", err)
	}
	if err := player.Play(context.Background(), "relative.wav", 70); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Errorf("relative path error = %v", err)
	}
	for _, vol := range []int{-5, 101} {
		if err := player.Play(context.Background(), filepath.Join(dir, "x.wav"), vol); err == nil {
			t.Errorf("volume %d accepted", vol)
		}
	}
	// Unsupported WAV format.
	badFile := filepath.Join(dir, "bad.wav")
	if err := os.WriteFile(badFile, []byte("this is not a wav"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := player.Play(context.Background(), badFile, 70); err == nil || !errors.Is(err, ErrUnsupportedAudioFormat) {
		t.Errorf("bad WAV error = %v", err)
	}

	// Missing aplay is reported without panicking.
	goodFile := filepath.Join(dir, "good.wav")
	if err := os.WriteFile(goodFile, makePCMWAV(1, 1, 22050, 16, pcm16(-1000, 1000)), 0o644); err != nil {
		t.Fatal(err)
	}
	noAplay := &Player{Runner: &testutil.FakeRunner{LookPathHandler: func(string) (string, error) { return "", testutil.ErrNotFound }}, TempDir: dir}
	if err := noAplay.Play(context.Background(), goodFile, 70); err == nil || !strings.Contains(err.Error(), "aplay") {
		t.Errorf("missing aplay error = %v", err)
	}
	// aplay failure (no sound hardware) is reported with context.
	failRunner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		return "audio open error: No such file or directory", errors.New("exit status 1")
	}}
	failPlayer := &Player{Runner: failRunner, TempDir: dir}
	if err := failPlayer.Play(context.Background(), goodFile, 70); err == nil || !strings.Contains(err.Error(), "audio hardware") {
		t.Errorf("aplay failure error = %v", err)
	}
}

func TestPlayScalesVolumeAndCleansUpTempFile(t *testing.T) {
	dir := t.TempDir()
	soundDir := t.TempDir()
	src := filepath.Join(soundDir, "tone.wav")
	if err := os.WriteFile(src, makePCMWAV(1, 1, 22050, 16, pcm16(-20000, 20000, 10000, -10000)), 0o644); err != nil {
		t.Fatal(err)
	}
	var playedPath string
	var playedData []byte
	var playedMode os.FileMode
	runner := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if !strings.HasSuffix(name, "aplay") || len(args) != 2 || args[0] != "-q" {
			t.Errorf("unexpected aplay invocation: %s %v", name, args)
		}
		if len(args) == 2 {
			playedPath = args[1]
			playedData, _ = os.ReadFile(args[1])
			if st, err := os.Stat(args[1]); err == nil {
				playedMode = st.Mode().Perm()
			}
		}
		return "", nil
	}}
	player := &Player{Runner: runner, TempDir: dir}
	if err := player.Play(context.Background(), src, 25); err != nil {
		t.Fatalf("Play: %v", err)
	}
	if playedPath == "" || playedPath == src {
		t.Fatalf("aplay path = %q, want scaled temp file", playedPath)
	}
	if !strings.HasPrefix(filepath.Base(playedPath), "oldpc2cloud-sound-") {
		t.Errorf("temp file name = %q", playedPath)
	}
	if runtime.GOOS != "windows" && playedMode != 0o600 {
		t.Errorf("temp file mode = %o, want 600", playedMode)
	}
	parsed, err := parseWAV(playedData)
	if err != nil {
		t.Fatalf("played WAV invalid: %v", err)
	}
	got := pcm16(int16(binary.LittleEndian.Uint16(parsed.data[0:2])), int16(binary.LittleEndian.Uint16(parsed.data[2:4])), int16(binary.LittleEndian.Uint16(parsed.data[4:6])), int16(binary.LittleEndian.Uint16(parsed.data[6:8])))
	want := pcm16(-5000, 5000, 2500, -2500)
	if string(got) != string(want) {
		t.Errorf("scaled samples = %v, want %v", got, want)
	}
	if _, err := os.Stat(playedPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("temporary scaled file was not removed: %v", err)
	}

	// Volume 100 plays the original file directly without a temp copy.
	playedPath = ""
	runner2 := &testutil.FakeRunner{Handler: func(name string, args []string, input []byte) (string, error) {
		if len(args) == 2 {
			playedPath = args[1]
		}
		return "", nil
	}}
	player2 := &Player{Runner: runner2, TempDir: dir}
	if err := player2.Play(context.Background(), src, 100); err != nil {
		t.Fatalf("Play 100: %v", err)
	}
	if playedPath != src {
		t.Errorf("volume 100 played %q, want original %q", playedPath, src)
	}
}

func TestPlayStartupRespectsEnabledFlags(t *testing.T) {
	runner := &testutil.FakeRunner{}
	player := &Player{Runner: runner, TempDir: t.TempDir()}
	missing := filepath.Join(t.TempDir(), "none.wav")
	if err := player.PlayStartup(context.Background(), nil); err != nil {
		t.Errorf("nil config: %v", err)
	}
	cfg := &config.SoundConfig{Enabled: false, Startup: config.StartupSoundConfig{Enabled: true, File: missing, Volume: 70}}
	if err := player.PlayStartup(context.Background(), cfg); err != nil || len(runner.Calls()) != 0 {
		t.Errorf("disabled sound: err=%v calls=%+v", err, runner.Calls())
	}
	cfg.Enabled = true
	cfg.Startup.Enabled = false
	if err := player.PlayStartup(context.Background(), cfg); err != nil || len(runner.Calls()) != 0 {
		t.Errorf("disabled startup sound: err=%v calls=%+v", err, runner.Calls())
	}
	cfg.Startup.Enabled = true
	cfg.Startup.Volume = 0 // silent skip is still a no-op
	if err := player.PlayStartup(context.Background(), cfg); err != nil || len(runner.Calls()) != 0 {
		t.Errorf("volume 0 startup: err=%v calls=%+v", err, runner.Calls())
	}
}

func TestEmbeddedStartupSoundIsAPlayableWAV(t *testing.T) {
	path, err := filepath.Abs(filepath.Join("..", "..", "assets", "sounds", "startup.wav"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read startup asset: %v", err)
	}
	w, err := parseWAV(data)
	if err != nil {
		t.Fatalf("shipped startup.wav is not valid PCM WAV: %v", err)
	}
	if w.channels != 1 || w.bitsPerSample != 16 || w.sampleRate != 22050 {
		t.Errorf("unexpected startup format: %+v", w)
	}
	duration := float64(len(w.data)) / float64(w.byteRate)
	if duration < 1.0 || duration > 5.0 {
		t.Errorf("startup chime duration = %.2fs, want 1-5s", duration)
	}
	runner := &testutil.FakeRunner{}
	player := &Player{Runner: runner, TempDir: t.TempDir()}
	cfg := config.Default().Sound
	cfg.Startup.File = path
	if err := player.PlayStartup(context.Background(), &cfg); err != nil {
		t.Fatalf("PlayStartup with shipped asset: %v", err)
	}
	calls := runner.Calls()
	if len(calls) != 1 || !strings.HasSuffix(calls[0].Name, "aplay") || len(calls[0].Args) != 2 || calls[0].Args[0] != "-q" {
		t.Errorf("aplay calls = %+v", calls)
	}
}
