package tts

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// pcm is 16-bit little-endian audio at a sample rate.
type pcm struct {
	data     []byte
	rate     int
	channels int
}

// parseWAV reads a 16-bit PCM RIFF/WAVE file, tolerating extra chunks.
func parseWAV(b []byte) (pcm, error) {
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return pcm{}, errors.New("not a WAV file")
	}
	out := pcm{rate: 8000, channels: 1}
	bits := 16
	for off := 12; off+8 <= len(b) && out.data == nil; {
		id, size := string(b[off:off+4]), int(binary.LittleEndian.Uint32(b[off+4:]))
		body := off + 8
		switch id {
		case "fmt ":
			if body+16 <= len(b) {
				out.channels = max(1, int(binary.LittleEndian.Uint16(b[body+2:])))
				out.rate = int(binary.LittleEndian.Uint32(b[body+4:]))
				bits = int(binary.LittleEndian.Uint16(b[body+14:]))
			}
		case "data":
			out.data = b[body:min(body+size, len(b))]
		}
		off = body + size + size&1
	}
	if out.data == nil {
		return pcm{}, errors.New("WAV has no data chunk")
	}
	if bits != 16 {
		return pcm{}, fmt.Errorf("unsupported WAV bit depth %d", bits)
	}
	return out, nil
}

// resample mixes to mono and converts to rate by linear interpolation, which
// is enough for speech.
func (a pcm) resample(rate int) []byte {
	mono := a.data
	if a.channels > 1 {
		frames := len(a.data) / (2 * a.channels)
		mono = make([]byte, frames*2)
		for i := range frames {
			sum := 0
			for c := range a.channels {
				sum += int(int16(binary.LittleEndian.Uint16(a.data[(i*a.channels+c)*2:])))
			}
			binary.LittleEndian.PutUint16(mono[i*2:], uint16(int16(sum/a.channels)))
		}
	}
	in := len(mono) / 2
	if a.rate == rate || a.rate <= 0 || rate <= 0 || in == 0 {
		return mono[:in*2]
	}
	n := max(1, int(int64(in)*int64(rate)/int64(a.rate)))
	out := make([]byte, n*2)
	ratio := float64(in-1) / float64(max(1, n-1))
	for i := range n {
		pos := float64(i) * ratio
		idx := int(pos)
		s0 := float64(int16(binary.LittleEndian.Uint16(mono[idx*2:])))
		s1 := s0
		if idx+1 < in {
			s1 = float64(int16(binary.LittleEndian.Uint16(mono[(idx+1)*2:])))
		}
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(s0+(s1-s0)*(pos-float64(idx)))))
	}
	return out
}

// WAV wraps 16-bit mono PCM at rate in a RIFF/WAVE header.
func WAV(data []byte, rate int) []byte {
	b := make([]byte, 44, 44+len(data))
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+len(data)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*2))
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(data)))
	return append(b, data...)
}
