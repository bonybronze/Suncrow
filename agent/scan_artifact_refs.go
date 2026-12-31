package agent

import (
	"encoding/json"
	"strings"
)

const (
	// MaxIntentArtifacts caps how many scan screenshots one intent can hand to
	// its worker.
	MaxIntentArtifacts = 4
	// MaxIntentArtifactBytes mirrors inspect_image's 10 MiB raw input ceiling
	// (vision.MaxInputBytes); vision imports agent, so the value is duplicated.
	MaxIntentArtifactBytes = 10 << 20
)

// IntentArtifactIDs returns the scan artifact ids referenced by an intent
// payload, in order. Invalid entries are ignored here: add_intent validates
// the ids before the payload is stored.
func IntentArtifactIDs(payload json.RawMessage) []int64 {
	var refs struct {
		ArtifactIDs []int64 `json:"artifact_ids"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &refs) != nil {
		return nil
	}
	out := make([]int64, 0, len(refs.ArtifactIDs))
	for _, id := range refs.ArtifactIDs {
		if id > 0 {
			out = append(out, id)
		}
	}
	return out
}

// ScanArtifactImageExt maps the allowed screenshot content types to the file
// extension used when staging them into a worker run directory.
func ScanArtifactImageExt(contentType string) (string, bool) {
	mediaType := strings.ToLower(strings.TrimSpace(contentType))
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = strings.TrimSpace(mediaType[:i])
	}
	switch mediaType {
	case "image/png":
		return ".png", true
	case "image/jpeg":
		return ".jpg", true
	case "image/webp":
		return ".webp", true
	}
	return "", false
}

// StagedIntentArtifact is one scan screenshot copied into a worker run
// directory, or the reason it could not be copied. Path is relative to the run
// directory, which is what inspect_image accepts.
type StagedIntentArtifact struct {
	SourceArtifactID int64  `json:"source_artifact_id"`
	Path             string `json:"path,omitempty"`
	Kind             string `json:"kind,omitempty"`
	ContentType      string `json:"content_type,omitempty"`
	Error            string `json:"error,omitempty"`
}
