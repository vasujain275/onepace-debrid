package debrid

import (
	"errors"
	"testing"

	"github.com/vasujain275/onepace-debrid/internal/catalog"
)

func intPtr(v int) *int { return &v }

func TestMatchFile(t *testing.T) {
	multiFiles := []TorrentFile{
		{ID: "10", Name: "arc/Ep01 [11111111].mkv", Size: 100},
		{ID: "20", Name: "arc/Ep02 [22222222].mkv", Size: 200},
		{ID: "30", Name: "arc/Ep03 [33333333].mkv", Size: 200},
		{ID: "40", Name: `win\sub\Ep04 [AaBbCcDd].mkv`, Size: 400},
	}

	tests := []struct {
		name    string
		files   []TorrentFile
		variant catalog.StreamVariant
		wantID  string
		wantErr error
	}{
		{
			name:    "empty files returns ErrFileNotFound",
			files:   nil,
			variant: catalog.StreamVariant{CRC32: "11111111", FileName: "Ep01.mkv", FileSize: 100, FileIdx: intPtr(0)},
			wantErr: ErrFileNotFound,
		},
		{
			name:    "priority 1 crc32 matches case-insensitively and beats filename size fileIdx",
			files:   multiFiles,
			variant: catalog.StreamVariant{CRC32: "aabbccdd", FileName: "Ep01 [11111111].mkv", FileSize: 100, FileIdx: intPtr(0)},
			wantID:  "40",
		},
		{
			name:    "priority 1 crc32 with surrounding brackets",
			files:   multiFiles,
			variant: catalog.StreamVariant{CRC32: "[22222222]"},
			wantID:  "20",
		},
		{
			name:    "priority 1 crc32 ignores blank or bracket-only crc",
			files:   multiFiles,
			variant: catalog.StreamVariant{CRC32: " [] ", FileName: "Ep02 [22222222].mkv"},
			wantID:  "20",
		},
		{
			name:    "priority 2 exact basename match case-insensitive with windows backslash",
			files:   multiFiles,
			variant: catalog.StreamVariant{CRC32: "DEADBEEF", FileName: `other\dir\ep04 [aabbccdd].mkv`, FileSize: 100, FileIdx: intPtr(0)},
			wantID:  "40",
		},
		{
			name:    "priority 3 unique file size beats fileIdx",
			files:   multiFiles,
			variant: catalog.StreamVariant{FileName: "missing.mkv", FileSize: 400, FileIdx: intPtr(0)},
			wantID:  "40",
		},
		{
			name:    "ambiguous duplicate file size falls through to fileIdx",
			files:   multiFiles,
			variant: catalog.StreamVariant{FileSize: 200, FileIdx: intPtr(2)},
			wantID:  "30",
		},
		{
			name:    "ambiguous duplicate file size with no fileIdx returns ErrFileNotFound",
			files:   multiFiles,
			variant: catalog.StreamVariant{FileSize: 200},
			wantErr: ErrFileNotFound,
		},
		{
			name:    "priority 4 single-file torrent fallback beats out-of-bounds fileIdx",
			files:   []TorrentFile{{ID: "99", Name: "only.mkv", Size: 500}},
			variant: catalog.StreamVariant{CRC32: "99999999", FileName: "nope.mkv", FileSize: 1, FileIdx: intPtr(5)},
			wantID:  "99",
		},
		{
			name:    "priority 5 valid fileIdx fallback",
			files:   multiFiles,
			variant: catalog.StreamVariant{FileIdx: intPtr(1)},
			wantID:  "20",
		},
		{
			name:    "negative fileIdx returns ErrFileNotFound",
			files:   multiFiles,
			variant: catalog.StreamVariant{FileIdx: intPtr(-1)},
			wantErr: ErrFileNotFound,
		},
		{
			name:    "out-of-bounds fileIdx returns ErrFileNotFound",
			files:   multiFiles,
			variant: catalog.StreamVariant{FileIdx: intPtr(len(multiFiles))},
			wantErr: ErrFileNotFound,
		},
		{
			name:    "priority 6 no matching criteria returns ErrFileNotFound",
			files:   multiFiles,
			variant: catalog.StreamVariant{},
			wantErr: ErrFileNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := MatchFile(tc.files, tc.variant)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got.ID != tc.wantID {
				t.Fatalf("got file ID %q (%s), want %q", got.ID, got.Name, tc.wantID)
			}
		})
	}
}
