package p521

import (
	"fmt"
	"runtime"

	"golang.org/x/sync/errgroup"
)

// PartialDecryption is validator Index's D = [share]A for one ciphertext.
type PartialDecryption struct {
	Index int
	D     *Point
}

// PartialDecrypt returns D = [share]A, one validator's share of [s]A.
func PartialDecrypt(share *Scalar, A *Point) *Point {
	return new(Point).ScalarMult(share, A)
}

// CombinePartials interpolates at least t partial decryptions at zero, so
// sum(lambda_i * D_i) = [s]A for the round secret s.
func CombinePartials(partials []PartialDecryption, t int) (*Point, error) {
	if len(partials) < t {
		return nil, fmt.Errorf("p521: CombinePartials: need at least %d partials, got %d", t, len(partials))
	}
	indices := make([]int, len(partials))
	for i, p := range partials {
		indices[i] = p.Index
	}
	lambdas, err := lagrangeAtZero(indices)
	if err != nil {
		return nil, fmt.Errorf("p521: CombinePartials: %w", err)
	}
	result := NewIdentityPoint()
	for i, p := range partials {
		result.Add(result, new(Point).ScalarMult(lambdas[i], p.D))
	}
	return result, nil
}

// CombinePartialsBatch runs CombinePartials for each entry, spread across
// GOMAXPROCS goroutines. Results keep the entries' order.
func CombinePartialsBatch(entries [][]PartialDecryption, t int) ([]*Point, error) {
	results := make([]*Point, len(entries))
	var g errgroup.Group
	g.SetLimit(runtime.GOMAXPROCS(0))
	for i, entry := range entries {
		g.Go(func() error {
			combined, err := CombinePartials(entry, t)
			if err != nil {
				return fmt.Errorf("entry %d: %w", i, err)
			}
			results[i] = combined
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return results, nil
}

// lagrangeAtZero returns lambda_j = prod_{m != j} x_m / (x_m - x_j) for
// distinct positive public indices.
func lagrangeAtZero(indices []int) ([]*Scalar, error) {
	seen := make(map[int]bool, len(indices))
	for _, x := range indices {
		if x <= 0 || seen[x] {
			return nil, fmt.Errorf("indices must be distinct and positive, got %v", indices)
		}
		seen[x] = true
	}
	lambdas := make([]*Scalar, len(indices))
	for j, xj := range indices {
		num := new(Scalar).setUint64(1)
		den := new(Scalar).setUint64(1)
		for m, xm := range indices {
			if m == j {
				continue
			}
			num.mul(num, scalarFromIndex(xm))
			den.mul(den, new(Scalar).Sub(scalarFromIndex(xm), scalarFromIndex(xj)))
		}
		inv, err := new(Scalar).invertVarTime(den)
		if err != nil {
			return nil, err
		}
		lambdas[j] = num.mul(num, inv)
	}
	return lambdas, nil
}
