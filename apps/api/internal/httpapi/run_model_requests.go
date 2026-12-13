package httpapi

import (
	"maps"
	"net/http"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/inference/capture"
)

type modelRequestDebugRecord struct {
	Envelope   domain.ModelRequestEnvelope `json:"envelope"`
	Capture    domain.ModelRequestCapture  `json:"capture"`
	Manifest   *domain.ContextManifest     `json:"manifest,omitempty"`
	SourceDiff modelRequestSourceDiff      `json:"source_diff"`
}

type modelRequestSourceDiff struct {
	EnvelopeSelectedTokens map[string]int `json:"envelope_selected_tokens"`
	ManifestSelectedTokens map[string]int `json:"manifest_selected_tokens"`
	ManifestExcludedTokens map[string]int `json:"manifest_excluded_tokens"`
	MatchesEnvelope        bool           `json:"matches_envelope"`
}

type modelRequestDebugResponse struct {
	RunID                    string                    `json:"run_id"`
	ReconstructabilityStatus string                    `json:"reconstructability_status"`
	InvariantError           string                    `json:"invariant_error,omitempty"`
	Records                  []modelRequestDebugRecord `json:"records"`
}

func (h *Handler) listModelRequests(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/runs/"))
	id = strings.TrimSpace(strings.TrimSuffix(id, "/model_requests"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	scoped := h.scopedStore(r)
	run, ok := requireRun(w, r, scoped, id)
	if !ok {
		return
	}
	records, err := scoped.ListModelRequestRecords(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	events, err := scoped.ListRunEvents(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	manifests, invariantErr := capture.InspectRequests(run, records, events)
	includeContent := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_content")), "true")
	items := make([]modelRequestDebugRecord, 0, len(records))
	for _, record := range records {
		if !includeContent {
			record.Capture.Content = ""
		}
		item := modelRequestDebugRecord{Envelope: record.Envelope, Capture: record.Capture, SourceDiff: modelRequestSourceDiff{
			EnvelopeSelectedTokens: map[string]int{},
			ManifestSelectedTokens: map[string]int{}, ManifestExcludedTokens: map[string]int{},
		}}
		maps.Copy(item.SourceDiff.EnvelopeSelectedTokens, record.Envelope.SourceTokenBreakdown)
		if manifest, exists := manifests[record.Envelope.ContextManifestID]; exists {
			item.Manifest = &manifest
			item.SourceDiff.ManifestSelectedTokens = manifest.TokensBySource(true)
			item.SourceDiff.ManifestExcludedTokens = manifest.TokensBySource(false)
			item.SourceDiff.MatchesEnvelope = capture.SameTokenBreakdown(item.SourceDiff.EnvelopeSelectedTokens, item.SourceDiff.ManifestSelectedTokens)
		}
		items = append(items, item)
	}
	response := modelRequestDebugResponse{RunID: id, ReconstructabilityStatus: "valid", Records: items}
	if invariantErr != nil {
		response.ReconstructabilityStatus = "invalid"
		response.InvariantError = invariantErr.Error()
	}
	writeJSON(w, http.StatusOK, response)
}
