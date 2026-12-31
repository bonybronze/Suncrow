package server

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/LCUstiEcho/suncrow/db"
)

const riskMatchRulesSchemaVersion = 1

func buildRiskMatchRules(configurations []nvdConfiguration) (db.RiskMatchRuleSet, error) {
	out := db.RiskMatchRuleSet{SchemaVersion: riskMatchRulesSchemaVersion}
	for _, configuration := range configurations {
		operator, err := normalizedRiskRuleOperator(configuration.Operator)
		if err != nil {
			return out, err
		}
		ruleConfiguration := db.RiskMatchConfiguration{
			Operator: operator,
			Negate:   configuration.Negate,
		}
		for _, node := range configuration.Nodes {
			nodeOperator, err := normalizedRiskRuleOperator(node.Operator)
			if err != nil {
				return out, err
			}
			ruleNode := db.RiskMatchNode{Operator: nodeOperator, Negate: node.Negate}
			for _, criterion := range node.CPEMatch {
				criteria := strings.TrimSpace(criterion.Criteria)
				if !strings.HasPrefix(strings.ToLower(criteria), "cpe:") {
					continue
				}
				ruleNode.Criteria = append(ruleNode.Criteria, db.RiskMatchCriterion{
					MatchCriteriaID:  criterion.MatchCriteriaID,
					Vulnerable:       criterion.Vulnerable,
					CPE:              criteria,
					VersionStartIncl: normVersion(criterion.VersionStartIncl),
					VersionStartExcl: normVersion(criterion.VersionStartExcl),
					VersionEndIncl:   normVersion(criterion.VersionEndIncl),
					VersionEndExcl:   normVersion(criterion.VersionEndExcl),
				})
			}
			if len(ruleNode.Criteria) > 0 {
				ruleConfiguration.Nodes = append(ruleConfiguration.Nodes, ruleNode)
			}
		}
		if len(ruleConfiguration.Nodes) > 0 {
			out.Configurations = append(out.Configurations, ruleConfiguration)
		}
	}
	return out, nil
}

func normalizedRiskRuleOperator(value string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(value)) {
	case "", "OR":
		return "OR", nil
	case "AND":
		return "AND", nil
	default:
		return "", fmt.Errorf("unsupported NVD configuration operator %q", value)
	}
}

// ---- three-valued rule evaluation ----
//
// A criterion is true (product present and version satisfies the rule), false
// (product absent, or every known version is outside the rule) or unknown
// (product present but the version is missing or conflicting). AND/OR follow
// Kleene logic; NOT of unknown stays unknown and is never lead-eligible.

type riskTriState int8

const (
	riskTriFalse riskTriState = iota
	riskTriTrue
	riskTriUnknown
)

const (
	riskUnknownNone            = ""
	riskUnknownVersionMissing  = "version_missing"
	riskUnknownVersionConflict = "version_conflict"
	riskUnknownEnv             = "env_unknown"
	riskUnknownOther           = "other"
)

type riskUnknownComponent struct {
	RuleVendor  string
	RuleProduct string
	Criterion   db.RiskMatchCriterion
	Component   riskIntelComponent
	Cause       string
}

type riskRuleHit struct {
	Criterion db.RiskMatchCriterion
	Reason    string
	Component riskIntelComponent
}

type riskTriResult struct {
	state      riskTriState
	vulnerable bool
	cause      string
	reasons    map[string]bool
	hits       []riskRuleHit
	unknowns   []riskUnknownComponent
}

func riskCriterionHasVersionCondition(criterion db.RiskMatchCriterion) bool {
	return cpeVersion(criterion.CPE) != "" ||
		criterion.VersionStartIncl != "" || criterion.VersionStartExcl != "" ||
		criterion.VersionEndIncl != "" || criterion.VersionEndExcl != ""
}

// riskComponentsForCriterion returns the asset components that represent the
// criterion's product. Structured service evidence wins over scanner tags when
// both describe the same product.
func riskComponentsForCriterion(vendor, product string, components []riskIntelComponent) (matched []riskIntelComponent, explicitCPE bool) {
	phrases := map[string]bool{product: true}
	for _, key := range riskProductPhrases(vendor, product) {
		phrases[key] = true
	}
	var structured, loose []riskIntelComponent
	for _, comp := range components {
		viaCPE := comp.CPEProduct != "" && comp.CPEProduct == product && (vendor == "" || comp.Vendor == vendor)
		viaPhrase := comp.CPEProduct == "" && phrases[comp.ProductKey]
		if !viaCPE && !viaPhrase {
			continue
		}
		if comp.EvidenceKind == riskEvidenceStructured {
			structured = append(structured, comp)
		} else if viaPhrase {
			loose = append(loose, comp)
		}
	}
	if len(structured) > 0 {
		for _, comp := range structured {
			if comp.CPEProduct == product {
				explicitCPE = true
				break
			}
		}
		return structured, explicitCPE
	}
	return loose, false
}

