package realtime

import (
	"encoding/binary"
	"math"
	"slices"
	"testing"
)

func pcm16(samples ...int16) []byte {
	b := make([]byte, 0, len(samples)*2)
	for _, s := range samples {
		b = binary.LittleEndian.AppendUint16(b, uint16(s))
	}
	return b
}

func samples(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(binary.LittleEndian.Uint16(b[i*2:]))
	}
	return out
}

func TestResamplerAverages(t *testing.T) {
	r := newResampler(24000, 8000)
	if got := samples(r.convert(pcm16(3, 6, 9, 30, 30, 30, -3, -6))); !slices.Equal(got, []int16{6, 30}) {
		t.Fatalf("24 kHz to 8 kHz: %v", got)
	}
	if got := samples(r.convert(pcm16(-9))); !slices.Equal(got, []int16{-6}) {
		t.Fatalf("samples left over must carry into the next chunk: %v", got)
	}
}

func TestResamplerChunks(t *testing.T) {
	tone := make([]int16, 4800)
	for i := range tone {
		tone[i] = int16(8000 * math.Sin(2*math.Pi*440*float64(i)/24000))
	}
	whole := slices.Clone(newResampler(24000, 8000).convert(pcm16(tone...)))
	if len(whole) != 1600*2 {
		t.Fatalf("200 ms at 24 kHz must give 200 ms at 8 kHz: %d bytes", len(whole))
	}
	r := newResampler(24000, 8000)
	var split []byte
	for _, n := range []int{7, 1000, 2, 3791} {
		split = append(split, r.convert(pcm16(tone[:n]...))...)
		tone = tone[n:]
	}
	if !slices.Equal(whole, split) {
		t.Fatal("chunking must not change the output")
	}
	if allocs := testing.AllocsPerRun(10, func() { r.convert(whole) }); allocs != 0 {
		t.Fatalf("convert allocates %v times", allocs)
	}
}
