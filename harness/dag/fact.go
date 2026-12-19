package dag

import (
	"fmt"
	"strings"
)

// NormalizeFactCategory maps an invalid or empty category to other.
func NormalizeFactCategory(category string) string {
	switch strings.ToLower(strings.TrimSpace(category)) {
	case FactObservation, FactConstraint, FactHypothesis, FactExclusion, FactArtifact:
		return strings.ToLower(strings.TrimSpace(category))
	default:
		return FactOther
	}
}

// NormalizeExclusionScope only applies to exclusions and defaults to variant.
func NormalizeExclusionScope(category, scope string) string {
	if NormalizeFactCategory(category) != FactExclusion {
		return ""
	}
	if strings.ToLower(strings.TrimSpace(scope)) == ExclusionPath {
		return ExclusionPath
	}
	return ExclusionVariant
}

// FactKey builds the stable dedup key for a fact. An explicit key wins;
// otherwise the key is category:target, extended for exclusions.
func FactKey(data FactData) string {
	if k := strings.ToLower(strings.TrimSpace(data.Key)); k != "" {
		return k
	}
	cat := NormalizeFactCategory(data.Category)
	tgt := strings.ToLower(strings.TrimSpace(data.Target))
	if cat == FactOther && tgt == "" {
		return ""
	}
	if cat == FactExclusion {
		scope := NormalizeExclusionScope(cat, data.ExclusionScope)
		variant := strings.ToLower(strings.TrimSpace(data.Variant))
		return strings.Trim(fmt.Sprintf("exclusion:%s:%s:%s", scope, tgt, variant), ":")
	}
	if tgt == "" {
		return ""
	}
	return cat + ":" + tgt
}

func factExtra(data FactData) map[string]interface{} {
	cat := NormalizeFactCategory(data.Category)
	extra := map[string]interface{}{"category": cat}
	if k := FactKey(data); k != "" {
		extra["key"] = k
	}
	if t := strings.TrimSpace(data.Target); t != "" {
		extra["target"] = t
	}
	if cat == FactExclusion {
		extra["exclusion_scope"] = NormalizeExclusionScope(cat, data.ExclusionScope)
		if v := strings.TrimSpace(data.Variant); v != "" {
			extra["variant"] = v
		}
	}
	return extra
}
