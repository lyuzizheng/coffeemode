package dto

// WorkDim identifies one of CoffeeMode's 6 work-friendliness rating dimensions.
type WorkDim string

const (
	WorkDimWifi    WorkDim = "wifi"
	WorkDimOutlets WorkDim = "outlets"
	WorkDimSeats   WorkDim = "seats"
	WorkDimTemp    WorkDim = "temp"
	WorkDimCoffee  WorkDim = "coffee"
	WorkDimOverall WorkDim = "overall"
)

// WorkDims returns all 6 work dimensions in canonical order.
func WorkDims() [6]WorkDim {
	return [6]WorkDim{
		WorkDimWifi,
		WorkDimOutlets,
		WorkDimSeats,
		WorkDimTemp,
		WorkDimCoffee,
		WorkDimOverall,
	}
}

// CompositeDims returns the 5 non-overall dimensions contributing to composite_score.
func CompositeDims() [5]WorkDim {
	return [5]WorkDim{
		WorkDimWifi,
		WorkDimOutlets,
		WorkDimSeats,
		WorkDimTemp,
		WorkDimCoffee,
	}
}

// DimStat stores the running sum and contributor count for a single work dimension.
type DimStat struct {
	Sum float64 `json:"sum"`
	N   int     `json:"n"`
}

// WorkStatsDims holds per-dimension aggregates across all 6 work dimensions.
type WorkStatsDims struct {
	Wifi    DimStat `json:"wifi"`
	Outlets DimStat `json:"outlets"`
	Seats   DimStat `json:"seats"`
	Temp    DimStat `json:"temp"`
	Coffee  DimStat `json:"coffee"`
	Overall DimStat `json:"overall"`
}

// Get returns the DimStat for dim.
func (d WorkStatsDims) Get(dim WorkDim) DimStat {
	switch dim {
	case WorkDimWifi:
		return d.Wifi
	case WorkDimOutlets:
		return d.Outlets
	case WorkDimSeats:
		return d.Seats
	case WorkDimTemp:
		return d.Temp
	case WorkDimCoffee:
		return d.Coffee
	case WorkDimOverall:
		return d.Overall
	default:
		return DimStat{}
	}
}

// Set writes val to the field corresponding to dim.
func (d *WorkStatsDims) Set(dim WorkDim, val DimStat) {
	switch dim {
	case WorkDimWifi:
		d.Wifi = val
	case WorkDimOutlets:
		d.Outlets = val
	case WorkDimSeats:
		d.Seats = val
	case WorkDimTemp:
		d.Temp = val
	case WorkDimCoffee:
		d.Coffee = val
	case WorkDimOverall:
		d.Overall = val
	}
}

// WorkStatsPolicies holds frequency maps for categorical cafe policies.
type WorkStatsPolicies struct {
	MaxStay map[string]int `json:"max_stay"`
}

// WorkStats is the aggregated work-friendliness profile persisted in cafes.work_stats.
// Matches web/lib/stats/work-stats.ts WorkStats 1:1.
type WorkStats struct {
	NUsers          int               `json:"n_users"`
	NCheckins       int               `json:"n_checkins"`
	Dims            WorkStatsDims     `json:"dims"`
	Policies        WorkStatsPolicies `json:"policies"`
	ExperienceScore *float64          `json:"experience_score"`
	CompositeScore  *float64          `json:"composite_score"`
	UpdatedAt       string            `json:"updated_at"`
}

// CheckInScores holds optional 0-100 slider ratings for a single check-in.
type CheckInScores struct {
	Wifi    *float64 `json:"wifi,omitempty"`
	Outlets *float64 `json:"outlets,omitempty"`
	Seats   *float64 `json:"seats,omitempty"`
	Temp    *float64 `json:"temp,omitempty"`
	Coffee  *float64 `json:"coffee,omitempty"`
	Overall *float64 `json:"overall,omitempty"`
}

// Get returns the optional score pointer for dim.
func (s CheckInScores) Get(dim WorkDim) *float64 {
	switch dim {
	case WorkDimWifi:
		return s.Wifi
	case WorkDimOutlets:
		return s.Outlets
	case WorkDimSeats:
		return s.Seats
	case WorkDimTemp:
		return s.Temp
	case WorkDimCoffee:
		return s.Coffee
	case WorkDimOverall:
		return s.Overall
	default:
		return nil
	}
}

// Set assigns val to the field corresponding to dim.
func (s *CheckInScores) Set(dim WorkDim, val *float64) {
	switch dim {
	case WorkDimWifi:
		s.Wifi = val
	case WorkDimOutlets:
		s.Outlets = val
	case WorkDimSeats:
		s.Seats = val
	case WorkDimTemp:
		s.Temp = val
	case WorkDimCoffee:
		s.Coffee = val
	case WorkDimOverall:
		s.Overall = val
	}
}
