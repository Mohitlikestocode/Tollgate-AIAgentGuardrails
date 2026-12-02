package gateway

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strings"
)

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

var errLineTooLong = errors.New("line too long")

// lineReader reads lines of any length up to a limit. Server-Sent Events end a line with \n, \r\n or a bare \r,
// and all three are handled, so a stream cannot hide a message from the scanner behind an unusual line ending.
type lineReader struct {
	r   *bufio.Reader
	max int
}

func newLineReader(r io.Reader, max int) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64*1024), max: max}
}

// next returns the next line without its line ending. A line over the limit is an error.
func (l *lineReader) next() (string, error) {
	var sb strings.Builder
	for {
		b, err := l.r.ReadByte()
		if err != nil {
			if sb.Len() > 0 && err == io.EOF {
				return sb.String(), nil
			}
			return "", err
		}
		switch b {
		case '\n':
			return sb.String(), nil
		case '\r':
			if nb, err := l.r.Peek(1); err == nil && nb[0] == '\n' {
				_, _ = l.r.ReadByte()
			}
			return sb.String(), nil
		}
		sb.WriteByte(b)
		if sb.Len() > l.max {
			return "", errLineTooLong
		}
	}
}
