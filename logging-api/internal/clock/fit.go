// Package clock maps a run's mono clock onto server time from its clock.sync probes (LoggingProtocol.md,
// clock.sync). Every probe bounds the offset: the true server-minus-mono offset lies within rttUs/2 of the probe's
// offsetUs. The fit uses the fastest probe of every window, weighted by how tight that bound is, and fits offset
// and drift as a line. Where consecutive bounds don't overlap the clock jumped (mono stands still while the
// headset sleeps) and a new segment starts.
package clock

import (
	"math"
	"sort"
)

// Version identifies the fitting method; it changes whenever the method changes what a fit returns.
const Version = 1

const (
	// windowUs is the span from which only the fastest probe is used: at the 15 s cadence, the best of 8
	windowUs = 120_000_000
	// minDriftSpanUs is the shortest span of used probes from which a drift is fitted; below it, the offset only
	minDriftSpanUs = 60_000_000
	// jumpMarginUs is how far apart two probe bounds must be to count as a jump, beyond the allowed drift
	jumpMarginUs = 5_000
	// maxDriftPpm is the largest drift two consecutive probes are assumed to differ by
	maxDriftPpm = 100
	// minHalfRttUs keeps the weight of a near-instant probe finite
	minHalfRttUs = 500
)

// Probe holds the four stamps of one clock.sync record: client mono when sent (T0) and answered (T3), server
// UTC when received (T1) and answered (T2).
type Probe struct {
	T0 int64 `json:"t0"`
	T1 int64 `json:"t1"`
	T2 int64 `json:"t2"`
	T3 int64 `json:"t3"`
}

// RTT is the network round trip, without the server's processing time.
func (p Probe) RTT() int64 { return (p.T3 - p.T0) - (p.T2 - p.T1) }

// Offset is server UTC minus client mono, assuming the delay is the same both ways.
func (p Probe) Offset() float64 { return float64(p.T1+p.T2)/2 - float64(p.T0+p.T3)/2 }

// Mono is the client mono time the offset applies to: the probe's midpoint.
func (p Probe) Mono() int64 { return (p.T0 + p.T3) / 2 }

func (p Probe) valid() bool { return p.T3 >= p.T0 && p.T2 >= p.T1 && p.RTT() >= 0 }

// Segment maps mono times from StartMonoUs on (until the next segment starts):
// server UTC = mono + OffsetUs + DriftPpm·10⁻⁶·(mono − RefMonoUs).
type Segment struct {
	StartMonoUs      int64   `json:"startMonoUs"`
	FirstProbeMonoUs int64   `json:"firstProbeMonoUs"`
	LastProbeMonoUs  int64   `json:"lastProbeMonoUs"`
	RefMonoUs        int64   `json:"refMonoUs"`
	OffsetUs         int64   `json:"offsetUs"` // server UTC minus mono at RefMonoUs
	DriftPpm         float64 `json:"driftPpm"`
	Probes           int     `json:"probes"`        // valid probes in the segment
	Used             int     `json:"used"`          // the fastest of each window, which the line is fitted to
	MinRttUs         int64   `json:"minRttUs"`      // the best probe's bound is half of it
	MaxResidualUs    int64   `json:"maxResidualUs"` // of the used probes
	RmsResidualUs    int64   `json:"rmsResidualUs"`
}

// ServerUs maps a mono time with this segment.
func (s Segment) ServerUs(mono int64) int64 {
	return mono + s.OffsetUs + int64(math.Round(s.DriftPpm*1e-6*float64(mono-s.RefMonoUs)))
}

// Fit maps a run's mono time onto server UTC.
type Fit struct {
	Version  int       `json:"version"`
	Probes   int       `json:"probes"` // valid probes
	Segments []Segment `json:"segments"`
}

// ServerUs maps a mono time with the segment it falls in (the first one for times before it); false when the run
// has no probes.
func (f Fit) ServerUs(mono int64) (int64, bool) {
	if len(f.Segments) == 0 {
		return 0, false
	}
	i := sort.Search(len(f.Segments), func(i int) bool { return f.Segments[i].StartMonoUs > mono })
	return f.Segments[max(0, i-1)].ServerUs(mono), true
}