func evaluateRuleCriterionTri(criterion db.RiskMatchCriterion, components []riskIntelComponent) riskTriResult {
	vendor, product := cpeVendorProduct(criterion.CPE)
	if product == "" {
		return riskTriResult{state: riskTriFalse}
	}
	matched, explicitCPE := riskComponentsForCriterion(vendor, product, components)
	if len(matched) == 0 {
		return riskTriResult{state: riskTriFalse}
	}
	reason := riskMatchReason(criterion, explicitCPE)
	if !riskCriterionHasVersionCondition(criterion) {
		hits := make([]riskRuleHit, 0, len(matched))
		for _, comp := range matched {
			hits = append(hits, riskRuleHit{Criterion: criterion, Reason: reason, Component: comp})
		}
		return riskTriResult{
			state: riskTriTrue, vulnerable: criterion.Vulnerable,
			reasons: map[string]bool{reason: true}, hits: hits,
		}
	}
	var satisfied []riskRuleHit
	var unknowns []riskUnknownComponent
	hasConflict, hasMissing := false, false
	for _, comp := range matched {
		switch comp.VersionState {
		case riskVersionKnown:
			if riskCriterionVersionMatches(comp.Versions[0], criterion) {
				satisfied = append(satisfied, riskRuleHit{Criterion: criterion, Reason: reason, Component: comp})
			}
		case riskVersionConflict:
			// Conflicting versions are never resolved by picking one that
			// happens to satisfy the rule; the product needs verification.
			hasConflict = true
		default:
			hasMissing = true
		}
	}
	if len(satisfied) > 0 {
		return riskTriResult{
			state: riskTriTrue, vulnerable: criterion.Vulnerable,
			reasons: map[string]bool{reason: true}, hits: satisfied,
		}
	}
	cause := ""
	switch {
	case hasConflict:
		cause = riskUnknownVersionConflict
	case hasMissing:
		cause = riskUnknownVersionMissing
	}
	if cause != "" {
		if !criterion.Vulnerable {
			// Environment/platform conditions that cannot be evaluated are
			// coverage gaps, not evidence that the vulnerable product exists
			// with an unknown version.
			cause = riskUnknownEnv
		}
		for _, comp := range matched {
			if comp.VersionState == riskVersionKnown {
				continue
			}
			unknowns = append(unknowns, riskUnknownComponent{
				RuleVendor: vendor, RuleProduct: product, Criterion: criterion, Component: comp, Cause: cause,
			})
		}
		return riskTriResult{state: riskTriUnknown, cause: cause, unknowns: unknowns}
	}
	return riskTriResult{state: riskTriFalse}
}

func combineUnknownCause(results []riskTriResult) string {
	cause := ""
	seen := false
	for _, result := range results {
		if result.state != riskTriUnknown {
			continue
		}
		seen = true
		switch result.cause {
		case riskUnknownVersionMissing:
			if cause == "" {
				cause = riskUnknownVersionMissing
			}
		case riskUnknownVersionConflict:
			if cause == "" {
				cause = riskUnknownVersionConflict
			}
		default:
			// Environment, negated and otherwise unattributable unknowns can
			// never be promoted to a "version to verify" lead.
			return riskUnknownOther
		}
	}
	if !seen {
		return riskUnknownOther
	}
	return cause
}

