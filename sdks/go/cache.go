package tollgate

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/tollgate/tollgate/services/compiler"
)

// loadCache reads the last good bundle from disk. The file is not trusted: it goes through the same
// checks as a bundle from the network. A missing, damaged or forged file is ignored, never fatal.
func (c *Client) loadCache() {
	if c.opts.CachePath == "" {
		return
	}
	raw, err := os.ReadFile(c.opts.CachePath)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			c.log.Warn("cannot read the bundle cache", "path", c.opts.CachePath, "err", err)
		}
		return
	}
	var s compiler.Signed
	if err := json.Unmarshal(raw, &s); err != nil {
		c.log.Warn("the bundle cache is damaged, ignoring it", "err", err)
		return
	}
	if err := c.install(&s, true); err != nil {
		c.log.Warn("the cached bundle did not pass the checks, ignoring it", "err", err)
		return
	}
	c.log.Info("started from the cached bundle", "version", c.Version())
}

// saveCache writes the bundle next to its final place and renames it, so a crash never leaves a half-written file.
func (c *Client) saveCache(s *compiler.Signed) {
	if c.opts.CachePath == "" {
		return
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return
	}
	dir := filepath.Dir(c.opts.CachePath)
	tmp, err := os.CreateTemp(dir, ".tollgate-cache-*")
	if err != nil {
		c.log.Warn("cannot write the bundle cache", "err", err)
		return
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		c.log.Warn("cannot write the bundle cache", "err", err)
		return
	}
	if err := tmp.Close(); err != nil {
		return
	}
	if err := os.Rename(tmp.Name(), c.opts.CachePath); err != nil {
		c.log.Warn("cannot write the bundle cache", "err", err)
	}
}
