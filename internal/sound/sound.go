// Package sound plays WAV startup sounds through ALSA (aplay). Volume is
// applied by scaling PCM samples, so playback works without a mixer daemon.
package sound

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"time"

	"oldpc2cloud/internal/config"
	"oldpc2cloud/internal/sysrun"
)

// ErrUnsupportedAudioFormat is returned for non-PCM WAV data or encodings whose
// volume OldPC2Cloud cannot scale.
var ErrUnsupportedAudioFormat = errors.New("unsupported WAV format; use uncompressed PCM with 8, 16, 24 or 32 bit samples")

// Player plays audio files on real ALSA hardware.
type Player struct {
	Runner  sysrun.Runner
	TempDir string // defaults to os.TempDir()
}

// NewPlayer creates a sound player.
func NewPlayer(runner sysrun.Runner) *Player {
	return &Player{Runner: runner}
}

// PlayStartup respects sound.enabled and sound.startup.enabled. A missing or
// silent setting is skipped without error. Playback failures are returned so
// the caller can log them without interrupting startup.
func (p *Player) PlayStartup(ctx context.Context, cfg *config.SoundConfig) error {
	if cfg == nil || !cfg.Enabled || !cfg.Startup.Enabled {
		return nil
	}
	return p.Play(ctx, cfg.Startup.File, cfg.Startup.Volume)
}

type wavFile struct {
	formatTag     uint16
	channels      uint16
	sampleRate    uint32
	bitsPerSample uint16
	blockAlign    uint16
	byteRate      uint32
	data          []byte
}

func parseWAV(data []byte) (*wavFile, error) {
	if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		return nil, fmt.Errorf("not a RIFF/WAVE file: %w", ErrUnsupportedAudioFormat)
	}
	w := &wavFile{}
	haveFmt, haveData := false, false
	for off := 12; off+8 <= len(data); {
		id := string(data[off : off+4])
		size := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
		start := off + 8
		if size < 0 || start > len(data) {
			return nil, fmt.Errorf("corrupt WAV chunk %q: %w", id, ErrUnsupportedAudioFormat)
		}
		end := start + size
		if end > len(data) {
			end = len(data)
		}
		chunk := data[start:end]
		switch id {
		case "fmt ":
			if len(chunk) < 16 {
				return nil, fmt.Errorf("short WAV fmt chunk: %w", ErrUnsupportedAudioFormat)
			}
			w.formatTag = binary.LittleEndian.Uint16(chunk[0:2])
			w.channels = binary.LittleEndian.Uint16(chunk[2:4])
			w.sampleRate = binary.LittleEndian.Uint32(chunk[4:8])
			w.byteRate = binary.LittleEndian.Uint32(chunk[8:12])
			w.blockAlign = binary.LittleEndian.Uint16(chunk[12:14])
			w.bitsPerSample = binary.LittleEndian.Uint16(chunk[14:16])
			haveFmt = true
		case "data":
			if !haveData {
				w.data = chunk
				haveData = true
			}
		}
		next := start + size
		if next <= off {
			break
		}
		if size%2 == 1 {
			next++
		}
		off = next
	}
	if !haveFmt || !haveData {
		return nil, fmt.Errorf("WAV is missing fmt or data chunk: %w", ErrUnsupportedAudioFormat)
	}
	if w.formatTag != 1 {
		return nil, fmt.Errorf("WAV format tag %d is not PCM: %w", w.formatTag, ErrUnsupportedAudioFormat)
	}
	if w.channels < 1 || w.channels > 8 || w.sampleRate < 1 {
		return nil, fmt.Errorf("unsupported WAV channel count or sample rate: %w", ErrUnsupportedAudioFormat)
	}
	switch w.bitsPerSample {
	case 8, 16, 24, 32:
	default:
		return nil, fmt.Errorf("unsupported WAV sample width %d: %w", w.bitsPerSample, ErrUnsupportedAudioFormat)
	}
	expectedAlign := uint16(int(w.channels) * int(w.bitsPerSample) / 8)
	if w.blockAlign == 0 {
		w.blockAlign = expectedAlign
	}
	if w.blockAlign != expectedAlign || len(w.data) == 0 {
		return nil, fmt.Errorf("invalid WAV frame layout: %w", ErrUnsupportedAudioFormat)
	}
	if w.byteRate == 0 {
		w.byteRate = w.sampleRate * uint32(w.blockAlign)
	}
	return w, nil
}

