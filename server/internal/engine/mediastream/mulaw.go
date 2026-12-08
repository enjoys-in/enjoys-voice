package mediastream

import "encoding/binary"

// G.711 mu-law, as cloud trunks stream call audio (ITU-T G.711, Sun g711.c).

const (
	muBias = 0x84
	muClip = 32635
)

var muDecode = func() (t [256]int16) {
	for i := range t {
		u := ^byte(i)
		v := (int(u&0x0f)<<3 + muBias) << ((u & 0x70) >> 4)
		if u&0x80 != 0 {
			t[i] = int16(muBias - v)
		} else {
			t[i] = int16(v - muBias)
		}
	}
	return t
}()

// MulawToPCM decodes mu-law bytes to 16-bit little-endian PCM.
func MulawToPCM(mulaw []byte) []byte {
	out := make([]byte, len(mulaw)*2)
	for i, b := range mulaw {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(muDecode[b]))
	}
	return out
}

// PCMToMulaw encodes 16-bit little-endian PCM to mu-law, ignoring a trailing
// odd byte.
func PCMToMulaw(pcm []byte) []byte {
	out := make([]byte, len(pcm)/2)
	for i := range out {
		out[i] = muEncode(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
	}
	return out
}

func muEncode(sample int16) byte {
	s := int(sample)
	sign := 0
	if s < 0 {
		sign, s = 0x80, -s
	}
	s = min(s, muClip) + muBias
	exp := 7
	for mask := 0x4000; s&mask == 0 && exp > 0; mask >>= 1 {
		exp--
	}
	mant := (s >> (exp + 3)) & 0x0f
	return ^byte(sign | exp<<4 | mant)
}
