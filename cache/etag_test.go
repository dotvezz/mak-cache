package cache

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"hash/crc32"
	"strconv"
	"testing"

	"github.com/dotvezz/mak-cache/config"
)

func TestGenerateEtag(t *testing.T) {
	entry := &Entry{
		Body: []byte("hello world"),
	}

	t.Run("Disabled", func(t *testing.T) {
		cfg := config.ETagConfig{Disable: true}
		if got := GenerateEtag(entry, cfg); got != "" {
			t.Errorf("expected empty string, got %q", got)
		}
	})

	t.Run("CRC32", func(t *testing.T) {
		cfg := config.ETagConfig{CRC32: true}
		expected := strconv.FormatUint(uint64(crc32.ChecksumIEEE(entry.Body)), 16)
		if got := GenerateEtag(entry, cfg); got != expected {
			t.Errorf("expected %q, got %q", expected, got)
		}
	})

	t.Run("SHA256", func(t *testing.T) {
		cfg := config.ETagConfig{SHA256: true}
		sum := sha256.Sum256(entry.Body)
		expected := hex.EncodeToString(sum[:])
		if got := GenerateEtag(entry, cfg); got != expected {
			t.Errorf("expected %q, got %q", expected, got)
		}
	})

	t.Run("MD5 (default)", func(t *testing.T) {
		cfg := config.ETagConfig{}
		sum := md5.Sum(entry.Body)
		expected := `"` + hex.EncodeToString(sum[:]) + `"`
		if got := GenerateEtag(entry, cfg); got != expected {
			t.Errorf("expected %q, got %q", expected, got)
		}
	})

	t.Run("Disabled takes precedence over CRC32 and SHA256", func(t *testing.T) {
		cfg := config.ETagConfig{Disable: true, CRC32: true, SHA256: true}
		if got := GenerateEtag(entry, cfg); got != "" {
			t.Errorf("expected empty string when Disable is true, got %q", got)
		}
	})

	t.Run("Empty body", func(t *testing.T) {
		empty := &Entry{Body: nil}

		md5Sum := md5.Sum(nil)
		if got, want := GenerateEtag(empty, config.ETagConfig{}), `"`+hex.EncodeToString(md5Sum[:])+`"`; got != want {
			t.Errorf("MD5 empty body = %q, want %q", got, want)
		}

		crcWant := strconv.FormatUint(uint64(crc32.ChecksumIEEE(nil)), 16)
		if got := GenerateEtag(empty, config.ETagConfig{CRC32: true}); got != crcWant {
			t.Errorf("CRC32 empty body = %q, want %q", got, crcWant)
		}

		shaSum := sha256.Sum256(nil)
		if got, want := GenerateEtag(empty, config.ETagConfig{SHA256: true}), hex.EncodeToString(shaSum[:]); got != want {
			t.Errorf("SHA256 empty body = %q, want %q", got, want)
		}
	})
}
