package p521

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"sync"

	"filippo.io/nistec"
)

const (
	// BSGSBound is the exclusive upper bound on totals SolveBSGS recovers.
	// 2^28 covers the full supply (docs/suite1-p521-tally.md, Tally).
	BSGSBound = 1 << 28

	bsgsBabySteps  = 1 << 18
	bsgsGiantSteps = BSGSBound / bsgsBabySteps
)

// bsgsTable holds the baby steps [j]G' for 1 <= j < 2^18, keyed by the low
// 64 bits of their affine x. A key also matches -[j]G' and can collide with
// unrelated points, so solve confirms [V]G' == h before returning V.
type bsgsTable struct {
	baby   map[uint64]uint32
	stride *nistec.P521Point // -[2^18]G'
}

var (
	bsgsOnce   sync.Once
	sharedBSGS *bsgsTable
)

// WarmBSGS starts building the shared baby-step table in the background, so
// the first SolveBSGS doesn't wait for it. It's safe to call more than once.
func WarmBSGS() {
	go loadBSGS()
}

// SolveBSGS returns V in [0, BSGSBound) with [V]G' == h. It builds the shared
// table on first use and is safe for concurrent use.
func SolveBSGS(h *Point) (uint64, error) {
	return loadBSGS().solve(h)
}

// loadBSGS returns the shared table, building it once.
func loadBSGS() *bsgsTable {
	bsgsOnce.Do(func() { sharedBSGS = buildBSGSTable() })
	return sharedBSGS
}

// buildBSGSTable computes the 2^18 baby steps, splitting the range across
// GOMAXPROCS goroutines that each walk their chunk by adding G'.
func buildBSGSTable() *bsgsTable {
	keys := make([]uint64, bsgsBabySteps)
	chunk := (bsgsBabySteps + runtime.GOMAXPROCS(0) - 1) / runtime.GOMAXPROCS(0)
	var wg sync.WaitGroup
	for lo := 1; lo < bsgsBabySteps; lo += chunk {
		hi := min(lo+chunk, bsgsBabySteps)
		wg.Add(1)
		go func() {
			defer wg.Done()
			g := nistec.NewP521Point().SetGenerator()
			p := ValuePoint(uint64(lo)).p
			for j := lo; j < hi; j++ {
				keys[j] = affineXKey(p)
				p.Add(p, g)
			}
		}()
	}
	wg.Wait()

	baby := make(map[uint64]uint32, bsgsBabySteps)
	for j := 1; j < bsgsBabySteps; j++ {
		baby[keys[j]] = uint32(j)
	}
	stride := ValuePoint(bsgsBabySteps).p
	return &bsgsTable{baby: baby, stride: stride.Negate(stride)}
}

// solve walks the giant steps h - [i*2^18]G' and looks each one up among the
// baby steps. V = 0 and multiples of 2^18 show up as the identity.
func (t *bsgsTable) solve(h *Point) (uint64, error) {
	candidate := nistec.NewP521Point().Set(h.p)
	for i := uint64(0); i < bsgsGiantSteps; i++ {
		j, ok := uint32(0), candidate.IsInfinity() == 1
		if !ok {
			j, ok = t.baby[affineXKey(candidate)]
		}
		if ok {
			v := i*bsgsBabySteps + uint64(j)
			if ValuePoint(v).Equal(h) == 1 {
				return v, nil
			}
		}
		candidate.Add(candidate, t.stride)
	}
	return 0, fmt.Errorf("p521: BSGS: no solution in [0, %d)", BSGSBound)
}

// affineXKey returns the low 64 bits of a non-identity point's affine x.
func affineXKey(p *nistec.P521Point) uint64 {
	x, err := p.BytesX()
	if err != nil {
		panic("p521: BSGS: " + err.Error())
	}
	return binary.BigEndian.Uint64(x[len(x)-8:])
}
