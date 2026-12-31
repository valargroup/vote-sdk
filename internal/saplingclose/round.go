// Package saplingclose identifies the one round covered by the early close.
// VoteEndTime is part of the round ID and must stay unchanged on the wire.
package saplingclose

const (
	Plan          = "sapling-early-close-v1"
	Chain         = "zvote-1"
	Round         = "58b1da994f3d3cf5f45db33e289aac9692191340408eddb15c6dc6710275c104"
	Cutoff uint64 = 1799085600 // 2027-01-04 18:00 UTC
)
