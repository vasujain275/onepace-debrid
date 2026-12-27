package assets

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
)

func assertValidFaststartMP4(t *testing.T, name string, data []byte) {
	t.Helper()
	if len(data) == 0 {
		t.Fatalf("%s is empty", name)
	}
	const maxSize = 200 * 1024
	if len(data) >= maxSize {
		t.Fatalf("%s size = %d bytes; want < %d bytes", name, len(data), maxSize)
	}
	if len(data) < 8 {
		t.Fatalf("%s too short for MP4 header: %d bytes", name, len(data))
	}
	if got := string(data[4:8]); got != "ftyp" {
		t.Fatalf("%s first box type = %q; want %q", name, got, "ftyp")
	}

	moovOffset, mdatOffset := -1, -1
	for offset := 0; offset+8 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		boxType := string(data[offset+4 : offset+8])
		if size == 1 {
			if offset+16 > len(data) {
				t.Fatalf("%s truncated extended size box %q at offset %d", name, boxType, offset)
			}
			size = int(binary.BigEndian.Uint64(data[offset+8 : offset+16]))
		} else if size == 0 {
			size = len(data) - offset
		}
		if size < 8 || offset+size > len(data) {
			t.Fatalf("%s invalid box %q size %d at offset %d (total %d)", name, boxType, size, offset, len(data))
		}

		if boxType == "moov" && moovOffset == -1 {
			moovOffset = offset
		}
		if boxType == "mdat" && mdatOffset == -1 {
			mdatOffset = offset
		}
		offset += size
	}

	if moovOffset == -1 {
		t.Fatalf("%s moov atom not found", name)
	}
	if mdatOffset != -1 && moovOffset > mdatOffset {
		t.Fatalf("%s moov atom (offset %d) appears after mdat (offset %d); want faststart", name, moovOffset, mdatOffset)
	}
}

func TestCachingMP4(t *testing.T) {
	assertValidFaststartMP4(t, "CachingMP4", CachingMP4)
}

func TestStatusVideos(t *testing.T) {
	wantNames := []string{
		"auth_error.mp4",
		"caching.mp4",
		"not_found.mp4",
		"provider_error.mp4",
		"quota_exceeded.mp4",
		"rate_limited.mp4",
		"uncached_disabled.mp4",
	}

	gotNames := StatusVideoNames()
	if !slices.Equal(gotNames, wantNames) {
		t.Fatalf("StatusVideoNames() = %v; want %v", gotNames, wantNames)
	}

	keys := []string{
		StatusAuthError,
		StatusCaching,
		StatusNotFound,
		StatusProviderError,
		StatusQuotaExceeded,
		StatusRateLimited,
		StatusUncachedDisabled,
	}

	for i, name := range wantNames {
		t.Run(name, func(t *testing.T) {
			data, ok := StatusVideo(name)
			if !ok {
				t.Fatalf("StatusVideo(%q) = false; want true", name)
			}
			assertValidFaststartMP4(t, name, data)

			byKey, okKey := StatusVideo(keys[i])
			if !okKey {
				t.Fatalf("StatusVideo(%q) = false; want true", keys[i])
			}
			if !bytes.Equal(data, byKey) {
				t.Fatalf("StatusVideo(%q) != StatusVideo(%q)", name, keys[i])
			}
		})
	}

	t.Run("rejects path traversal and unknown names", func(t *testing.T) {
		invalid := []string{
			"",
			"../etc/passwd",
			"../../assets/caching.mp4",
			"/assets/caching.mp4",
			"./caching.mp4",
			"caching.MP4",
			"unknown.mp4",
			"unknown",
			"assets.go",
			"caching.mp4\x00",
		}
		for _, bad := range invalid {
			if data, ok := StatusVideo(bad); ok || data != nil {
				t.Fatalf("StatusVideo(%q) = (%d bytes, %v); want (nil, false)", bad, len(data), ok)
			}
		}
	})

	t.Run("returned slice is isolated from embedded backing data", func(t *testing.T) {
		first, ok := StatusVideo("caching.mp4")
		if !ok || len(first) == 0 {
			t.Fatalf("StatusVideo(caching.mp4) failed")
		}
		orig := first[0]
		first[0] ^= 0xff

		second, ok := StatusVideo(StatusCaching)
		if !ok || len(second) == 0 {
			t.Fatalf("StatusVideo(%q) failed", StatusCaching)
		}
		if second[0] != orig || CachingMP4[0] != orig {
			t.Fatalf("mutating StatusVideo slice corrupted backing data: got second[0]=%#x CachingMP4[0]=%#x, want %#x", second[0], CachingMP4[0], orig)
		}
	})
}
