package cache

import (
	"compress/gzip"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const snapshotMagic = "wikinova-cache-v1"

type snapshotEntry struct {
	Key       string
	Value     []byte
	ExpiresAt time.Time
}

// Save writes every fresh entry to w as a gzip-compressed gob stream, oldest
// first so that Load restores the LRU order.
func (c *Cache) Save(w io.Writer) error {
	c.mu.Lock()
	now := c.now()
	entries := make([]snapshotEntry, 0, len(c.items))
	for el := c.order.Back(); el != nil; el = el.Prev() {
		e := el.Value.(*entry)
		if now.Before(e.expiresAt) {
			entries = append(entries, snapshotEntry{e.key, e.value, e.expiresAt})
		}
	}
	c.mu.Unlock() // values are immutable, so encoding can happen unlocked

	zw := gzip.NewWriter(w)
	enc := gob.NewEncoder(zw)
	err := enc.Encode(snapshotMagic)
	for i := 0; err == nil && i < len(entries); i++ {
		err = enc.Encode(entries[i])
	}
	if err == nil {
		err = zw.Close()
	}
	return err
}

// SaveFile writes a snapshot to path. The write is atomic (temp file +
// rename), so a crash never leaves a torn snapshot.
func (c *Cache) SaveFile(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cache-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = c.Save(tmp)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	c.dirty.Store(false)
	return nil
}

// LoadFile restores a snapshot written by SaveFile and returns the number of
// entries loaded. A missing file is not an error; a corrupt one is reported
// and whatever was read before the damage is kept.
func (c *Cache) LoadFile(path string) (int, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	return c.Load(f)
}

// Load restores a snapshot written by Save and returns the number of entries
// loaded.
func (c *Cache) Load(r io.Reader) (int, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return 0, fmt.Errorf("cache snapshot: %w", err)
	}
	dec := gob.NewDecoder(zr)
	var magic string
	if err := dec.Decode(&magic); err != nil || magic != snapshotMagic {
		return 0, errors.New("cache snapshot: unrecognised format")
	}
	n := 0
	for {
		var e snapshotEntry
		if err := dec.Decode(&e); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return n, fmt.Errorf("cache snapshot: %w", err)
		}
		if ttl := e.ExpiresAt.Sub(c.now()); ttl > 0 {
			c.Set(e.Key, e.Value, ttl)
			n++
		}
	}
	c.dirty.Store(false)
	return n, nil
}

// Persist saves a snapshot every interval while there are unsaved changes and
// once more when ctx is cancelled. It blocks until then.
func (c *Cache) Persist(ctx context.Context, path string, interval time.Duration, onErr func(error)) {
	t := time.NewTicker(interval)
	defer t.Stop()
	save := func() {
		if c.dirty.Load() {
			if err := c.SaveFile(path); err != nil && onErr != nil {
				onErr(err)
			}
		}
	}
	for {
		select {
		case <-ctx.Done():
			save()
			return
		case <-t.C:
			save()
		}
	}
}
