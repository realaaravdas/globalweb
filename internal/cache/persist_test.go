package cache

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSnapshotRoundTrip(t *testing.T) {
	c := New(1 << 20)
	c.Set("a", []byte("1"), time.Hour)
	c.Set("b", []byte("2"), time.Hour)
	c.Set("gone", []byte("x"), time.Millisecond)
	time.Sleep(5 * time.Millisecond)
	c.Get("a") // a becomes most recent

	path := filepath.Join(t.TempDir(), "sub", "cache.gz")
	if err := c.SaveFile(path); err != nil {
		t.Fatal(err)
	}
	d := New(1 << 20)
	n, err := d.LoadFile(path)
	if err != nil || n != 2 {
		t.Fatalf("loaded %d, err %v", n, err)
	}
	if v, ok := d.Get("a"); !ok || string(v) != "1" {
		t.Fatal("a missing")
	}
	if _, ok := d.Get("gone"); ok {
		t.Fatal("expired entry restored")
	}
	if n, err := New(1 << 20).LoadFile(filepath.Join(t.TempDir(), "none")); n != 0 || err != nil {
		t.Fatalf("missing file: %d %v", n, err)
	}
}
