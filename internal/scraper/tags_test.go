package scraper

import "testing"

func TestParseReleaseTags(t *testing.T) {
	tests := []struct {
		name     string
		fileName string
		want     ReleaseTags
	}{
		{
			name:     "standard one pace 1080p",
			fileName: "[One Pace][1097-1098] Egghead 23 [1080p][A2AF36C9].mkv",
			want:     ReleaseTags{Resolution: "1080p"},
		},
		{
			name:     "hevc 10bit hdr10 2160p",
			fileName: "[One Pace][900] Wano 01 [2160p][H.265][10-bit][HDR10][1234ABCD].mkv",
			want:     ReleaseTags{Codec: "H.265", BitDepth: "10bit", HDR: "HDR10", Resolution: "2160p"},
		},
		{
			name:     "dot separated h264 8bit dv",
			fileName: "One.Pace.2160p.WEB-DL.H.264.8-bit.DV.mkv",
			want:     ReleaseTags{Codec: "H.264", BitDepth: "8bit", HDR: "DV", Resolution: "2160p"},
		},
		{
			name:     "av1 hdr 480p",
			fileName: "[One Pace][100] Skypiea 01 [480p][AV1][HDR][CAFEBABE].mkv",
			want:     ReleaseTags{Codec: "AV1", HDR: "HDR", Resolution: "480p"},
		},
		{
			name:     "x265 hi10p 720p",
			fileName: "[One Pace] Romance Dawn 01 (720p x265 Hi10p).mkv",
			want:     ReleaseTags{Codec: "H.265", BitDepth: "10bit", Resolution: "720p"},
		},
		{
			name:     "avc 8bit 4k",
			fileName: "[One Pace] Dressrosa 10 [4K][AVC][8bit].mp4",
			want:     ReleaseTags{Codec: "H.264", BitDepth: "8bit", Resolution: "2160p"},
		},
		{
			name:     "no false positives on adventure or wav1",
			fileName: "/downloads/Adventure in Arabasta WAV1 [DEADBEEF].mkv",
			want:     ReleaseTags{},
		},
		{
			name:     "underscore separated h_265 and 10_bit",
			fileName: "One_Pace_10_bit_H_265.mkv",
			want:     ReleaseTags{Codec: "H.265", BitDepth: "10bit"},
		},
		{
			name:     "empty filename",
			fileName: "",
			want:     ReleaseTags{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseReleaseTags(tc.fileName)
			if got != tc.want {
				t.Fatalf("ParseReleaseTags(%q) = %+v, want %+v", tc.fileName, got, tc.want)
			}
		})
	}
}
