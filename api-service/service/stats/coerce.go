package stats

import (
	"math"
	"strings"
	"time"

	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/util"
)

const (
	defaultWeightWifi    = 0.3
	defaultWeightOutlets = 0.2
	defaultWeightSeats   = 0.2
	defaultWeightTemp    = 0.15
	defaultWeightCoffee  = 0.15
	defaultRecencyDecay  = 0.6
)

// DimWeights holds the composite score weights for the 5 non-overall work dimensions.
type DimWeights struct {
	Wifi    float64
	Outlets float64
	Seats   float64
	Temp    float64
	Coffee  float64
}

// Weight returns the configured weight for a composite dimension.
func (w DimWeights) Weight(dim dto.WorkDim) float64 {
	switch dim {
	case dto.WorkDimWifi:
		return w.Wifi
	case dto.WorkDimOutlets:
		return w.Outlets
	case dto.WorkDimSeats:
		return w.Seats
	case dto.WorkDimTemp:
		return w.Temp
	case dto.WorkDimCoffee:
		return w.Coffee
	default:
		return 0
	}
}

// DimWeightsFromConfig returns the active composite weights from ProductConfig (or defaults).
func DimWeightsFromConfig() DimWeights {
	if config.ProductConfig == nil {
		return DefaultDimWeights()
	}
	dw := config.ProductConfig.Stats.DimWeights
	return DimWeights{
		Wifi:    dw.Wifi,
		Outlets: dw.Outlets,
		Seats:   dw.Seats,
		Temp:    dw.Temp,
		Coffee:  dw.Coffee,
	}
}

// DefaultDimWeights returns CoffeeMode's default composite dimension weights.
func DefaultDimWeights() DimWeights {
	return DimWeights{
		Wifi:    defaultWeightWifi,
		Outlets: defaultWeightOutlets,
		Seats:   defaultWeightSeats,
		Temp:    defaultWeightTemp,
		Coffee:  defaultWeightCoffee,
	}
}

// RecencyDecayFromConfig returns the active geometric recency decay factor (default 0.6).
func RecencyDecayFromConfig() float64 {
	if config.ProductConfig != nil && config.ProductConfig.Stats.RecencyDecay > 0 {
		return config.ProductConfig.Stats.RecencyDecay
	}
	return defaultRecencyDecay
}

// CoerceWorkStats decodes an untrusted jsonb payload into a complete WorkStats,
// matching web/lib/stats/work-stats.ts coerceWorkStats 1:1.
func CoerceWorkStats(raw []byte, dimWeights DimWeights) dto.WorkStats {
	stats := EmptyWorkStats()
	if len(raw) == 0 {
		return stats
	}

	val, err := util.UnmarshalToInterface(raw)
	if err != nil {
		return stats
	}
	record, ok := val.(map[string]any)
	if !ok || record == nil {
		return stats
	}

	coerceCountsAndPolicies(&stats, record)
	coerceDims(&stats, record)
	coerceScores(&stats, record, dimWeights)

	if ts, ok := record["updated_at"].(string); ok && isValidTimestamp(ts) {
		stats.UpdatedAt = ts
	}
	return stats
}

func coerceCountsAndPolicies(stats *dto.WorkStats, record map[string]any) {
	if v, ok := finiteFloat(record["n_users"]); ok {
		stats.NUsers = int(v)
	}
	if v, ok := finiteFloat(record["n_checkins"]); ok {
		stats.NCheckins = int(v)
	}
	policies, ok := record["policies"].(map[string]any)
	if !ok || policies == nil {
		return
	}
	maxStay, ok := policies["max_stay"].(map[string]any)
	if !ok || maxStay == nil {
		return
	}
	for k, rawCount := range maxStay {
		if c, ok := finiteFloat(rawCount); ok {
			stats.Policies.MaxStay[k] = int(c)
		}
	}
}

func coerceDims(stats *dto.WorkStats, record map[string]any) {
	dimsMap, ok := record["dims"].(map[string]any)
	if !ok || dimsMap == nil {
		return
	}
	for _, dim := range dto.WorkDims() {
		entry, ok := dimsMap[string(dim)].(map[string]any)
		if !ok || entry == nil {
			continue
		}
		sum, okSum := finiteFloat(entry["sum"])
		n, okN := finiteFloat(entry["n"])
		if okSum && okN {
			stats.Dims.Set(dim, dto.DimStat{Sum: sum, N: int(n)})
		}
	}
}

func coerceScores(stats *dto.WorkStats, record map[string]any, dimWeights DimWeights) {
	rawExp, hasExp := record["experience_score"]
	if hasExp {
		if rawExp == nil {
			stats.ExperienceScore = nil
		} else if v, ok := finiteFloat(rawExp); ok {
			stats.ExperienceScore = floatPtr(v)
		} else {
			stats.ExperienceScore = ComputeExperienceScore(*stats)
		}
	} else if stats.Dims.Overall.N > 0 {
		stats.ExperienceScore = ComputeExperienceScore(*stats)
	}

	rawComp, hasComp := record["composite_score"]
	if hasComp {
		if rawComp == nil {
			stats.CompositeScore = nil
		} else if v, ok := finiteFloat(rawComp); ok {
			stats.CompositeScore = floatPtr(v)
		} else {
			stats.CompositeScore = ComputeCompositeScore(*stats, dimWeights)
		}
	} else if hasAnyCompositeDim(*stats) {
		stats.CompositeScore = ComputeCompositeScore(*stats, dimWeights)
	}
}

func hasAnyCompositeDim(stats dto.WorkStats) bool {
	for _, dim := range dto.CompositeDims() {
		if stats.Dims.Get(dim).N > 0 {
			return true
		}
	}
	return false
}

func finiteFloat(v any) (float64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

func isValidTimestamp(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return true
	}
	_, err := time.Parse(time.RFC3339, s)
	return err == nil
}
