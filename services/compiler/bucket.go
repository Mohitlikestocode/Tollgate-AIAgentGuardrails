package compiler

import (
	"crypto/sha256"
	"encoding/binary"
)

// BucketCount is the number of cohort buckets. One bucket is one dot in the console.
const BucketCount = 10000

// Bucket assigns an agent to a cohort bucket for one policy.
//
// Rule: SHA-256 of policyKey, a zero byte, then agentID. Take the first 8 bytes as a
// big-endian number and use it modulo 10000. The zero byte stops "ab"+"c" and "a"+"bc"
// from colliding. The same agent always gets the same bucket for the same policy, so a
// session never flips mid-rollout. Every language must match conformance/bucket.json.
func Bucket(policyKey, agentID string) int {
	h := sha256.New()
	h.Write([]byte(policyKey))
	h.Write([]byte{0})
	h.Write([]byte(agentID))
	sum := h.Sum(nil)
	return int(binary.BigEndian.Uint64(sum[:8]) % BucketCount)
}

// InCohort reports whether an agent is exposed at the given percent (0 to 100).
// At 1 percent, buckets 0 to 99 are exposed. Because buckets only grow, an agent that
// is exposed at 5 percent is still exposed at 25 percent.
func InCohort(policyKey, agentID string, percent int) bool {
	if percent <= 0 {
		return false
	}
	if percent >= 100 {
		return true
	}
	return Bucket(policyKey, agentID) < percent*BucketCount/100
}
