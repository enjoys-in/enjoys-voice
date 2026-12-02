package drachtio

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// The drachtio wire protocol frames every message as
//
//	<byte length>#<msgId>|<type>|<field>|...[\r\n<raw SIP message>]
//
// where the byte length covers everything after the '#'.

const crlf = "\r\n"

// maxFrame guards against a corrupt length prefix allocating unbounded memory.
const maxFrame = 16 << 20

// encodeFrame builds a frame for the given message id and payload.
func encodeFrame(msgID, payload string) []byte {
	body := msgID + "|" + payload
	return []byte(strconv.Itoa(len(body)) + "#" + body)
}

// frameReader decodes frames from a byte stream.
type frameReader struct {
	r *bufio.Reader
}

func newFrameReader(r io.Reader) *frameReader {
	return &frameReader{r: bufio.NewReaderSize(r, 64<<10)}
}

// next returns the next complete frame body (everything after '#').
func (f *frameReader) next() (string, error) {
	prefix, err := f.r.ReadString('#')
	if err != nil {
		return "", err
	}
	n, err := strconv.Atoi(strings.TrimSpace(prefix[:len(prefix)-1]))
	if err != nil || n <= 0 || n > maxFrame {
		return "", fmt.Errorf("drachtio: invalid frame length prefix %q", prefix)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(f.r, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

// splitMessage separates the '|' delimited leader from the SIP payload that
// follows the first CRLF.
func splitMessage(msg string) (tokens []string, raw string) {
	leader := msg
	if pos := strings.IndexByte(msg, '\r'); pos >= 0 {
		leader = msg[:pos]
		if pos+2 <= len(msg) {
			raw = msg[pos+2:]
		}
	}
	return strings.Split(leader, "|"), raw
}

// tok returns tokens[i] or "" when out of range.
func tok(tokens []string, i int) string {
	if i < len(tokens) {
		return tokens[i]
	}
	return ""
}
