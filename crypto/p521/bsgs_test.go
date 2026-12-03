package p521

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSolveBSGSBounds solves zero, both sides of the baby-step boundary and
// the largest total, and rejects 2^28.
func TestSolveBSGSBounds(t *testing.T) {
	for _, v := range []uint64{0, 1, bsgsBabySteps - 1, bsgsBabySteps, BSGSBound - 1} {
		got, err := SolveBSGS(ValuePoint(v))
		require.NoError(t, err, "v=%d", v)
		require.Equal(t, v, got)
	}
	_, err := SolveBSGS(ValuePoint(BSGSBound))
	require.Error(t, err, "2^28 is out of range")
}

// BenchmarkBSGSTableBuild times one full baby-step table build.
func BenchmarkBSGSTableBuild(b *testing.B) {
	for b.Loop() {
		buildBSGSTable()
	}
}

// BenchmarkSolveBSGS400WorstCase solves 400 totals that each need every
// giant step.
func BenchmarkSolveBSGS400WorstCase(b *testing.B) {
	table := loadBSGS()
	targets := make([]*Point, 400)
	for i := range targets {
		targets[i] = ValuePoint(BSGSBound - 1 - uint64(i))
	}
	for b.Loop() {
		for _, h := range targets {
			if _, err := table.solve(h); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkCombinePartials400 combines 400 entries with partials from all 20
// validators of a 14-of-20 committee.
func BenchmarkCombinePartials400(b *testing.B) {
	const validators, threshold = 20, 14
	entries := make([][]PartialDecryption, 400)
	for i := range entries {
		a, err := RandomScalar(rand.Reader)
		require.NoError(b, err)
		A := new(Point).ScalarBaseMult(a)
		for v := 1; v <= validators; v++ {
			share, err := RandomScalar(rand.Reader)
			require.NoError(b, err)
			entries[i] = append(entries[i], PartialDecryption{Index: v, D: PartialDecrypt(share, A)})
		}
	}
	for b.Loop() {
		if _, err := CombinePartialsBatch(entries, threshold); err != nil {
			b.Fatal(err)
		}
	}
}
