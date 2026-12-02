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

// lineReader reads lines of any length up to a limit, which bufio.Scanner cannot do without a fixed buffer.
type lineReader struct {
	r   *bufio.Reader
	max int
}

func newLineReader(r io.Reader, max int) *lineReader {
	return &lineReader{r: bufio.NewReaderSize(r, 64*1024), max: max}
}

// next returns the next line without its line ending. A line over the limit is an error.
func (l *lineReader) next(_ []byte) (string, error) {
	var sb strings.Builder
	for {
		part, isPrefix, err := l.r.ReadLine()
		if err != nil {
			if sb.Len() > 0 && err == io.EOF {
				return sb.String(), nil
			}
			return "", err
		}
		sb.Write(part)
		if sb.Len() > l.max {
			return "", errLineTooLong
		}
		if !isPrefix {
			return sb.String(), nil
		}
	}
}
