package p521

import "fmt"

// FeldmanCommit returns C_j = [a_j]G' for each coefficient. C_0 is the
// dealer's public contribution to the round key.
func FeldmanCommit(coeffs []*Scalar) []*Point {
	commitments := make([]*Point, len(coeffs))
	for j, a := range coeffs {
		commitments[j] = new(Point).ScalarBaseMult(a)
	}
	return commitments
}

// VerifyFeldmanShare reports whether [share]G' equals the commitment
// polynomial at index. The ceremony runs it once per dealer's share and
// once on the combined share, without batching.
func VerifyFeldmanShare(commitments []*Point, index int, share *Scalar) (bool, error) {
	expected, err := EvalCommitmentPolynomial(commitments, index)
	if err != nil {
		return false, err
	}
	return new(Point).ScalarBaseMult(share).Equal(expected) == 1, nil
}

// CombineCommitments sums the dealers' commitment vectors pointwise, giving
// the Joint-Feldman vector whose C_0 is the round key Y'. Every vector must
// have the same nonzero length.
func CombineCommitments(contributions [][]*Point) ([]*Point, error) {
	if len(contributions) == 0 || len(contributions[0]) == 0 {
		return nil, fmt.Errorf("p521: CombineCommitments: no commitments")
	}
	t := len(contributions[0])
	combined := make([]*Point, t)
	for j := range combined {
		combined[j] = NewIdentityPoint()
	}
	for i, vec := range contributions {
		if len(vec) != t {
			return nil, fmt.Errorf("p521: CombineCommitments: contribution %d has length %d, expected %d", i, len(vec), t)
		}
		for j, c := range vec {
			combined[j].Add(combined[j], c)
		}
	}
	return combined, nil
}

// EvalCommitmentPolynomial returns VK = sum(C_j * index^j), the
// verification key of the validator at a 1-based index.
func EvalCommitmentPolynomial(commitments []*Point, index int) (*Point, error) {
	if len(commitments) == 0 {
		return nil, fmt.Errorf("p521: EvalCommitmentPolynomial: no commitments")
	}
	if index <= 0 {
		return nil, fmt.Errorf("p521: EvalCommitmentPolynomial: index must be > 0, got %d", index)
	}
	x := scalarFromIndex(index)
	result := new(Point).set(commitments[len(commitments)-1])
	for i := len(commitments) - 2; i >= 0; i-- {
		result.ScalarMult(x, result).Add(result, commitments[i])
	}
	return result, nil
}
