#!/usr/bin/env bash
set -euo pipefail

# Generate lightweight, dark-nautical status MP4 clips for One Pace Debrid.
# Keeps internal/assets/caching.mp4 untouched and generates the 6 error clips
# matching its 1280x720 15fps H.264 (yuv420p) + silent AAC (+faststart) format.

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
OUT_DIR="${1:-${ROOT_DIR}/internal/assets}"

if ! command -v ffmpeg >/dev/null 2>&1 || ! command -v ffprobe >/dev/null 2>&1; then
  echo "error: ffmpeg and ffprobe are required" >&2
  exit 1
fi

find_font() {
  for candidate in "$@"; do
    if [[ -f "$candidate" ]]; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done
  return 1
}

FONT_BOLD="$(find_font \
  "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf" \
  "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf" \
  "/usr/share/fonts/truetype/freefont/FreeSansBold.ttf")" || {
  echo "error: no sans-serif bold font found" >&2
  exit 1
}

FONT_REGULAR="$(find_font \
  "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf" \
  "/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf" \
  "/usr/share/fonts/truetype/freefont/FreeSans.ttf")" || {
  echo "error: no sans-serif regular font found" >&2
  exit 1
}

mkdir -p "$OUT_DIR"

render_clip() {
  local filename="$1"
  local title="$2"
  local subtitle="$3"
  local out_path="${OUT_DIR}/${filename}"
  local tmp_path="${OUT_DIR}/.${filename}.tmp.mp4"

  local vf=""
  vf+="drawbox=x=0:y=0:w=iw:h=8:color=#c81e1e:t=fill,"
  vf+="drawtext=fontfile='${FONT_BOLD}':text='${title}':fontcolor=#eab308:fontsize=54:x=(w-text_w)/2:y=250,"
  vf+="drawbox=x=(iw-220)/2:y=342:w=220:h=4:color=#c81e1e:t=fill,"
  vf+="drawtext=fontfile='${FONT_REGULAR}':text='${subtitle}':fontcolor=#f2e6c9:fontsize=27:x=(w-text_w)/2:y=382,"
  vf+="drawtext=fontfile='${FONT_REGULAR}':text='One Pace Debrid':fontcolor=#8699b2:fontsize=20:x=(w-text_w)/2:y=638"

  ffmpeg -hide_banner -loglevel error -y \
    -f lavfi -i "color=c=#0b1320:s=1280x720:r=15:d=4" \
    -f lavfi -i "anullsrc=channel_layout=stereo:sample_rate=44100" \
    -vf "$vf" \
    -c:v libx264 -tune stillimage -profile:v high -level:v 3.1 \
    -pix_fmt yuv420p -crf 30 -preset slow -g 60 \
    -c:a aac -b:a 2k -shortest \
    -movflags +faststart \
    "$tmp_path"

  mv -f "$tmp_path" "$out_path"

  local size_bytes
  size_bytes="$(wc -c < "$out_path")"
  local vcodec acodec dims
  vcodec="$(ffprobe -v error -select_streams v:0 -show_entries stream=codec_name -of default=nw=1:nk=1 "$out_path")"
  acodec="$(ffprobe -v error -select_streams a:0 -show_entries stream=codec_name -of default=nw=1:nk=1 "$out_path")"
  dims="$(ffprobe -v error -select_streams v:0 -show_entries stream=width,height -of csv=p=0:s=x "$out_path")"

  printf "%-24s %6d bytes  video=%s (%s)  audio=%s\n" \
    "$filename" "$size_bytes" "$vcodec" "$dims" "$acodec"
}

render_clip "auth_error.mp4" \
  "Invalid or Expired API Key" \
  "Update your debrid key on /configure and reinstall."

render_clip "quota_exceeded.mp4" \
  "Provider Quota Reached" \
  "Your debrid account limit was reached. Check your plan."

render_clip "rate_limited.mp4" \
  "Too Many Requests" \
  "The debrid provider rate-limited this request. Retry shortly."

render_clip "uncached_disabled.mp4" \
  "Stream Not Cached" \
  "Enable Allow Uncached in /configure or pick another stream."

render_clip "not_found.mp4" \
  "Episode or File Not Found" \
  "Try another variant or refresh your addon catalog."

render_clip "provider_error.mp4" \
  "Provider Temporarily Unavailable" \
  "Could not reach the debrid service. Please retry in a moment."
