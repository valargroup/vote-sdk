package p521

import (
	"crypto/rand"
	"fmt"
)

// Share is one evaluation Value = f(Index) of a dealer's polynomial. Indices
// are 1-based. Index 0 is the secret.
type Share struct {
	Index int
	Value *Scalar
}

// Split deals a (t, n) sharing of secret. It draws a random degree t-1
// polynomial f with f(0) = secret and returns f(1)..f(n) together with the
// coefficients, which FeldmanCommit needs and which stay secret.
func Split(secret *Scalar, t, n int) ([]Share, []*Scalar, error) {
	if t < 1 || n < t {
		return nil, nil, fmt.Errorf("p521: Split: need 1 <= t <= n, got t=%d n=%d", t, n)
	}
	coeffs := make([]*Scalar, t)
	coeffs[0] = new(Scalar).set(secret)
	for i := 1; i < t; i++ {
		c, err := RandomScalar(rand.Reader)
		if err != nil {
			return nil, nil, fmt.Errorf("p521: Split: %w", err)
		}
		coeffs[i] = c
	}
	shares := make([]Share, n)
	for i := range shares {
		shares[i] = Share{Index: i + 1, Value: EvalPolynomial(coeffs, i+1)}
	}
	return shares, coeffs, nil
}

// EvalPolynomial returns f(x) for the coefficients [a_0, ..., a_d] by
// Horner's rule.
func EvalPolynomial(coeffs []*Scalar, x int) *Scalar {
	xs := scalarFromIndex(x)
	result := new(Scalar).set(coeffs[len(coeffs)-1])
	for i := len(coeffs) - 2; i >= 0; i-- {
		result.mul(result, xs).Add(result, coeffs[i])
	}
	return result
}
