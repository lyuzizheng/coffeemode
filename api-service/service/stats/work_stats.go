// Package stats implements CoffeeMode's recency-weighted work_stats aggregation math
// and transactional Postgres persistence, matching web/lib/stats/work-stats.ts and
// web/lib/stats/aggregate.ts 1:1.
package stats

import (
	"math"
	"slices"
	"sort"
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

// CheckInInput is the pure-math check-in input for work_stats aggregation.
type CheckInInput struct {
	ID         string
	CafeID     string
	UserID     string
	Scores     dto.CheckInScores
	MaxStay    *string
	LikesCount int
	VisitedAt  time.Time
	CreatedAt  time.Time
}

// UserContribution represents one user's recency-weighted contribution to a cafe.
type UserContribution struct {
	Dims    map[dto.WorkDim]*float64
	MaxStay *string
}

// EmptyWorkStats builds a zeroed WorkStats payload with a fresh UTC timestamp.
func EmptyWorkStats() dto.WorkStats {
	return dto.WorkStats{
		NUsers:    0,
		NCheckins: 0,
		Dims:      dto.WorkStatsDims{},
		Policies: dto.WorkStatsPolicies{
			MaxStay: map[string]int{},
		},
		ExperienceScore: nil,
		CompositeScore:  nil,
		UpdatedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}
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

// CompareRecency implements the canonical total ordering shared with SQL:
// visited_at desc, created_at desc, id desc (BRAWUKA-447).
func CompareRecency(a, b CheckInInput) int {
	if !a.VisitedAt.Equal(b.VisitedAt) {
		if b.VisitedAt.Before(a.VisitedAt) {
			return -1
		}
		return 1
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		if b.CreatedAt.Before(a.CreatedAt) {
			return -1
		}
		return 1
	}
	if b.ID < a.ID {
		return -1
	}
	if b.ID > a.ID {
		return 1
	}
	return 0
}

// ComputeUserContribution computes one user's recency-weighted contribution to a cafe.
func ComputeUserContribution(checkins []CheckInInput, socialWeight, recencyDecay float64) UserContribution {
	dims := emptyDimMap()
	if len(checkins) == 0 {
		return UserContribution{Dims: dims}
	}

	sorted := slices.Clone(checkins)
	slices.SortFunc(sorted, CompareRecency)

	maxLikes := 0
	for _, c := range sorted {
		if c.LikesCount > maxLikes {
			maxLikes = c.LikesCount
		}
	}
	useSocial := socialWeight > 0 && maxLikes > 0

	weights := make([]float64, len(sorted))
	for rank, c := range sorted {
		base := math.Pow(recencyDecay, float64(rank))
		if useSocial {
			normalized := float64(max(0, c.LikesCount)) / float64(maxLikes)
			weights[rank] = base * (1 + socialWeight*normalized)
		} else {
			weights[rank] = base
		}
	}

	for _, dim := range dto.WorkDims() {
		var weightedSum, weightTotal float64
		for i, c := range sorted {
			score := c.Scores.Get(dim)
			if score != nil {
				weightedSum += *score * weights[i]
				weightTotal += weights[i]
			}
		}
		if weightTotal > 0 {
			avg := weightedSum / weightTotal
			dims[dim] = &avg
		}
	}

	var maxStay *string
	if sorted[0].MaxStay != nil && *sorted[0].MaxStay != "" {
		v := *sorted[0].MaxStay
		maxStay = &v
	}
	return UserContribution{
		Dims:    dims,
		MaxStay: maxStay,
	}
}

// ComputeCompositeScore computes the weighted composite score across the 5 non-overall dims.
func ComputeCompositeScore(stats dto.WorkStats, dimWeights DimWeights) *float64 {
	var weighted, weightSum float64
	for _, dim := range dto.CompositeDims() {
		entry := stats.Dims.Get(dim)
		if entry.N > 0 {
			w := dimWeights.Weight(dim)
			weighted += (entry.Sum / float64(entry.N)) * w
			weightSum += w
		}
	}
	if weightSum <= 0 {
		return nil
	}
	return floatPtr(weighted / weightSum)
}

// ComputeExperienceScore returns the mean of the overall dimension, or nil if no scores.
func ComputeExperienceScore(stats dto.WorkStats) *float64 {
	if stats.Dims.Overall.N <= 0 {
		return nil
	}
	return floatPtr(stats.Dims.Overall.Sum / float64(stats.Dims.Overall.N))
}

// GetDimensionAverage returns the unrounded arithmetic mean of dim, or nil when absent.
func GetDimensionAverage(stats dto.WorkStats, dim dto.WorkDim) *float64 {
	if dim == dto.WorkDimOverall && stats.ExperienceScore != nil {
		return floatPtr(*stats.ExperienceScore)
	}
	entry := stats.Dims.Get(dim)
	if entry.N <= 0 {
		return nil
	}
	return floatPtr(entry.Sum / float64(entry.N))
}

// DimMean returns the rounded arithmetic mean of dim for display, or nil when absent.
func DimMean(stats dto.WorkStats, dim dto.WorkDim) *int {
	avg := GetDimensionAverage(stats, dim)
	if avg == nil {
		return nil
	}
	v := int(math.Round(*avg))
	return &v
}

// GetConsensusOption returns the option with the highest frequency count (deterministic
// lexicographical tie-break), or nil when empty.
func GetConsensusOption(counts map[string]int) *string {
	if len(counts) == 0 {
		return nil
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var best string
	bestCount := 0
	for _, k := range keys {
		if counts[k] > bestCount {
			best = k
			bestCount = counts[k]
		}
	}
	if bestCount == 0 {
		return nil
	}
	return &best
}

// PolicyMaxStayConsensus returns the consensus max_stay policy answer, or nil when absent.
func PolicyMaxStayConsensus(stats dto.WorkStats) *string {
	return GetConsensusOption(stats.Policies.MaxStay)
}

// IsUserPresent reports whether contribution carries at least one dimension score or max_stay.
func IsUserPresent(c *UserContribution) bool {
	if c == nil {
		return false
	}
	if c.MaxStay != nil && *c.MaxStay != "" {
		return true
	}
	for _, dim := range dto.WorkDims() {
		if c.Dims[dim] != nil {
			return true
		}
	}
	return false
}

// ApplyUserContributionDiff applies one user's before/after contribution delta in O(1).
func ApplyUserContributionDiff(
	stats dto.WorkStats,
	oldContrib *UserContribution,
	newContrib *UserContribution,
	nCheckins int,
	dimWeights DimWeights,
) dto.WorkStats {
	next := cloneWorkStats(stats)

	for _, dim := range dto.WorkDims() {
		entry := next.Dims.Get(dim)
		if oldContrib != nil && oldContrib.Dims[dim] != nil {
			nextN := entry.N - 1
			if nextN <= 0 {
				entry.N = 0
				entry.Sum = 0
			} else {
				entry.N = nextN
				entry.Sum = math.Max(0, entry.Sum-*oldContrib.Dims[dim])
			}
		}
		if newContrib != nil && newContrib.Dims[dim] != nil {
			entry.Sum += *newContrib.Dims[dim]
			entry.N++
		}
		next.Dims.Set(dim, entry)
	}

	userDelta := 0
	if IsUserPresent(newContrib) {
		userDelta++
	}
	if IsUserPresent(oldContrib) {
		userDelta--
	}
	next.NUsers = max(0, next.NUsers+userDelta)
	next.NCheckins = nCheckins

	var oldStay, newStay *string
	if oldContrib != nil {
		oldStay = oldContrib.MaxStay
	}
	if newContrib != nil {
		newStay = newContrib.MaxStay
	}
	updatePolicyCount(next.Policies.MaxStay, oldStay, newStay)

	next.ExperienceScore = ComputeExperienceScore(next)
	next.CompositeScore = ComputeCompositeScore(next, dimWeights)
	next.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	return next
}

// ComputeCafeStats computes a complete WorkStats from all live check-ins of a cafe.
func ComputeCafeStats(
	checkins []CheckInInput,
	socialWeight, recencyDecay float64,
	dimWeights DimWeights,
) dto.WorkStats {
	byUser := make(map[string][]CheckInInput)
	for _, c := range checkins {
		byUser[c.UserID] = append(byUser[c.UserID], c)
	}

	userIDs := make([]string, 0, len(byUser))
	for uid := range byUser {
		userIDs = append(userIDs, uid)
	}
	sort.Strings(userIDs)

	stats := EmptyWorkStats()
	for _, uid := range userIDs {
		contrib := ComputeUserContribution(byUser[uid], socialWeight, recencyDecay)
		stats = ApplyUserContributionDiff(stats, nil, &contrib, len(checkins), dimWeights)
	}
	stats.NCheckins = len(checkins)
	stats.NUsers = len(byUser)
	return stats
}

func updatePolicyCount(counts map[string]int, oldVal, newVal *string) {
	if oldVal != nil && *oldVal != "" {
		next := counts[*oldVal] - 1
		if next <= 0 {
			delete(counts, *oldVal)
		} else {
			counts[*oldVal] = next
		}
	}
	if newVal != nil && *newVal != "" {
		counts[*newVal]++
	}
}

func cloneWorkStats(stats dto.WorkStats) dto.WorkStats {
	maxStayCopy := make(map[string]int, len(stats.Policies.MaxStay))
	for k, v := range stats.Policies.MaxStay {
		maxStayCopy[k] = v
	}
	return dto.WorkStats{
		NUsers:          stats.NUsers,
		NCheckins:       stats.NCheckins,
		Dims:            stats.Dims,
		Policies:        dto.WorkStatsPolicies{MaxStay: maxStayCopy},
		ExperienceScore: copyFloatPtr(stats.ExperienceScore),
		CompositeScore:  copyFloatPtr(stats.CompositeScore),
		UpdatedAt:       stats.UpdatedAt,
	}
}

func emptyDimMap() map[dto.WorkDim]*float64 {
	m := make(map[dto.WorkDim]*float64, 6)
	for _, dim := range dto.WorkDims() {
		m[dim] = nil
	}
	return m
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

func floatPtr(v float64) *float64 {
	return &v
}

func copyFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
