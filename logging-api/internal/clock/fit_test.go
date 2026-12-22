package clock

import (
	"math"
	"math/rand"
	"testing"
)

const (
	start    = int64(5_000_000_000)         // client mono µs of the first probe
	epoch    = int64(1_761_134_400_000_000) // server UTC µs at start
	interval = int64(15_000_000)            // probe cadence
)

// truth is the server time of a client mono time: a fixed offset and a drift in ppm.
type truth struct {
	offset int64
	ppm    float64
}

func (c truth) server(mono int64) int64 {
	return mono + c.offset + int64(math.Round(c.ppm*1e-6*float64(mono-start)))
}

// probe sent at client mono t0 with the given one-way delays (µs); the server takes 40 µs to answer.
func (c truth) probe(t0, up, down int64) Probe {
	t1 := c.server(t0 + up)
	t2 := t1 + 40
	t3 := t0 + up + 40 + down // the client clock runs at the client rate; the drift over one probe is negligible
	return Probe{T0: t0, T1: t1, T2: t2, T3: t3}
}

func assertMaps(t *testing.T, fit Fit, c truth, mono int64, toleranceUs int64) {
	t.Helper()
	got, ok := fit.ServerUs(mono)
	if !ok {
		t.Fatalf("ServerUs(%d) not ok", mono)
	}
	if diff := got - c.server(mono); diff > toleranceUs || diff < -toleranceUs {
		t.Errorf("ServerUs(%d) is %d µs off (tolerance %d)", mono, diff, toleranceUs)
	}
}

func TestFit_RecoversOffsetAndDrift(t *testing.T) {
	c := truth{offset: epoch - start, ppm: 30}
	var probes []Probe
	for t0 := start; t0 < start+3600_000_000; t0 += interval {
		probes = append(probes, c.probe(t0, 5_000, 5_000))
	}

	fit := Estimate(probes, nil)

	if fit.Version != Version || fit.Probes != len(probes) || len(fit.Segments) != 1 {
		t.Fatalf("fit = %+v", fit)
	}
	if s := fit.Segments[0]; math.Abs(s.DriftPpm-30) > 0.5 {
		t.Errorf("drift = %.2f ppm", s.DriftPpm)
	}
	for _, mono := range []int64{start, start + 1_800_000_000, start + 3_599_000_000} {
		assertMaps(t, fit, c, mono, 100)
	}
}

func TestFit_PrefersFastProbes(t *testing.T) {
	c := truth{offset: epoch - start, ppm: -12}
	var probes []Probe
	for i, t0 := 0, start; t0 < start+1800_000_000; i, t0 = i+1, t0+interval {
		if i%2 == 1 {
			// A congested uplink: 80 ms extra one way puts this probe's offset 40 ms off
			probes = append(probes, c.probe(t0, 85_000, 5_000))
		} else {
			probes = append(probes, c.probe(t0, 4_000, 4_000))
		}
	}

	fit := Estimate(probes, nil)

	if len(fit.Segments) != 1 {
		t.Fatalf("segments = %+v", fit.Segments)
	}
	if fit.Segments[0].MinRttUs != 8_000 {
		t.Errorf("min RTT = %d", fit.Segments[0].MinRttUs)
	}
	for _, mono := range []int64{start, start + 900_000_000, start + 1_790_000_000} {
		assertMaps(t, fit, c, mono, 1_000)
	}
}

func TestFit_NetworkNoiseDoesNotSplit(t *testing.T) {
	c := truth{offset: epoch - start, ppm: 5}
	random := rand.New(rand.NewSource(1))
	var probes []Probe
	for t0 := start; t0 < start+1800_000_000; t0 += interval {
		probes = append(probes, c.probe(t0, 2_000+random.Int63n(300_000), 2_000+random.Int63n(300_000)))
	}

	fit := Estimate(probes, nil)

	if len(fit.Segments) != 1 {
		t.Fatalf("noise split the run into %d segments", len(fit.Segments))
	}
}

