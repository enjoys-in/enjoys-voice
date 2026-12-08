package realtime

import "encoding/binary"

// resampler lowers the rate of 16-bit little-endian mono PCM by averaging
// the input samples each output sample spans, which also damps what the
// lower rate cannot carry. It keeps its state across chunks and reuses its
// output buffer; to must not exceed from.
type resampler struct {
	from, to int
	pos      int
	sum, n   int
	buf      []byte
}

func newResampler(from, to int) *resampler { return &resampler{from: from, to: to} }

// convert returns pcm at the lower rate, valid until the next call.
func (r *resampler) convert(pcm []byte) []byte {
	r.buf = r.buf[:0]
	for i := 0; i+1 < len(pcm); i += 2 {
		r.sum += int(int16(binary.LittleEndian.Uint16(pcm[i:])))
		r.n++
		if r.pos += r.to; r.pos >= r.from {
			r.pos -= r.from
			r.buf = binary.LittleEndian.AppendUint16(r.buf, uint16(int16(r.sum/r.n)))
			r.sum, r.n = 0, 0
		}
	}
	return r.buf
}
