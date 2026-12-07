package capacity

import "math"

// Calibration returns the factor that scales a calibrated service time to the
// live one for a queue: live service seconds divided by the calibrated service
// seconds the unit-cost table implies for the same queue. It is computed on
// read from the live reading and never stored (epic #3281 ruling, 2026-12-07).
//
// ok is false, and no factor is returned, when the live reading is below
// UtilizationFloor (its service time is noise and idle gaps), or when either
// service time is not a positive finite number.
func Calibration(live QueueReading, calibratedServiceSeconds float64) (factor float64, ok bool) {
	if !live.AboveFloor() {
		return 0, false
	}
	if !positive(live.ServiceSeconds) || !positive(calibratedServiceSeconds) {
		return 0, false
	}
	return live.ServiceSeconds / calibratedServiceSeconds, true
}

func positive(v float64) bool {
	return v > 0 && !math.IsInf(v, 0) && !math.IsNaN(v)
}

// factorFor returns the calibration factor for a queue, 1 when none applies.
func factorFor(calibration map[Queue]float64, q Queue) float64 {
	if f, ok := calibration[q]; ok && positive(f) {
		return f
	}
	return 1
}