func combineTriResults(operator string, negate bool, results []riskTriResult) riskTriResult {
	if len(results) == 0 {
		if negate {
			return riskTriResult{state: riskTriTrue}
		}
		return riskTriResult{state: riskTriFalse}
	}
	and := strings.EqualFold(operator, "AND")
	combined := riskTriResult{state: riskTriTrue}
	if !and {
		combined.state = riskTriFalse
	}
	for _, result := range results {
		if and {
			if result.state == riskTriFalse {
				combined.state = riskTriFalse
				break
			}
			if result.state == riskTriUnknown {
				combined.state = riskTriUnknown
			}
			continue
		}
		if result.state == riskTriTrue {
			combined.state = riskTriTrue
			break
		}
		if result.state == riskTriUnknown {
			combined.state = riskTriUnknown
		}
	}
	switch combined.state {
	case riskTriTrue:
		combined.reasons = map[string]bool{}
		for _, result := range results {
			if result.state != riskTriTrue {
				continue
			}
			if result.vulnerable {
				combined.vulnerable = true
			}
			for reason := range result.reasons {
				combined.reasons[reason] = true
			}
			combined.hits = append(combined.hits, result.hits...)
		}
	case riskTriUnknown:
		combined.cause = combineUnknownCause(results)
		for _, result := range results {
			if result.state == riskTriUnknown {
				combined.unknowns = append(combined.unknowns, result.unknowns...)
			}
		}
	}
	if negate {
		switch combined.state {
		case riskTriTrue:
			combined = riskTriResult{state: riskTriFalse}
		case riskTriFalse:
			combined = riskTriResult{state: riskTriTrue}
		case riskTriUnknown:
			combined = riskTriResult{state: riskTriUnknown, cause: riskUnknownOther}
		}
	}
	return combined
}

func (idx *riskMatchIndex) evaluateRulesTri(rules db.RiskMatchRuleSet, components []riskIntelComponent) riskTriResult {
	configurations := make([]riskTriResult, 0, len(rules.Configurations))
	for _, configuration := range rules.Configurations {
		nodes := make([]riskTriResult, 0, len(configuration.Nodes))
		for _, node := range configuration.Nodes {
			criteria := make([]riskTriResult, 0, len(node.Criteria))
			for _, criterion := range node.Criteria {
				criteria = append(criteria, evaluateRuleCriterionTri(criterion, components))
			}
			nodes = append(nodes, combineTriResults(node.Operator, node.Negate, criteria))
		}
		configurations = append(configurations, combineTriResults(configuration.Operator, configuration.Negate, nodes))
	}
	return combineTriResults("OR", false, configurations)
}

type riskEvidenceComponent struct {
	Product          string   `json:"product,omitempty"`
	ProductKey       string   `json:"product_key,omitempty"`
	Version          string   `json:"version,omitempty"`
	Versions         []string `json:"versions,omitempty"`
	VersionState     string   `json:"version_state,omitempty"`
	EvidenceKind     string   `json:"evidence_kind,omitempty"`
	EvidenceField    string   `json:"evidence_field,omitempty"`
	RuleCPE          string   `json:"rule_cpe,omitempty"`
	RuleReason       string   `json:"rule_reason,omitempty"`
	VersionStartIncl string   `json:"version_start_incl,omitempty"`
	VersionStartExcl string   `json:"version_start_excl,omitempty"`
	VersionEndIncl   string   `json:"version_end_incl,omitempty"`
	VersionEndExcl   string   `json:"version_end_excl,omitempty"`
}

type riskEvidencePayload struct {
	Components []riskEvidenceComponent `json:"components"`
}

func riskEvidenceFromHit(hit riskRuleHit) riskEvidenceComponent {
	comp := hit.Component
	out := riskEvidenceComponent{
		Product: comp.DisplayName, ProductKey: comp.ProductKey,
		Versions: comp.Versions, VersionState: comp.VersionState,
		EvidenceKind: comp.EvidenceKind, EvidenceField: comp.EvidenceField,
		RuleCPE: hit.Criterion.CPE, RuleReason: hit.Reason,
		VersionStartIncl: hit.Criterion.VersionStartIncl, VersionStartExcl: hit.Criterion.VersionStartExcl,
		VersionEndIncl: hit.Criterion.VersionEndIncl, VersionEndExcl: hit.Criterion.VersionEndExcl,
	}
	if comp.VersionState == riskVersionKnown && len(comp.Versions) == 1 {
		out.Version = comp.Versions[0]
	}
	return out
}

func riskEvidenceJSON(items []riskEvidenceComponent) string {
	if len(items) == 0 {
		return ""
	}
	raw, err := json.Marshal(riskEvidencePayload{Components: items})
	if err != nil {
		return ""
	}
	return string(raw)
}