func TestFit_SplitsWhereTheClockJumped(t *testing.T) {
	before := truth{offset: epoch - start, ppm: 20}
	// The headset slept for 42 s: mono stood still, server time went on
	after := truth{offset: before.offset + 42_000_000, ppm: 20}
	pause := start + 600_000_000
	resume := pause + 2_000 // mono barely moves while asleep
	var probes []Probe
	for t0 := start; t0 < pause; t0 += interval {
		probes = append(probes, before.probe(t0, 3_000, 3_000))
	}
	firstAfter := resume + 300_000 // the resume probe goes out shortly after resuming
	for t0 := firstAfter; t0 < firstAfter+600_000_000; t0 += interval {
		probes = append(probes, after.probe(t0, 3_000, 3_000))
	}

	t.Run("at the resume", func(t *testing.T) {
		fit := Estimate(probes, []int64{resume})
		if len(fit.Segments) != 2 || fit.Segments[1].StartMonoUs != resume {
			t.Fatalf("segments = %+v", fit.Segments)
		}
		assertMaps(t, fit, before, pause-1_000, 200)
		assertMaps(t, fit, after, resume+1_000, 200)
		assertMaps(t, fit, after, firstAfter+500_000_000, 200)
	})
	t.Run("without resumes at its first probe", func(t *testing.T) {
		fit := Estimate(probes, nil)
		if len(fit.Segments) != 2 || fit.Segments[1].StartMonoUs != firstAfter {
			t.Fatalf("segments = %+v", fit.Segments)
		}
		assertMaps(t, fit, before, pause-1_000, 200)
		assertMaps(t, fit, after, firstAfter, 200)
	})
	t.Run("resumes elsewhere are ignored", func(t *testing.T) {
		fit := Estimate(probes, []int64{start + 100_000_000, firstAfter + 100_000_000})
		if len(fit.Segments) != 2 || fit.Segments[1].StartMonoUs != firstAfter {
			t.Fatalf("segments = %+v", fit.Segments)
		}
	})
}

func TestFit_OneProbeIsAnOffset(t *testing.T) {
	c := truth{offset: epoch - start}
	fit := Estimate([]Probe{c.probe(start, 2_000, 2_000)}, nil)

	if len(fit.Segments) != 1 || fit.Segments[0].DriftPpm != 0 || fit.Segments[0].Used != 1 {
		t.Fatalf("fit = %+v", fit)
	}
	assertMaps(t, fit, c, start+60_000_000, 10)
}

func TestFit_IgnoresImpossibleProbes(t *testing.T) {
	c := truth{offset: epoch - start}
	good := c.probe(start, 2_000, 2_000)
	answeredBeforeSent := Probe{T0: start + 100, T1: epoch, T2: epoch + 40, T3: start}
	serverTimeBackwards := Probe{T0: start, T1: epoch + 40, T2: epoch, T3: start + 5_000}

	fit := Estimate([]Probe{answeredBeforeSent, good, serverTimeBackwards}, nil)

	if fit.Probes != 1 || len(fit.Segments) != 1 {
		t.Fatalf("fit = %+v", fit)
	}
	assertMaps(t, fit, c, start, 10)
}

func TestFit_NoProbes(t *testing.T) {
	fit := Estimate(nil, nil)

	if fit.Version != Version || fit.Probes != 0 || len(fit.Segments) != 0 {
		t.Fatalf("fit = %+v", fit)
	}
	if _, ok := fit.ServerUs(start); ok {
		t.Error("an empty fit maps times")
	}
}

func TestFit_ReportsResiduals(t *testing.T) {
	c := truth{offset: epoch - start}
	probes := []Probe{
		c.probe(start, 2_000, 2_000),
		c.probe(start+interval, 2_000, 2_000),
		c.probe(start+2*interval, 2_000, 2_000),
	}

	s := Estimate(probes, nil).Segments[0]

	if s.Probes != 3 || s.FirstProbeMonoUs != start+2_020 || s.LastProbeMonoUs != start+2*interval+2_020 {
		t.Errorf("segment = %+v", s)
	}
	if s.MaxResidualUs > 1 || s.RmsResidualUs > 1 {
		t.Errorf("residuals %d / %d on exact probes", s.MaxResidualUs, s.RmsResidualUs)
	}
}
