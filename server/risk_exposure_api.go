package server

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/LCUstiEcho/suncrow/db"
)

type riskCoverageFacts struct {
	ExternalAssets         int  `json:"external_assets"`
	WithTechnologies       int  `json:"with_technologies"`
	WithStructured         int  `json:"with_structured"`
	WithComponents         int  `json:"with_components"`
	WithKnownVersion       int  `json:"with_known_version"`
	MappedToRuleProducts   int  `json:"mapped_to_rule_products"`
	MappedWithKnownVersion int  `json:"mapped_with_known_version"`
	RuleCVEs               int  `json:"rule_cves"`
	RulesAvailable         bool `json:"rules_available"`
}

type riskExposureOverviewResponse struct {
	CompanyID int64                   `json:"company_id"`
	Coverage  riskCoverageFacts       `json:"coverage"`
	Summary   *db.RiskExposureSummary `json:"summary"`
}

var riskRuleProductsCache struct {
	sync.Mutex
	loaded   time.Time
	keys     map[string]bool
	cveCount int
}

const riskRuleProductsTTL = 10 * time.Minute

// riskRuleProductKeys returns the product phrases referenced by stored NVD
// rules. It is cached because coverage is a read-only summary page and does
// not need to parse 16k rules on every request.
func (s *Server) riskRuleProductKeys(ctx context.Context) (map[string]bool, int, error) {
	riskRuleProductsCache.Lock()
	defer riskRuleProductsCache.Unlock()
	if riskRuleProductsCache.keys != nil && time.Since(riskRuleProductsCache.loaded) < riskRuleProductsTTL {
		return riskRuleProductsCache.keys, riskRuleProductsCache.cveCount, nil
	}
	cves, err := s.m.PG().RiskCalendar().RiskIntelForMatch(ctx)
	if err != nil {
		return nil, 0, err
	}
	keys := map[string]bool{}
	cveCount := 0
	for _, c := range cves {
		if c.MatchRules.SchemaVersion != riskMatchRulesSchemaVersion {
			continue
		}
		cveCount++
		for _, cfg := range c.MatchRules.Configurations {
			for _, node := range cfg.Nodes {
				for _, criterion := range node.Criteria {
					vendor, product := cpeVendorProduct(criterion.CPE)
					if product == "" {
						continue
					}
					keys[product] = true
					for _, phrase := range riskProductPhrases(vendor, product) {
						keys[phrase] = true
					}
				}
			}
		}
	}
	riskRuleProductsCache.keys = keys
	riskRuleProductsCache.cveCount = cveCount
	riskRuleProductsCache.loaded = time.Now()
	return keys, cveCount, nil
}

// riskExposureOverview is GET /api/scan/risk/exposure-overview. It returns
// what the matcher can see (coverage facts) next to what it concluded
// (confirmed affected vs version-to-verify leads), scoped to one company or to
// all companies. Industry-wide CVEs never enter these numbers.
func (s *Server) riskExposureOverview(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "postgres is not configured")
		return
	}
	ctx := r.Context()
	companyID, _ := strconv.ParseInt(r.URL.Query().Get("company_id"), 10, 64)
	if companyID < 0 {
		companyID = 0
	}
	groupLimit := 10
	if raw := strings.TrimSpace(r.URL.Query().Get("group_limit")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			writeErr(w, http.StatusBadRequest, "group_limit must be between 1 and 100")
			return
		}
		groupLimit = value
	}
	groupOffset, err := riskCalendarOffsetParam(r.URL.Query().Get("group_offset"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "group_offset must be a non-negative integer")
		return
	}
	store := pg.RiskCalendar()
	counts, err := store.RiskAssetCoverageCounts(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	summary, err := store.RiskExposureSummary(ctx, companyID, groupLimit, groupOffset)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := riskExposureOverviewResponse{
		CompanyID: companyID,
		Coverage: riskCoverageFacts{
			ExternalAssets:   counts.External,
			WithTechnologies: counts.WithTechnologies,
			WithStructured:   counts.WithStructured,
		},
		Summary: summary,
	}
	assets, err := store.RiskIntelAssets(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	ruleKeys, ruleCVEs, ruleErr := s.riskRuleProductKeys(ctx)
	if ruleErr != nil {
		log.Printf("[risk-exposure] load rule product keys: %v", ruleErr)
	} else {
		resp.Coverage.RulesAvailable = true
		resp.Coverage.RuleCVEs = ruleCVEs
	}
	for _, asset := range assets {
		components := riskIntelComponents(asset)
		if len(components) == 0 {
			continue
		}
		resp.Coverage.WithComponents++
		known, mapped, mappedKnown := false, false, false
		for _, comp := range components {
			versioned := comp.VersionState == riskVersionKnown || comp.VersionState == riskVersionConflict
			if versioned {
				known = true
			}
			if resp.Coverage.RulesAvailable &&
				(ruleKeys[comp.ProductKey] || (comp.CPEProduct != "" && ruleKeys[comp.CPEProduct])) {
				mapped = true
				if versioned {
					mappedKnown = true
				}
			}
		}
		if known {
			resp.Coverage.WithKnownVersion++
		}
		if mapped {
			resp.Coverage.MappedToRuleProducts++
		}
		if mappedKnown {
			resp.Coverage.MappedWithKnownVersion++
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// riskLeads is GET /api/scan/risk/leads. It pages through the active
// version-to-verify leads behind the overview's product groups so the UI can
// show which assets and CVEs make up a group.
func (s *Server) riskLeads(w http.ResponseWriter, r *http.Request) {
	pg := s.m.PG()
	if pg == nil {
		writeErr(w, http.StatusServiceUnavailable, "postgres is not configured")
		return
	}
	q := r.URL.Query()
	companyID, _ := strconv.ParseInt(q.Get("company_id"), 10, 64)
	if companyID < 0 {
		companyID = 0
	}
	limit, err := riskLeadLimitParam(q.Get("limit"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "limit must be between 1 and 200")
		return
	}
	offset, err := riskCalendarOffsetParam(q.Get("offset"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "offset must be a non-negative integer")
		return
	}
	status := strings.TrimSpace(q.Get("status"))
	if status != "" && status != "unverified" && status != "confirmed" {
		writeErr(w, http.StatusBadRequest, "status must be unverified or confirmed")
		return
	}
	page, err := pg.RiskCalendar().ListRiskLeads(r.Context(), db.RiskLeadFilter{
		CompanyID:  companyID,
		ProductKey: strings.TrimSpace(q.Get("product_key")),
		Status:     status,
		Limit:      limit,
		Offset:     offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func riskLeadLimitParam(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 50, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > 200 {
		return 0, strconv.ErrSyntax
	}
	return value, nil
}