func dedupeRiskEvidence(items []riskEvidenceComponent) []riskEvidenceComponent {
	seen := map[string]bool{}
	out := make([]riskEvidenceComponent, 0, len(items))
	for _, item := range items {
		key := item.ProductKey + "|" + strings.Join(item.Versions, ",") + "|" + item.EvidenceKind + "|" + item.EvidenceField + "|" + item.RuleCPE + "|" + item.RuleReason
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

func (idx *riskMatchIndex) matchRules(rules db.RiskMatchRuleSet) []db.RiskIntelMatch {
	matches, _ := idx.matchRulesWithLeads(rules)
	return matches
}

// matchRulesWithLeads evaluates one CVE's NVD ruleset against the component
// index. Confirmed matches carry the component evidence that satisfied a
// vulnerable rule. Assets whose only blocker is a missing or conflicting
// version of a present product become leads instead of matches.
func (idx *riskMatchIndex) matchRulesWithLeads(rules db.RiskMatchRuleSet) ([]db.RiskIntelMatch, []db.RiskIntelLead) {
	candidates := map[int64]riskAssetRef{}
	for _, configuration := range rules.Configurations {
		for _, node := range configuration.Nodes {
			for _, criterion := range node.Criteria {
				vendor, product := cpeVendorProduct(criterion.CPE)
				if product == "" {
					continue
				}
				keys := append([]string{product}, riskProductPhrases(vendor, product)...)
				for _, key := range keys {
					for _, ref := range idx.refsByComponentKey[key] {
						candidates[ref.refID] = ref
					}
				}
			}
		}
	}
	matches := make([]db.RiskIntelMatch, 0)
	leads := make([]db.RiskIntelLead, 0)
	for _, ref := range candidates {
		components := idx.componentsByRef[ref.refID]
		if len(components) == 0 {
			continue
		}
		result := idx.evaluateRulesTri(rules, components)
		switch {
		case result.state == riskTriTrue && result.vulnerable && len(result.reasons) > 0:
			reasons := make([]string, 0, len(result.reasons))
			for reason := range result.reasons {
				reasons = append(reasons, reason)
			}
			sort.Strings(reasons)
			evidence := make([]riskEvidenceComponent, 0, len(result.hits))
			for _, hit := range result.hits {
				evidence = append(evidence, riskEvidenceFromHit(hit))
			}
			matches = append(matches, db.RiskIntelMatch{
				AssetRefID: ref.refID, AssetID: ref.id, CompanyID: ref.companyID,
				Reasons: reasons, Evidence: riskEvidenceJSON(dedupeRiskEvidence(evidence)),
			})
		case result.state == riskTriUnknown &&
			(result.cause == riskUnknownVersionMissing || result.cause == riskUnknownVersionConflict):
			leads = append(leads, riskLeadsFromUnknowns(ref, result)...)
		}
	}
	sortRiskMatches(matches)
	sort.Slice(leads, func(i, j int) bool {
		if leads[i].ProductKey != leads[j].ProductKey {
			return leads[i].ProductKey < leads[j].ProductKey
		}
		return leads[i].AssetRefID < leads[j].AssetRefID
	})
	return matches, leads
}

func riskLeadsFromUnknowns(ref riskAssetRef, result riskTriResult) []db.RiskIntelLead {
	byProduct := map[string]*db.RiskIntelLead{}
	evidenceByProduct := map[string][]riskEvidenceComponent{}
	for _, unknown := range result.unknowns {
		productKey := unknown.RuleProduct
		if productKey == "" {
			continue
		}
		lead := byProduct[productKey]
		if lead == nil {
			lead = &db.RiskIntelLead{
				AssetRefID: ref.refID, AssetID: ref.id, CompanyID: ref.companyID,
				ProductKey: productKey, Vendor: unknown.RuleVendor,
				ProductName:  unknown.Component.DisplayName,
				VersionState: riskVersionUnknown, Reason: unknown.Cause,
			}
			if lead.ProductName == "" {
				lead.ProductName = productKey
			}
			byProduct[productKey] = lead
		}
		if unknown.Cause == riskUnknownVersionConflict || unknown.Component.VersionState == riskVersionConflict {
			lead.VersionState = riskVersionConflict
			lead.Reason = riskUnknownVersionConflict
		}
		evidenceByProduct[productKey] = append(evidenceByProduct[productKey], riskEvidenceFromHit(riskRuleHit{
			Criterion: unknown.Criterion, Reason: unknown.Cause, Component: unknown.Component,
		}))
	}
	out := make([]db.RiskIntelLead, 0, len(byProduct))
	for productKey, lead := range byProduct {
		lead.Evidence = riskEvidenceJSON(dedupeRiskEvidence(evidenceByProduct[productKey]))
		out = append(out, *lead)
	}
	return out
}

func riskCriterionVersionMatches(assetVersion string, criterion db.RiskMatchCriterion) bool {
	assetVersion = normVersion(assetVersion)
	exact := cpeVersion(criterion.CPE)
	hasRange := criterion.VersionStartIncl != "" || criterion.VersionStartExcl != "" ||
		criterion.VersionEndIncl != "" || criterion.VersionEndExcl != ""
	if exact == "" && !hasRange {
		return true
	}
	if assetVersion == "" {
		return false
	}
	if exact != "" && compareRiskVersions(assetVersion, exact) != 0 {
		return false
	}
	if criterion.VersionStartIncl != "" && compareRiskVersions(assetVersion, criterion.VersionStartIncl) < 0 {
		return false
	}
	if criterion.VersionStartExcl != "" && compareRiskVersions(assetVersion, criterion.VersionStartExcl) <= 0 {
		return false
	}
	if criterion.VersionEndIncl != "" && compareRiskVersions(assetVersion, criterion.VersionEndIncl) > 0 {
		return false
	}
	if criterion.VersionEndExcl != "" && compareRiskVersions(assetVersion, criterion.VersionEndExcl) >= 0 {
		return false
	}
	return true
}

func riskMatchReason(criterion db.RiskMatchCriterion, explicitCPE bool) string {
	prefix := "product_"
	if explicitCPE {
		prefix = "cpe_"
	}
	hasRange := criterion.VersionStartIncl != "" || criterion.VersionStartExcl != "" ||
		criterion.VersionEndIncl != "" || criterion.VersionEndExcl != ""
	switch {
	case hasRange:
		return prefix + "version_range"
	case cpeVersion(criterion.CPE) != "":
		return prefix + "exact_version"
	default:
		return prefix + "all_versions"
	}
}

func sortRiskMatches(matches []db.RiskIntelMatch) {
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].AssetID == matches[j].AssetID {
			return matches[i].AssetRefID < matches[j].AssetRefID
		}
		return matches[i].AssetID < matches[j].AssetID
	})
}