// Estimate fits a run's probes. Resumes are the mono times of app.resume records: a segment that starts after a
// jump starts at the last resume since the previous probe, else at its first probe.
func Estimate(probes []Probe, resumes []int64) Fit {
	valid := make([]Probe, 0, len(probes))
	for _, p := range probes {
		if p.valid() {
			valid = append(valid, p)
		}
	}
	sort.Slice(valid, func(a, b int) bool { return valid[a].T0 < valid[b].T0 })
	sortedResumes := append([]int64(nil), resumes...)
	sort.Slice(sortedResumes, func(a, b int) bool { return sortedResumes[a] < sortedResumes[b] })

	fit := Fit{Version: Version, Probes: len(valid), Segments: []Segment{}}
	from := 0
	for i := 1; i <= len(valid); i++ {
		if i < len(valid) && !jumped(valid[i-1], valid[i]) {
			continue
		}
		start := valid[from].T0
		if from > 0 {
			start = segmentStart(valid[from-1], valid[from], sortedResumes)
		}
		fit.Segments = append(fit.Segments, fitSegment(valid[from:i], start))
		from = i
	}
	return fit
}

// jumped is true when the offset bounds of two consecutive probes can't both hold.
func jumped(a, b Probe) bool {
	allowed := float64(jumpMarginUs) + maxDriftPpm*1e-6*float64(b.Mono()-a.Mono())
	aLow, aHigh := a.Offset()-float64(a.RTT())/2, a.Offset()+float64(a.RTT())/2
	bLow, bHigh := b.Offset()-float64(b.RTT())/2, b.Offset()+float64(b.RTT())/2
	return bLow-aHigh > allowed || aLow-bHigh > allowed
}

func segmentStart(last, first Probe, resumes []int64) int64 {
	start := first.T0
	for _, resume := range resumes {
		if resume > last.T3 && resume <= first.T0 {
			start = resume
		}
	}
	return start
}

func fitSegment(probes []Probe, start int64) Segment {
	s := Segment{
		StartMonoUs:      start,
		FirstProbeMonoUs: probes[0].Mono(),
		LastProbeMonoUs:  probes[len(probes)-1].Mono(),
		Probes:           len(probes),
		MinRttUs:         math.MaxInt64,
	}

	// The fastest probe of each window
	var used []Probe
	windowStart := int64(math.MinInt64)
	for _, p := range probes {
		s.MinRttUs = min(s.MinRttUs, p.RTT())
		if p.T0 >= windowStart+windowUs || len(used) == 0 {
			used = append(used, p)
			windowStart = p.T0
		} else if p.RTT() < used[len(used)-1].RTT() {
			used[len(used)-1] = p
		}
	}
	s.Used = len(used)

	// Weighted least squares of offset over mono, around the weighted mean mono
	var sumW, sumX, sumY float64
	weights := make([]float64, len(used))
	for i, p := range used {
		half := math.Max(float64(p.RTT())/2, minHalfRttUs)
		weights[i] = 1 / (half * half)
		sumW += weights[i]
		sumX += weights[i] * float64(p.Mono())
		sumY += weights[i] * p.Offset()
	}
	meanX, meanY := sumX/sumW, sumY/sumW
	s.RefMonoUs = int64(math.Round(meanX))
	slope := 0.0
	if used[len(used)-1].Mono()-used[0].Mono() >= minDriftSpanUs {
		var sxy, sxx float64
		for i, p := range used {
			dx := float64(p.Mono()) - meanX
			sxy += weights[i] * dx * (p.Offset() - meanY)
			sxx += weights[i] * dx * dx
		}
		slope = sxy / sxx
	}
	s.DriftPpm = slope * 1e6
	s.OffsetUs = int64(math.Round(meanY + slope*(float64(s.RefMonoUs)-meanX)))

	var sumSquares float64
	for _, p := range used {
		residual := math.Abs(p.Offset() - float64(s.ServerUs(p.Mono())-p.Mono()))
		s.MaxResidualUs = max(s.MaxResidualUs, int64(math.Round(residual)))
		sumSquares += residual * residual
	}
	s.RmsResidualUs = int64(math.Round(math.Sqrt(sumSquares / float64(len(used)))))
	return s
}
