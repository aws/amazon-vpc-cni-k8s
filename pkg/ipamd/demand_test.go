package ipamd

import "testing"

// feed runs a sequence of assigned-address readings through the guard and
// returns the answer after the last one.
func feed(c *IPAMContext, readings []int) bool {
	last := true
	for _, r := range readings {
		last = c.demandRising(0, r)
	}
	return last
}

func rep(v, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = v
	}
	return out
}

func TestDemandRisingWindowNotFull(t *testing.T) {
	c := &IPAMContext{}
	for i := 1; i < demandWindowTicks; i++ {
		if !c.demandRising(0, 0) {
			t.Fatalf("reading %d of %d: guard permitted release on an incomplete window", i, demandWindowTicks)
		}
	}
}

func TestDemandRisingFlatWindowPermitsRelease(t *testing.T) {
	c := &IPAMContext{}
	if feed(c, rep(0, demandWindowTicks)) {
		t.Fatal("a full window of flat zero readings refused release")
	}
}

func TestDemandRisingFillingNodeIsProtected(t *testing.T) {
	c := &IPAMContext{}
	// A node filling in steps, with long flat stretches between pod arrivals.
	seq := []int{}
	for _, v := range []int{0, 1, 3, 8, 14} {
		seq = append(seq, rep(v, 6)...)
	}
	if !feed(c, seq) {
		t.Fatal("guard permitted release while the assigned count was still climbing")
	}
}

func TestDemandRisingReleaseIsTimedFromTheLastRiseNotTheDrain(t *testing.T) {
	// The window is on demand, not on the drain. A node that was already flat
	// when it drained releases at once. A node that drains while still filling
	// waits out the remainder of the window measured from its last rise.
	c := &IPAMContext{}
	feed(c, rep(14, demandWindowTicks))
	if c.demandRising(0, 0) {
		t.Fatal("a node flat for a full window before it drained did not release at once")
	}

	c = &IPAMContext{}
	feed(c, rep(0, demandWindowTicks))
	if !c.demandRising(0, 14) {
		t.Fatal("a rise did not arm the guard")
	}
	for i := 1; i < demandWindowTicks-1; i++ {
		if !c.demandRising(0, 0) {
			t.Fatalf("release permitted %d ticks after the last rise, want %d", i, demandWindowTicks-1)
		}
	}
	if c.demandRising(0, 0) {
		t.Fatalf("release still refused %d ticks after the last rise", demandWindowTicks-1)
	}
}

func TestDemandRisingSingleLateArrivalRearms(t *testing.T) {
	c := &IPAMContext{}
	if feed(c, rep(0, demandWindowTicks)) {
		t.Fatal("flat window refused release")
	}
	if !c.demandRising(0, 1) {
		t.Fatal("one pod arriving did not re-arm the guard")
	}
	if feed(c, rep(1, demandWindowTicks-1)) {
		t.Fatal("the rise did not age out of the window")
	}
}

func TestDemandRisingConvergesFromAnyHistory(t *testing.T) {
	// A guard that never converges is a leak. From any starting history, a
	// window of non-rising readings must permit release.
	for _, start := range [][]int{rep(0, 3), rep(14, 40), {0, 9, 2, 14, 1, 14}} {
		c := &IPAMContext{}
		feed(c, start)
		if feed(c, rep(0, demandWindowTicks)) {
			t.Fatalf("guard did not converge from history %v", start)
		}
	}
}

func TestDemandRisingIsPerNetworkCard(t *testing.T) {
	c := &IPAMContext{}
	feed(c, rep(0, demandWindowTicks))
	for i := 1; i < demandWindowTicks; i++ {
		if !c.demandRising(1, 0) {
			t.Fatalf("network card 1 inherited network card 0's window at reading %d", i)
		}
	}
}