func clampInt64(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// scalePCM returns a copy of PCM data with every sample multiplied by volume%.
func scalePCM(w *wavFile, volume int) ([]byte, error) {
	if volume < 0 || volume > 100 {
		return nil, fmt.Errorf("volume must be between 0 and 100")
	}
	gain := float64(volume) / 100.0
	out := make([]byte, len(w.data))
	width := int(w.bitsPerSample) / 8
	frameSize := int(w.blockAlign)
	if frameSize == 0 || width == 0 {
		return nil, ErrUnsupportedAudioFormat
	}
	// Only complete frames are scaled; any trailing partial frame is kept as-is.
	usable := len(w.data) - len(w.data)%frameSize
	for off := 0; off < usable; off += width {
		switch w.bitsPerSample {
		case 8:
			// 8-bit WAV samples are unsigned with midpoint 128.
			d := float64(int(w.data[off])-128) * gain
			out[off] = byte(clampInt64(int64(math.Round(d))+128, 0, 255))
		case 16:
			s := int16(binary.LittleEndian.Uint16(w.data[off : off+2]))
			v := clampInt64(int64(math.Round(float64(s)*gain)), math.MinInt16, math.MaxInt16)
			binary.LittleEndian.PutUint16(out[off:off+2], uint16(int16(v)))
		case 24:
			s := int32(w.data[off]) | int32(w.data[off+1])<<8 | int32(w.data[off+2])<<16
			if s&0x800000 != 0 {
				s |= ^int32(0xffffff)
			}
			v := clampInt64(int64(math.Round(float64(s)*gain)), -8388608, 8388607)
			u := uint32(int32(v))
			out[off] = byte(u)
			out[off+1] = byte(u >> 8)
			out[off+2] = byte(u >> 16)
		case 32:
			s := int32(binary.LittleEndian.Uint32(w.data[off : off+4]))
			v := clampInt64(int64(math.Round(float64(s)*gain)), math.MinInt32, math.MaxInt32)
			binary.LittleEndian.PutUint32(out[off:off+4], uint32(int32(v)))
		}
	}
	copy(out[usable:], w.data[usable:])
	return out, nil
}

func encodeWAV(w *wavFile, pcm []byte) []byte {
	out := make([]byte, 44+len(pcm))
	copy(out[0:4], "RIFF")
	binary.LittleEndian.PutUint32(out[4:8], uint32(36+len(pcm)))
	copy(out[8:12], "WAVE")
	copy(out[12:16], "fmt ")
	binary.LittleEndian.PutUint32(out[16:20], 16)
	binary.LittleEndian.PutUint16(out[20:22], 1)
	binary.LittleEndian.PutUint16(out[22:24], w.channels)
	binary.LittleEndian.PutUint32(out[24:28], w.sampleRate)
	binary.LittleEndian.PutUint32(out[28:32], w.byteRate)
	binary.LittleEndian.PutUint16(out[32:34], w.blockAlign)
	binary.LittleEndian.PutUint16(out[34:36], w.bitsPerSample)
	copy(out[36:40], "data")
	binary.LittleEndian.PutUint32(out[40:44], uint32(len(pcm)))
	copy(out[44:], pcm)
	return out
}

// Play decodes a PCM WAV file, applies volume (0-100) and plays it with aplay.
func (p *Player) Play(ctx context.Context, file string, volume int) error {
	if volume < 0 || volume > 100 {
		return fmt.Errorf("startup sound volume %d is outside 0-100", volume)
	}
	if volume == 0 {
		return nil
	}
	if file == "" || !filepath.IsAbs(file) {
		return fmt.Errorf("startup sound path must be absolute")
	}
	data, err := os.ReadFile(file)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("startup sound file %s does not exist: %w", file, os.ErrNotExist)
		}
		return fmt.Errorf("read startup sound: %w", err)
	}
	w, err := parseWAV(data)
	if err != nil {
		return fmt.Errorf("parse %s: %w", file, err)
	}
	playFile := file
	var tempPath string
	if volume < 100 {
		scaled, err := scalePCM(w, volume)
		if err != nil {
			return err
		}
		encoded := encodeWAV(w, scaled)
		dir := p.TempDir
		if dir == "" {
			dir = os.TempDir()
		}
		tmp, err := os.CreateTemp(dir, "oldpc2cloud-sound-*.wav")
		if err != nil {
			return fmt.Errorf("create temporary sound file: %w", err)
		}
		tempPath = tmp.Name()
		if err := tmp.Chmod(0o600); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tempPath)
			return fmt.Errorf("protect temporary sound file: %w", err)
		}
		if _, err := tmp.Write(encoded); err != nil {
			_ = tmp.Close()
			_ = os.Remove(tempPath)
			return fmt.Errorf("write temporary sound file: %w", err)
		}
		if err := tmp.Close(); err != nil {
			_ = os.Remove(tempPath)
			return fmt.Errorf("close temporary sound file: %w", err)
		}
		defer os.Remove(tempPath)
		playFile = tempPath
	}

	aplay, err := p.Runner.LookPath("aplay")
	if err != nil {
		return fmt.Errorf("ALSA playback tool aplay is unavailable: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	duration := time.Duration(float64(len(w.data)) / float64(w.byteRate) * float64(time.Second))
	timeout := duration + 3*time.Second
	if timeout < 5*time.Second {
		timeout = 5 * time.Second
	}
	if timeout > 60*time.Second {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := p.Runner.Run(cctx, aplay, "-q", playFile); err != nil {
		return fmt.Errorf("startup sound playback failed (audio hardware may be unavailable): %w", err)
	}
	return nil
}
