package assets

import (
	"encoding/binary"
	"testing"
)

func TestCachingMP4(t *testing.T) {
	t.Run("non-empty and under size budget", func(t *testing.T) {
		if len(CachingMP4) == 0 {
			t.Fatal("CachingMP4 is empty")
		}
		const maxSize = 200 * 1024
		if len(CachingMP4) >= maxSize {
			t.Fatalf("CachingMP4 size = %d bytes; want < %d bytes", len(CachingMP4), maxSize)
		}
	})

	t.Run("valid ISO BMFF ftyp header and faststart moov atom", func(t *testing.T) {
		if len(CachingMP4) < 8 {
			t.Fatalf("CachingMP4 too short for MP4 header: %d bytes", len(CachingMP4))
		}
		if got := string(CachingMP4[4:8]); got != "ftyp" {
			t.Fatalf("first box type = %q; want %q", got, "ftyp")
		}

		moovOffset, mdatOffset := -1, -1
		for offset := 0; offset+8 <= len(CachingMP4); {
			size := int(binary.BigEndian.Uint32(CachingMP4[offset : offset+4]))
			boxType := string(CachingMP4[offset+4 : offset+8])
			if size == 1 {
				if offset+16 > len(CachingMP4) {
					t.Fatalf("truncated extended size box %q at offset %d", boxType, offset)
				}
				size = int(binary.BigEndian.Uint64(CachingMP4[offset+8 : offset+16]))
			} else if size == 0 {
				size = len(CachingMP4) - offset
			}
			if size < 8 || offset+size > len(CachingMP4) {
				t.Fatalf("invalid box %q size %d at offset %d (total %d)", boxType, size, offset, len(CachingMP4))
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
			t.Fatal("moov atom not found in CachingMP4")
		}
		if mdatOffset != -1 && moovOffset > mdatOffset {
			t.Fatalf("moov atom (offset %d) appears after mdat (offset %d); want faststart", moovOffset, mdatOffset)
		}
	})
}
