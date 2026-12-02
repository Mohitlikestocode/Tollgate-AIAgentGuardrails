package tollgate

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tollgate/tollgate/services/compiler"
)

// wireUpdate is a bundle as the relay sends it. It matches compiler.Signed plus the fields around it.
type wireUpdate struct {
	Version   uint64 `json:"version"`
	KeyID     string `json:"keyId"`
	Hash      string `json:"hash"`
	Signature string `json:"signature"`
	Bundle    []byte `json:"bundle"`
}

func (w wireUpdate) signed() *compiler.Signed {
	return &compiler.Signed{Bundle: w.Bundle, Hash: w.Hash, Signature: w.Signature}
}

// Backoff is the wait before reconnect number n (0 for the first). It is "full jitter": a random
// time between zero and min(max, base * 2^n). Many clients that lost the relay together then spread
// their retries out and do not arrive as one wave.
func Backoff(n int, base, max time.Duration) time.Duration {
	if n < 0 {
		n = 0
	}
	ceil := max
	if n < 30 { // beyond that the shift would overflow, and max has long since won
		if c := base << uint(n); c > 0 && c < max {
			ceil = c
		}
	}
	if ceil <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(ceil) + 1))
}

// streamOnce makes one connection and reads it until it ends. retryAfter is the relay's own hint.
// gotData is true if at least one event arrived.
func (c *Client) streamOnce(ctx context.Context) (retryAfter time.Duration, gotData bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.opts.RelayURL, "/")+"/v1/stream", nil)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.opts.SDKKey)
	req.Header.Set("Accept", "text/event-stream")
	// Resume from what we hold. The relay sends a bundle only if it has a newer one.
	if v := c.Version(); v > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatUint(v, 10))
	}

	res, err := c.opts.HTTPClient.Do(req)
	if err != nil {
		return 0, false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		if s, perr := strconv.Atoi(res.Header.Get("Retry-After")); perr == nil && s > 0 && s < 3600 {
			retryAfter = time.Duration(s) * time.Second
		}
		if res.StatusCode == http.StatusUnauthorized {
			return retryAfter, false, errors.New("the relay rejected the SDK key (revoked, or the wrong key)")
		}
		return retryAfter, false, fmt.Errorf("the relay answered %s", res.Status)
	}

	// Watchdog: heartbeats keep arriving while the link is alive. If nothing arrives for IdleTimeout the
	// connection is dead in a way TCP has not noticed, so drop it and reconnect.
	idle := time.AfterFunc(c.opts.IdleTimeout, cancel)
	defer idle.Stop()

	sc := bufio.NewScanner(res.Body)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024) // a bundle can be large
	var name string
	var data strings.Builder
	for sc.Scan() {
		idle.Reset(c.opts.IdleTimeout)
		line := sc.Text()
		switch {
		case line == "":
			if name != "" {
				gotData = true
				c.handle(name, data.String())
			}
			name = ""
			data.Reset()
		case strings.HasPrefix(line, "event: "):
			name = line[len("event: "):]
		case strings.HasPrefix(line, "data: "):
			data.WriteString(line[len("data: "):])
		}
	}
	err = sc.Err()
	if err == nil {
		err = io.EOF
	}
	if ctx.Err() != nil && err != nil {
		err = fmt.Errorf("connection idle or closed: %w", err)
	}
	return retryAfter, gotData, err
}

func (c *Client) handle(event, data string) {
	switch event {
	case "snapshot":
		var u wireUpdate
		if err := json.Unmarshal([]byte(data), &u); err != nil {
			c.rejected.Add(1)
			c.log.Error("could not read a bundle from the relay", "err", err)
			return
		}
		c.accept(u.Version, u.signed())
	case "reset":
		// The relay says it cannot serve what we hold, for example because it is behind us after a database restore,
		// or because the key was revoked. We never go back to an older bundle, so keep ours. This is loud on purpose:
		// until it clears, new rules cannot reach this client.
		c.rejected.Add(1)
		err := fmt.Errorf("the relay sent a reset: %s", data)
		c.log.Error("the relay sent a reset, keeping the current bundle. New rules will not arrive until this is fixed", "data", data)
		if c.opts.OnReject != nil {
			c.opts.OnReject(0, err)
		}
	case "ping":
	}
}
