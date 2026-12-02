package mining

const (
	secondsPerHour = 3600
	percent        = 100
)

// FuelRatio is liters per produced volume (L/BCM or L/ton), nil when volume <= 0.
func FuelRatio(liters, volume float64) *float64 {
	if volume > 0 {
		r := liters / volume
		return &r
	}
	return nil
}

// FuelRateLph is burned liters per engine hour, nil when engineSeconds <= 0.
func FuelRateLph(usedLiters, engineSeconds float64) *float64 {
	if engineSeconds > 0 {
		r := usedLiters / (engineSeconds / secondsPerHour)
		return &r
	}
	return nil
}

// RefuelDeviationPct is (refuel - consumed) / refuel x 100, nil when refuelLiters <= 0.
func RefuelDeviationPct(refuelLiters, consumedLiters float64) *float64 {
	if refuelLiters > 0 {
		r := ((refuelLiters - consumedLiters) / refuelLiters) * percent
		return &r
	}
	return nil
}
