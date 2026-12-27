package addon

// ManifestID uniquely identifies the One Pace Debrid Stremio addon.
const ManifestID = "dev.vasujain.onepace-debrid"

// Manifest describes the addon capabilities returned at /manifest.json.
type Manifest struct {
	ID            string                `json:"id"`
	Version       string                `json:"version"`
	Name          string                `json:"name"`
	Description   string                `json:"description"`
	Types         []string              `json:"types"`
	IDPrefixes    []string              `json:"idPrefixes,omitempty"`
	Resources     []any                 `json:"resources"`
	Catalogs      []ManifestCatalog     `json:"catalogs"`
	BehaviorHints ManifestBehaviorHints `json:"behaviorHints"`
}

// ManifestResource describes a typed Stremio resource entry.
type ManifestResource struct {
	Name       string   `json:"name"`
	Types      []string `json:"types"`
	IDPrefixes []string `json:"idPrefixes,omitempty"`
}

// ManifestCatalog declares a Stremio catalog feed.
type ManifestCatalog struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Extra []ManifestExtra `json:"extra,omitempty"`
}

// ManifestExtra describes an optional or required catalog query parameter.
type ManifestExtra struct {
	Name       string   `json:"name"`
	IsRequired bool     `json:"isRequired"`
	Options    []string `json:"options,omitempty"`
}

// ManifestBehaviorHints advertises configuration capabilities to Stremio clients.
type ManifestBehaviorHints struct {
	Configurable          bool `json:"configurable"`
	ConfigurationRequired bool `json:"configurationRequired"`
}

// StreamResponse is the Stremio /stream response payload.
type StreamResponse struct {
	Streams []StreamObject `json:"streams"`
}

// StreamObject represents a single playable or informational stream option.
type StreamObject struct {
	Name          string               `json:"name"`
	Title         string               `json:"title"`
	URL           string               `json:"url,omitempty"`
	InfoHash      string               `json:"infoHash,omitempty"`
	FileIdx       *int                 `json:"fileIdx,omitempty"`
	Sources       []string             `json:"sources,omitempty"`
	Subtitles     []StreamSubtitle     `json:"subtitles,omitempty"`
	BehaviorHints *StreamBehaviorHints `json:"behaviorHints,omitempty"`
}

// StreamSubtitle attaches an external subtitle track URL to a stream.
type StreamSubtitle struct {
	ID   string `json:"id"`
	Lang string `json:"lang"`
	URL  string `json:"url"`
}

// StreamBehaviorHints provides Stremio playback grouping and filename hints.
type StreamBehaviorHints struct {
	BingeGroup  string `json:"bingeGroup,omitempty"`
	Filename    string `json:"filename,omitempty"`
	NotWebReady bool   `json:"notWebReady,omitempty"`
}