type riskVersionPart struct {
	numeric bool
	value   string
}

func riskVersionParts(value string) []riskVersionPart {
	value = normVersion(value)
	var parts []riskVersionPart
	var current strings.Builder
	currentNumeric := false
	flush := func() {
		if current.Len() == 0 {
			return
		}
		part := current.String()
		if currentNumeric {
			part = strings.TrimLeft(part, "0")
			if part == "" {
				part = "0"
			}
		}
		parts = append(parts, riskVersionPart{numeric: currentNumeric, value: part})
		current.Reset()
	}
	for _, r := range strings.ToLower(value) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		numeric := unicode.IsDigit(r)
		if current.Len() > 0 && numeric != currentNumeric {
			flush()
		}
		currentNumeric = numeric
		current.WriteRune(r)
	}
	flush()
	return parts
}

func compareRiskVersions(left, right string) int {
	leftParts := riskVersionParts(left)
	rightParts := riskVersionParts(right)
	length := len(leftParts)
	if len(rightParts) > length {
		length = len(rightParts)
	}
	for index := 0; index < length; index++ {
		leftMissing := index >= len(leftParts)
		rightMissing := index >= len(rightParts)
		if leftMissing || rightMissing {
			var present riskVersionPart
			if !leftMissing {
				present = leftParts[index]
			} else {
				present = rightParts[index]
			}
			if present.numeric {
				if present.value == "0" {
					continue
				}
				if leftMissing {
					return -1
				}
				return 1
			}
			// A release tag sorts after a pre-release suffix.
			if leftMissing {
				return 1
			}
			return -1
		}
		leftPart, rightPart := leftParts[index], rightParts[index]
		if leftPart.numeric && rightPart.numeric {
			if len(leftPart.value) < len(rightPart.value) {
				return -1
			}
			if len(leftPart.value) > len(rightPart.value) {
				return 1
			}
			if leftPart.value < rightPart.value {
				return -1
			}
			if leftPart.value > rightPart.value {
				return 1
			}
			continue
		}
		if leftPart.numeric != rightPart.numeric {
			if leftPart.numeric {
				return 1
			}
			return -1
		}
		if leftPart.value < rightPart.value {
			return -1
		}
		if leftPart.value > rightPart.value {
			return 1
		}
	}
	return 0
}
